package orcasync

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"time"
	"unsafe"

	"github.com/yyxxd/agent-title-manager/internal/platform"
	"golang.org/x/sys/windows"
)

// The rename and title-source rules were verified for this server bundle.
const verifiedOrcaNode = "86fc4785327db5f5c7558dc6156c543b433c313e813a222e088086222ab4afa6"
const ordinaryDesktopEntry = "verified-desktop"

var ErrUnsupportedOrcaEntrypoint = fmt.Errorf("%w: unsupported server entrypoint", ErrUnverifiedOrcaPeer)

func openOrdinaryOrcaPipe(ctx context.Context, profile string) (*authenticatedOrcaPipe, error) {
	var runtime struct {
		RuntimeID string
		PID       uint32
	}
	var installation struct{ InstallationID string }
	if !localDriveProfile.MatchString(profile) ||
		readPinnedProfileJSON(profile, "orca-runtime.json", &runtime) != nil ||
		readPinnedProfileJSON(profile, "host-installation.json", &installation) != nil ||
		!nativeID.MatchString(runtime.RuntimeID) || !nativeID.MatchString(installation.InstallationID) {
		return nil, ErrUnverifiedOrcaPeer
	}
	process, entry, started, err := pinnedOrcaProcess(runtime.PID)
	if err != nil {
		return nil, err
	}
	proof, identity, err := ordinaryOrcaArtifactProof(ctx, process, entry, profile, started)
	if err != nil {
		return nil, err
	}
	p, err := openPinnedOrcaPipe(ctx, localOrcaPin{profile: profile, process: process,
		source:        orcaSource{RuntimeID: runtime.RuntimeID, SourceID: installation.InstallationID},
		artifactProof: proof, artifactIdentity: identity})
	if err != nil {
		return nil, err
	}
	if entry == ordinaryDesktopEntry {
		if err := requireConditionalRename(p.capabilities); err != nil {
			p.close()
			return nil, err
		}
	}
	var scope struct{ FolderWorkspaces []struct{} }
	if err := p.call(ctx, "folderWorkspace.list", struct{}{}, true, &scope); err != nil {
		p.close()
		return nil, err
	}
	if scope.FolderWorkspaces == nil {
		p.close()
		return nil, ErrOrcaCapability
	}
	return p, nil
}

func ordinaryOrcaArtifactProof(ctx context.Context, process platform.LocalProcess, entry, profile string, started time.Time) (func() bool, string, error) {
	if entry == ordinaryDesktopEntry {
		return verifiedDesktopOrca(ctx, process, profile, started)
	}
	return verifiedOrcaArtifacts(ctx, process.Image, entry, started)
}

func readPinnedProfileJSON(profile, name string, dest any) error {
	wire, err := readOrcaPipeMetadata(filepath.Join(profile, name))
	defer clear(wire)
	if err != nil {
		return err
	}
	return json.Unmarshal(wire, dest)
}

func pinnedOrcaProcess(pid uint32) (platform.LocalProcess, string, time.Time, error) {
	h, err := windows.OpenProcess(windows.PROCESS_QUERY_LIMITED_INFORMATION, false, pid)
	if err != nil {
		return platform.LocalProcess{}, "", time.Time{}, ErrUnverifiedOrcaPeer
	}
	defer windows.CloseHandle(h)
	image := make([]uint16, 32768)
	size := uint32(len(image))
	var started, exited, kernel, user windows.Filetime
	if windows.QueryFullProcessImageName(h, 0, &image[0], &size) != nil ||
		windows.GetProcessTimes(h, &started, &exited, &kernel, &user) != nil {
		return platform.LocalProcess{}, "", time.Time{}, ErrUnverifiedOrcaPeer
	}
	proc := platform.LocalProcess{Image: windows.UTF16ToString(image[:size]), PID: pid, Started: uint64(started.HighDateTime)<<32 | uint64(started.LowDateTime)}
	if !proc.Matches() {
		return platform.LocalProcess{}, "", time.Time{}, ErrUnverifiedOrcaPeer
	}
	args := localProcessArguments(h)
	entry := ordinaryOrcaEntrypoint(proc.Image, args)
	if entry == "" {
		local, err := windows.KnownFolderPath(windows.FOLDERID_LocalAppData, 0)
		if err == nil && desktopOrcaEntrypoint(proc.Image, args, filepath.Join(local, "Programs", "Orca", "Orca.exe")) {
			entry = ordinaryDesktopEntry
		}
	}
	if entry == "" {
		return platform.LocalProcess{}, "", time.Time{}, ErrUnsupportedOrcaEntrypoint
	}
	return proc, entry, time.Unix(0, started.Nanoseconds()), nil
}

