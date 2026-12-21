package orcasync

import (
	"context"
	"encoding/json"
	"errors"
	"net"
	"os"
	"path/filepath"
	"testing"
	"testing/synctest"
	"time"

	"github.com/yyxxd/agent-title-manager/internal/platform"
)

func TestReviewedReleaseIdentityAndCapability(t *testing.T) {
	const current = "f1150c22c4a27569bc57085882602569c984730a6c66301988ea82d5db4fa3cd"
	for _, id := range []string{desktopASAR, current} {
		r, ok := desktopReleases[id]
		if !ok {
			t.Fatal("missing reviewed contract", id)
		}
		for name, tree := range r.trees() {
			if tree.files <= 0 || len(tree.digest) != 64 || tree == desktopReleases[current].trees()[name] && id != current {
				t.Fatal("missing or mixed release", name)
			}
		}

	}
	root := t.TempDir()
	if err := os.Mkdir(filepath.Join(root, "resources"), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "resources", "app.asar"), []byte("1.4.314"), 0600); err != nil {
		t.Fatal(err)
	}
	if p, err := auditDesktopOrca(t.Context(), filepath.Join(root, "Orca.exe"), time.Now()); p != nil || !errors.Is(err, ErrOrcaRelease) {
		t.Fatal("version label trusted", err)
	}
}

func TestDesktopAuditRetrySwitchAndInvalidation(t *testing.T) {
	var c desktopAuditCache
	defer func() { c.proof.close() }()
	proc := platform.LocalProcess{PID: 7, Started: 11}
	calls := 0
	root := t.TempDir()
	audit := func(context.Context) (*desktopArtifacts, error) {
		calls++
		if calls == 1 {
			return nil, ErrOrcaRelease
		}
		p := &desktopArtifacts{identity: desktopASAR, dirs: map[string]os.FileInfo{}}
		if !p.watch(root, true) {
			return nil, ErrUnverifiedOrcaPeer
		}
		return p, nil
	}
	for range 2 {
		if _, _, err := c.verify(t.Context(), proc, audit); !errors.Is(err, ErrOrcaRelease) {
			t.Fatal(err)
		}
	}
	if calls != 1 {
		t.Fatal("failure did not back off")
	}
	proc.Started++
	valid, id, err := c.verify(t.Context(), proc, audit)
	if err != nil || id != desktopASAR || !valid() {
		t.Fatal(err)
	}
	if _, _, err := c.verify(t.Context(), proc, audit); err != nil || calls != 2 {
		t.Fatal("cache miss", err)
	}
	if err := os.WriteFile(filepath.Join(root, "changed"), []byte("x"), 0600); err != nil {
		t.Fatal(err)
	}
	for until := time.Now().Add(time.Second); valid() && time.Now().Before(until); {
		time.Sleep(time.Millisecond)
	}
	if valid() {
		t.Fatal("change ignored")
	}
	if _, _, err := c.verify(t.Context(), proc, audit); !errors.Is(err, ErrUnverifiedOrcaPeer) || calls != 2 {
		t.Fatal("changed process re-admitted", err)
	}
	proc.Started++
	if _, _, err := c.verify(t.Context(), proc, audit); err != nil || calls != 3 || valid() {
		t.Fatal("old proof reused", err)
	}
}

func TestColdDesktopAuditOutlivesShortRequests(t *testing.T) {
	root := t.TempDir()
	synctest.Test(t, func(t *testing.T) {
		var cache desktopAuditCache
		defer func() { cache.proof.close() }()
		proc := platform.LocalProcess{PID: 7, Started: 11}
		calls := 0
		audit := func(ctx context.Context) (*desktopArtifacts, error) {
			calls++
			select {
			case <-time.After(29 * time.Second):
			case <-ctx.Done():
				return nil, ctx.Err()
			}
			p := &desktopArtifacts{identity: desktopASAR, dirs: map[string]os.FileInfo{}}
			if !p.watch(root, true) {
				return nil, ErrUnverifiedOrcaPeer
			}
			return p, nil
		}
		for _, seconds := range []int{4, 8, 15, 18, 24} {
			go func() {
				ctx, cancel := context.WithTimeout(t.Context(), time.Duration(seconds)*time.Second)
				defer cancel()
				if _, _, err := cache.verify(ctx, proc, audit); !errors.Is(err, context.DeadlineExceeded) {
					t.Errorf("%ds request: %v", seconds, err)
				}
			}()
		}
		time.Sleep(25 * time.Second)
		synctest.Wait()
		start := time.Now()
		valid, _, err := cache.verify(t.Context(), proc, audit)
		if err != nil || !valid() || calls != 1 || time.Since(start) != 4*time.Second {
			t.Fatalf("audit count %d, remaining wait %v, error %v", calls, time.Since(start), err)
		}
	})
}

func TestDesktopAuditLateCompletion(t *testing.T) {
	var c desktopAuditCache
	start, finish := make(chan struct{}), make(chan struct{})
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	old := platform.LocalProcess{PID: 1}
	returned := make(chan error, 1)
	go func() {
		_, _, err := c.verify(ctx, old, func(context.Context) (*desktopArtifacts, error) { close(start); <-finish; return nil, ErrOrcaRelease })
		returned <- err
	}()
	<-start
	c.Lock()
	pending := c.pending
	c.Unlock()
	cancel()
	if !errors.Is(<-returned, context.Canceled) {
		t.Fatal("caller did not cancel")
	}
	newer := platform.LocalProcess{PID: 2}
	fail := func(context.Context) (*desktopArtifacts, error) { return nil, ErrOrcaCapability }
	_, _, err := c.verify(t.Context(), newer, fail)
	close(finish)
	<-pending
	if !errors.Is(err, ErrOrcaCapability) || c.failure != ErrOrcaCapability {
		t.Fatal("old audit replaced new result")
	}
}

func TestConditionalRenameFromAuthenticatedStatus(t *testing.T) {
	const base = "agent-session.structured.rename.v1"
	const expected = "agent-session.rename.expected-name.v1"
	for _, caps := range [][]string{nil, {base}, {expected}, {base, "agent-session.rename.phone.v1"}, {base, expected}} {
		for _, version := range []string{"1.4.310", "1.4.314", "future"} {
			client, server := net.Pipe()
			go func() {
				defer server.Close()
				var req struct{ ID, Method string }
				if json.NewDecoder(server).Decode(&req) != nil || req.Method != "status.get" {
					return
				}
				result := map[string]any{"runtimeId": "runtime", "hostDescriptor": map[string]string{"installationId": "source"}, "appVersion": version, "capabilities": caps}
				_ = json.NewEncoder(server).Encode(map[string]any{"id": req.ID, "ok": true, "result": result})
			}()
			p, err := authenticateOrcaPipe(t.Context(), client, orcaSource{"runtime", "source"}, "fixture", func() bool { return true })
			if err != nil {
				t.Fatal(err)
			}
			err = requireConditionalRename(p.capabilities)
			p.close()
			if (err == nil) != (len(caps) == 2 && caps[1] == expected) {
				t.Fatalf("version %s caps %v err %v", version, caps, err)
			}
		}
	}
}
