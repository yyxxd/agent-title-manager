package orcasync

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/yyxxd/agent-title-manager/internal/platform"
	"golang.org/x/sys/windows"
)

type desktopArtifacts struct {
	identity string
	dirs     map[string]os.FileInfo
	files    map[string]os.FileInfo
	changes  []windows.Handle
}

var desktopProofCache desktopAuditCache

type desktopAuditCache struct {
	sync.Mutex
	process platform.LocalProcess
	proof   *desktopArtifacts
	failure error
	retryAt time.Time
	pending chan struct{}
	cancel  context.CancelFunc
}

func desktopOrcaEntrypoint(image string, args []string, expectedImage string) bool {
	return runtime.GOARCH == "amd64" && localDriveProfile.MatchString(image) &&
		filepath.IsAbs(expectedImage) && platform.SamePath(image, expectedImage) &&
		(len(args) == 1 || len(args) == 2 && args[1] == "--updated") &&
		localDriveProfile.MatchString(args[0]) && platform.SamePath(args[0], image)
}

func verifiedDesktopOrca(ctx context.Context, process platform.LocalProcess, profile string, started time.Time) (func() bool, string, error) {
	roaming, err := windows.KnownFolderPath(windows.FOLDERID_RoamingAppData, 0)
	if err != nil || !platform.SamePath(profile, filepath.Join(roaming, "Orca")) || !desktopProcessEnvironment(process, profile) {
		return nil, "", ErrUnverifiedOrcaPeer
	}
	return desktopProofCache.verify(ctx, process, func(ctx context.Context) (*desktopArtifacts, error) {
		return auditDesktopOrca(ctx, process.Image, started)
	})
}

// 首次审计可能长于单次请求。并发请求共用一次有界只读审计，旧请求不延长写入期限。
func (c *desktopAuditCache) verify(ctx context.Context, process platform.LocalProcess, audit func(context.Context) (*desktopArtifacts, error)) (func() bool, string, error) {
	if err := ctx.Err(); err != nil {
		return nil, "", err
	}
	c.Lock()
	// 运行中发生文件变更时，磁盘已无法证明该进程实际加载的内容。等待新进程。
	if c.process == process && c.proof != nil && !c.proof.current() {
		c.Unlock()
		return nil, "", ErrUnverifiedOrcaPeer
	}
	if c.process != process {
		if c.cancel != nil {
			c.cancel()
		}
		c.proof.close()
		c.process, c.proof, c.pending, c.failure = process, nil, nil, nil
	}
	if c.proof == nil && c.pending == nil && (c.failure == nil || !time.Now().Before(c.retryAt)) {
		work, cancel := context.WithTimeout(context.Background(), 90*time.Second)
		c.pending, c.cancel = make(chan struct{}), cancel
		go c.run(work, cancel, c.pending, audit)
	}
	pending := c.pending
	c.Unlock()
	if pending != nil {
		select {
		case <-pending:
		case <-ctx.Done():
			return nil, "", ctx.Err()
		}
	}
	c.Lock()
	defer c.Unlock()
	if err := ctx.Err(); err != nil {
		return nil, "", err
	}
	if c.process != process || c.pending != nil {
		return nil, "", ErrUnverifiedOrcaPeer
	}
	if c.failure != nil {
		return nil, "", c.failure
	}
	proof := c.proof
	if !proof.current() {
		return nil, "", ErrUnverifiedOrcaPeer
	}
	return func() bool {
		c.Lock()
		defer c.Unlock()
		return c.process == process && c.proof == proof && proof.current()
	}, proof.identity, nil
}

func (c *desktopAuditCache) run(ctx context.Context, cancel context.CancelFunc, pending chan struct{}, audit func(context.Context) (*desktopArtifacts, error)) {
	defer cancel()
	defer close(pending)
	proof, err := audit(ctx)
	c.Lock()
	defer c.Unlock()
	if c.pending != pending {
		proof.close()
		return
	}
	c.pending, c.cancel = nil, nil
	if err != nil || ctx.Err() != nil {
		proof.close()
		if err == nil {
			err = ErrUnverifiedOrcaPeer
		}
		c.failure, c.retryAt = err, time.Now().Add(time.Minute)
		return
	}
	c.proof, c.failure = proof, nil
}

