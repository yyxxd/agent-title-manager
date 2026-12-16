package orcasync

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"
	"unsafe"

	"github.com/Microsoft/go-winio"
	"github.com/yyxxd/agent-title-manager/internal/engine"
	"github.com/yyxxd/agent-title-manager/internal/platform"
	"golang.org/x/sys/windows"
)

var localOrcaPipePID = windows.NewLazySystemDLL("kernel32.dll").NewProc("GetNamedPipeServerProcessId")
var localDriveProfile = regexp.MustCompile(`^[A-Za-z]:[\\/]`)

// The caller pins the process, profile, installation and artifact before
// dialing. A successful read by itself grants no title-writing capability.
type localOrcaPin struct {
	profile          string
	source           orcaSource
	process          platform.LocalProcess
	artifactIdentity string
	artifactProof    func() bool
}

func openPinnedOrcaPipe(ctx context.Context, pin localOrcaPin) (*authenticatedOrcaPipe, error) {
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	if !localDriveProfile.MatchString(pin.profile) || !nativeID.MatchString(pin.source.RuntimeID) ||
		pin.artifactProof == nil || !pin.process.Matches() || !pin.artifactProof() {
		return nil, ErrUnverifiedOrcaPeer
	}
	var metadata struct {
		RuntimeID, AuthToken string
		PID                  uint32
		StartedAt            int64
		Transports           []struct{ Kind, Endpoint string }
	}
	path := filepath.Join(pin.profile, "orca-runtime.json")
	wire, err := readOrcaPipeMetadata(path)
	defer clear(wire)
	if err != nil || json.Unmarshal(wire, &metadata) != nil ||
		metadata.RuntimeID != pin.source.RuntimeID || metadata.PID != pin.process.PID {
		return nil, ErrUnverifiedOrcaPeer
	}
	created := windows.Filetime{HighDateTime: uint32(pin.process.Started >> 32), LowDateTime: uint32(pin.process.Started)}
	if metadata.StartedAt < time.Unix(0, created.Nanoseconds()).UnixMilli() || metadata.StartedAt > time.Now().UnixMilli() {
		return nil, ErrUnverifiedOrcaPeer
	}
	name := fmt.Sprintf(`\\.\pipe\orca-%d-%s`, metadata.PID, metadata.RuntimeID[:4])
	var pipes int
	for _, transport := range metadata.Transports {
		if transport.Kind == "named-pipe" {
			if transport.Endpoint != name {
				return nil, ErrUnverifiedOrcaPeer
			}
			pipes++
		}
	}
	if pipes != 1 {
		return nil, ErrUnverifiedOrcaPeer
	}
	conn, err := winio.DialPipeAccessImpLevel(ctx, name, windows.GENERIC_READ|windows.GENERIC_WRITE, winio.PipeImpLevelIdentification)
	if err != nil {
		return nil, ErrUnavailable
	}
	handle, ok := conn.(interface{ Fd() uintptr })
	if !ok {
		conn.Close()
		return nil, ErrUnverifiedOrcaPeer
	}
	current := func() bool {
		var peer uint32
		ok, _, _ := localOrcaPipePID.Call(handle.Fd(), uintptr(unsafe.Pointer(&peer)))
		return ok != 0 && peer == pin.process.PID && pin.process.Matches() && pin.artifactProof()
	}
	p, err := authenticateOrcaPipe(ctx, conn, pin.source, metadata.AuthToken, current)
	if err == nil && pin.artifactIdentity != "" {
		p.startedAt = metadata.StartedAt
		p.incarnation = engine.DigestTitle(fmt.Sprintf("%s\x00%s\x00%d\x00%d\x00%s\x00%s\x00%s",
			strings.ToLower(filepath.Clean(pin.profile)), strings.ToLower(filepath.Clean(pin.process.Image)),
			pin.process.PID, pin.process.Started, pin.source.RuntimeID, pin.source.SourceID, pin.artifactIdentity))
	}
	return p, err
}

func readOrcaPipeMetadata(path string) ([]byte, error) {
	const maxMetadata = 64 << 10
	info, err := os.Lstat(path)
	if err != nil || !info.Mode().IsRegular() || !platform.UnredirectedPath(path, info) || info.Size() > maxMetadata {
		return nil, ErrUnverifiedOrcaPeer
	}
	file, err := os.Open(path)
	if err != nil {
		return nil, ErrUnverifiedOrcaPeer
	}
	defer file.Close()
	opened, err := file.Stat()
	if err != nil || !os.SameFile(info, opened) || !platform.HasSingleFileLink(file) {
		return nil, ErrUnverifiedOrcaPeer
	}
	wire, err := io.ReadAll(io.LimitReader(file, maxMetadata+1))
	if err != nil || len(wire) > maxMetadata {
		clear(wire)
		return nil, ErrUnverifiedOrcaPeer
	}
	return wire, nil
}
