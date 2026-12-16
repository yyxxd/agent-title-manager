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

// stablyai/orca v1.4.310 的官方 x64 安装包（SHA-256 fb2d15e75e3670ba01ad70788a11a6ced160fa9abe00b97507bfceed746a852d）。
const desktopASAR = "8f5bb4ba2229bc9bfa3eebf0443fe58a674c4c1e7f14a1be16b30bac1c792d67"
const desktopSigner = "f32ce1e12ad7da5685385a09fc6397ea3a61ac4d5303f3d4fdc22b08cafa4241"

var desktopFiles = map[string]string{
	"Orca.exe":                "a8d538a1545fe05b2230b8a19eb9370f0f7773cb5aee478ca438bf7a3cb8c497",
	"resources/app.asar":      desktopASAR,
	"d3dcompiler_47.dll":      "f5c95e919b4ffa1ac71049cd45b9f986d2965e6888395ca2806337985334fa56",
	"dxcompiler.dll":          "60493a47e08dbb23eccb4595dd2c9b812abc93765d5765bbb51f690f79e6b1f0",
	"ffmpeg.dll":              "51d1aaaf1d3d3da69a07b1d89fe6359746f8c8167cc65589148c3fd617435aac",
	"icudtl.dat":              "e1ed8f674bb8449731b79cae956042da59f9ecbd37c8d3f86586a22b4836e5b2",
	"Orca_wer.dll":            "171da1dde9ba842b976149dac21333334b7f325aae545776cb316e58617c2126",
	"snapshot_blob.bin":       "41234e66b70c89201c40f041bd6776f89d55a9a322a7c3078c07b6f886197591",
	"v8_context_snapshot.bin": "c25b3719f11bf02de70e3c4709c96c5f6ce0f8a7a9cee26af99109e798eab656",
	"vk_swiftshader.dll":      "0db6ec8ddecfe5155f01ae6a5d862f5c6643b38365b88d764d6b2eba0a5522ed",
	"vulkan-1.dll":            "2974505a90d7c613ebde98579365794422d2e146aa69f85ade4f8bb38304118c",
}

type desktopTreePin struct {
	files  int
	digest string
}

var desktopTrees = map[string]desktopTreePin{
	"resources/app.asar.unpacked":  {3710, "c3703ebf817fbc44113279bb6336ebb22740c0a02c6608eff78a85e13ecbb9bd"},
	"resources/node_modules":       {797, "238856fed678e1e9b957be43cec73489805ab8f890912568f97b1f3943aafc30"},
	"resources/node-compile-cache": {101, "aca2169f3f3ea6955992a2df6c6b176d1e40c8d0dd7c5a29a07bdacc4975247f"},
}

type desktopArtifacts struct {
	dirs    map[string]os.FileInfo
	files   map[string]os.FileInfo
	changes []windows.Handle
}

var desktopProofCache struct {
	sync.Mutex
	process platform.LocalProcess
	proof   *desktopArtifacts
}

func desktopOrcaEntrypoint(image string, args []string, expectedImage string) bool {
	return runtime.GOARCH == "amd64" && localDriveProfile.MatchString(image) &&
		filepath.IsAbs(expectedImage) && platform.SamePath(image, expectedImage) &&
		(len(args) == 1 || len(args) == 2 && args[1] == "--updated") &&
		localDriveProfile.MatchString(args[0]) && platform.SamePath(args[0], image)
}

func verifiedDesktopOrca(ctx context.Context, process platform.LocalProcess, profile string, started time.Time) (func() bool, error) {
	roaming, err := windows.KnownFolderPath(windows.FOLDERID_RoamingAppData, 0)
	if err != nil || !platform.SamePath(profile, filepath.Join(roaming, "Orca")) ||
		!desktopProcessEnvironment(process, profile) {
		return nil, ErrUnverifiedOrcaPeer
	}
	cache := &desktopProofCache
	cache.Lock()
	if cache.process != process {
		cache.proof.close()
		cache.process, cache.proof = process, nil
		cache.Unlock()
		proof := auditDesktopOrca(ctx, process.Image, started)
		cache.Lock()
		if cache.process != process {
			cache.Unlock()
			proof.close()
			return nil, ErrUnverifiedOrcaPeer
		}
		if ctx.Err() != nil {
			proof.close()
			cache.process = platform.LocalProcess{}
		} else {
			cache.proof = proof
		}
	}
	proof := cache.proof
	cache.Unlock()
	current := func() bool {
		cache.Lock()
		defer cache.Unlock()
		return cache.process == process && cache.proof == proof && proof.current()
	}
	if !current() {
		return nil, ErrUnverifiedOrcaPeer
	}
	return current, nil
}

func auditDesktopOrca(ctx context.Context, image string, started time.Time) *desktopArtifacts {
	root := filepath.Dir(image)
	proof := &desktopArtifacts{dirs: make(map[string]os.FileInfo), files: make(map[string]os.FileInfo)}
	accepted := false
	defer func() {
		if !accepted {
			proof.close()
		}
	}()
	if !proof.watch(root, false) || !proof.watch(filepath.Join(root, "resources"), false) {
		return nil
	}
	for _, alternate := range []string{"resources/app", "resources/default_app.asar", "node_modules"} {
		if _, err := os.Lstat(filepath.Join(root, alternate)); !os.IsNotExist(err) {
			return nil
		}
	}
	for rel, expected := range desktopTrees {
		dir := filepath.Join(root, rel)
		if !proof.watch(dir, true) || !desktopTreeMatches(ctx, dir, started, expected) {
			return nil
		}
	}
	for rel, expected := range desktopFiles {
		path := filepath.Join(root, rel)
		info, digest, err := readOrcaArtifact(ctx, path, started, 256<<20)
		if err != nil || digest != expected || !desktopFileExisted(info, started) {
			return nil
		}
		proof.files[path] = info
	}
	accepted = ctx.Err() == nil && platform.AuthenticodeSignerSHA256(image) == desktopSigner && proof.current()
	if !accepted {
		return nil
	}
	return proof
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