func auditDesktopOrca(ctx context.Context, image string, started time.Time) (*desktopArtifacts, error) {
	root := filepath.Dir(image)
	proof := &desktopArtifacts{dirs: make(map[string]os.FileInfo), files: make(map[string]os.FileInfo)}
	accepted := false
	defer func() {
		if !accepted {
			proof.close()
		}
	}()
	if !proof.watch(root, false) || !proof.watch(filepath.Join(root, "resources"), false) {
		return nil, ErrUnverifiedOrcaPeer
	}
	for _, alternate := range []string{"resources/app", "resources/default_app.asar", "node_modules"} {
		if _, err := os.Lstat(filepath.Join(root, alternate)); !os.IsNotExist(err) {
			return nil, ErrUnverifiedOrcaPeer
		}
	}
	asar := filepath.Join(root, "resources", "app.asar")
	info, digest, err := readOrcaArtifact(ctx, asar, started, 256<<20)
	if err != nil || !desktopFileExisted(info, started) {
		return nil, ErrUnverifiedOrcaPeer
	}
	release, ok := desktopReleases[digest]
	if !ok {
		return nil, ErrOrcaRelease
	}
	proof.identity, proof.files[asar] = digest, info
	for rel, expected := range release.trees() {
		dir := filepath.Join(root, rel)
		if !proof.watch(dir, true) || !desktopTreeMatches(ctx, dir, started, expected) {
			return nil, ErrUnverifiedOrcaPeer
		}
	}
	for rel, expected := range desktopFiles {
		path := filepath.Join(root, rel)
		info, digest, err := readOrcaArtifact(ctx, path, started, 256<<20)
		if err != nil || digest != expected || !desktopFileExisted(info, started) {
			return nil, ErrUnverifiedOrcaPeer
		}
		proof.files[path] = info
	}
	if ctx.Err() != nil || platform.AuthenticodeSignerSHA256(image) != desktopSigner || !proof.current() {
		return nil, ErrUnverifiedOrcaPeer
	}
	accepted = true
	return proof, nil
}

func desktopFileExisted(info os.FileInfo, started time.Time) bool {
	stamp, ok := info.Sys().(*syscall.Win32FileAttributeData)
	return ok && !time.Unix(0, stamp.CreationTime.Nanoseconds()).After(started)
}

func (p *desktopArtifacts) watch(dir string, recursive bool) bool {
	info, err := os.Lstat(dir)
	if err != nil || !info.IsDir() || !platform.UnredirectedPath(dir, info) {
		return false
	}
	file, err := os.Open(dir)
	if err != nil {
		return false
	}
	defer file.Close()
	opened, err := file.Stat()
	if err != nil || !os.SameFile(info, opened) {
		return false
	}
	const filter = windows.FILE_NOTIFY_CHANGE_FILE_NAME | windows.FILE_NOTIFY_CHANGE_DIR_NAME |
		windows.FILE_NOTIFY_CHANGE_ATTRIBUTES | windows.FILE_NOTIFY_CHANGE_SIZE |
		windows.FILE_NOTIFY_CHANGE_LAST_WRITE | windows.FILE_NOTIFY_CHANGE_CREATION
	handle, err := windows.FindFirstChangeNotification(dir, recursive, filter)
	if err != nil {
		return false
	}
	p.dirs[dir] = opened
	p.changes = append(p.changes, handle)
	return true
}

func (p *desktopArtifacts) close() {
	if p == nil {
		return
	}
	for _, handle := range p.changes {
		_ = windows.FindCloseChangeNotification(handle)
	}
	p.changes = nil
}

func (p *desktopArtifacts) current() bool {
	if p == nil || len(p.changes) == 0 {
		return false
	}
	for path, before := range p.dirs {
		after, err := os.Lstat(path)
		if err != nil || !platform.UnredirectedPath(path, after) || !os.SameFile(before, after) {
			return false
		}
	}
	for path, before := range p.files {
		after, err := os.Lstat(path)
		if err != nil || !platform.UnredirectedPath(path, after) || !sameOrcaArtifact(before, after) {
			return false
		}
	}
	for _, handle := range p.changes {
		if state, err := windows.WaitForSingleObject(handle, 0); err != nil || state != uint32(windows.WAIT_TIMEOUT) {
			return false
		}
	}
	return true
}

// 相对路径统一为小写和正斜杠，按路径排序后散列每个 path + NUL + hex(SHA-256) + LF。
func desktopTreeMatches(ctx context.Context, root string, started time.Time, expected desktopTreePin) bool {
	digests := make(map[string]string, expected.files)
	err := filepath.WalkDir(root, func(path string, entry fs.DirEntry, err error) error {
		if err != nil || ctx.Err() != nil {
			return ErrUnverifiedOrcaPeer
		}
		if entry.IsDir() {
			info, err := entry.Info()
			if err != nil || !desktopFileExisted(info, started) || !platform.UnredirectedPath(path, info) {
				return ErrUnverifiedOrcaPeer
			}
			return nil
		}
		rel, err := filepath.Rel(root, path)
		if err != nil || len(digests) == expected.files {
			return ErrUnverifiedOrcaPeer
		}
		name := strings.ToLower(filepath.ToSlash(rel))
		if _, exists := digests[name]; exists {
			return ErrUnverifiedOrcaPeer
		}
		info, digest, err := readOrcaArtifact(ctx, path, started, 128<<20)
		if err != nil {
			return err
		}
		if !desktopFileExisted(info, started) {
			return ErrUnverifiedOrcaPeer
		}
		digests[name] = digest
		return nil
	})
	if err != nil || len(digests) != expected.files {
		return false
	}
	return desktopTreeDigest(digests) == expected.digest
}

func desktopTreeDigest(digests map[string]string) string {
	names := make([]string, 0, len(digests))
	for name := range digests {
		names = append(names, name)
	}
	slices.Sort(names)
	h := sha256.New()
	for _, name := range names {
		fmt.Fprintf(h, "%s\x00%s\n", name, digests[name])
	}
	return hex.EncodeToString(h.Sum(nil))
}