func localProcessArguments(h windows.Handle) []string {
	buf := make([]byte, 64<<10+32)
	defer clear(buf)
	var n uint32
	if windows.NtQueryInformationProcess(h, windows.ProcessCommandLineInformation, unsafe.Pointer(&buf[0]), uint32(len(buf)), &n) != nil ||
		n > uint32(len(buf)) || uintptr(n) < unsafe.Sizeof(windows.NTUnicodeString{}) {
		return nil
	}
	u := (*windows.NTUnicodeString)(unsafe.Pointer(&buf[0]))
	start, addr := uintptr(unsafe.Pointer(&buf[0])), uintptr(unsafe.Pointer(u.Buffer))
	if u.Length == 0 || u.Length%2 != 0 || addr%2 != 0 || addr < start || addr-start+uintptr(u.Length) > uintptr(n) {
		return nil
	}
	args, err := windows.DecomposeCommandLine(windows.UTF16ToString(unsafe.Slice(u.Buffer, int(u.Length)/2)))
	if err != nil {
		return nil
	}
	return args
}

func ordinaryOrcaEntrypoint(image string, args []string) string {
	if len(args) < 2 || !localDriveProfile.MatchString(image) || !localDriveProfile.MatchString(args[0]) ||
		!localDriveProfile.MatchString(args[1]) || !platform.SamePath(image, args[0]) {
		return ""
	}
	entry := filepath.Clean(args[1])
	bundle := filepath.Dir(entry)
	wantNode := filepath.Join(filepath.Dir(bundle), "runtimes", "node-"+verifiedOrcaNode, "node.exe")
	if !strings.EqualFold(filepath.Base(bundle), "server") || !strings.EqualFold(filepath.Base(entry), "orcad.js") || !platform.SamePath(image, wantNode) {
		return ""
	}
	return entry
}

func verifiedOrcaArtifacts(ctx context.Context, image, entry string, started time.Time) (func() bool, string, error) {
	bundle := filepath.Dir(entry)
	artifacts := map[string]string{
		image:                                    verifiedOrcaNode,
		entry:                                    "e3038de5bddaef69c3fd035e3d1279094c96132aab50ad4831e9b55c89e52af6",
		filepath.Join(bundle, "orcad-server.js"): "b33c672ab223b8550e29477d4add61f08c050599dcd77124b9561f1c50635cac",
		filepath.Join(bundle, "journal-sql-worker-entry.js"): "4d9bf9eba707b2de966f9de81ce6a2600452d38eeb96a41a4a94e3291992ba84",
	}
	stamps := make(map[string]os.FileInfo, len(artifacts))
	for path, digest := range artifacts {
		info, err := hashOrcaArtifact(path, digest, started)
		if err != nil || ctx.Err() != nil {
			return nil, "", ErrUnverifiedOrcaPeer
		}
		stamps[path] = info
	}
	current := func() bool {
		for path, before := range stamps {
			after, err := os.Lstat(path)
			if err != nil || !platform.UnredirectedPath(path, after) || !sameOrcaArtifact(before, after) {
				return false
			}
		}
		return true
	}
	return current, artifacts[entry], nil
}

func hashOrcaArtifact(path, digest string, started time.Time) (os.FileInfo, error) {
	info, got, err := readOrcaArtifact(context.Background(), path, started, 128<<20)
	if err != nil || got != digest {
		return nil, ErrUnverifiedOrcaPeer
	}
	return info, nil
}

func readOrcaArtifact(ctx context.Context, path string, started time.Time, limit int64) (os.FileInfo, string, error) {
	before, err := os.Lstat(path)
	if err != nil || ctx.Err() != nil || !before.Mode().IsRegular() || before.ModTime().After(started) || before.Size() > limit || !platform.UnredirectedPath(path, before) {
		return nil, "", ErrUnverifiedOrcaPeer
	}
	f, err := os.Open(path)
	if err != nil {
		return nil, "", ErrUnverifiedOrcaPeer
	}
	defer f.Close()
	opened, err := f.Stat()
	if err != nil || !sameOrcaArtifact(before, opened) || !platform.HasSingleFileLink(f) {
		return nil, "", ErrUnverifiedOrcaPeer
	}
	hash := sha256.New()
	n, err := io.Copy(hash, io.LimitReader(f, limit+1))
	after, statErr := f.Stat()
	if err != nil || statErr != nil || ctx.Err() != nil || n != before.Size() || !sameOrcaArtifact(before, after) {
		return nil, "", ErrUnverifiedOrcaPeer
	}
	return before, hex.EncodeToString(hash.Sum(nil)), nil
}

func sameOrcaArtifact(a, b os.FileInfo) bool {
	return os.SameFile(a, b) && a.Size() == b.Size() && a.ModTime() == b.ModTime()
}
