package canary

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/yyxxd/agent-title-manager/internal/engine"
	"golang.org/x/sys/windows"
)

func TestCanaryFixtureWritesOnlyTheBoundOrcaFile(t *testing.T) {
	root := t.TempDir()
	protectCanaryFixture(t, root)
	data := filepath.Join(root, "data")
	seed, err := engine.Open(data, nil)
	if err != nil {
		t.Fatal(err)
	}
	if err := seed.Close(); err != nil {
		t.Fatal(err)
	}
	fixtures := filepath.Join(root, "title-fixtures")
	if err := os.Mkdir(fixtures, 0700); err != nil {
		t.Fatal(err)
	}
	target := engine.CanaryTarget{Agent: "pi", Entry: "orca", SourceScope: strings.Repeat("a", 64),
		NativeScope: strings.Repeat("b", 64), NativeID: "fixture-native", OrcaID: "fixture-orca", Revision: "revision",
		Generation: 1, CreatedAfter: time.Now().Add(-time.Second).UnixMilli(), Title: "Confirmed fixture title"}
	config := Config{Root: root, DataDir: data, Mode: "allow-test", Lease: NewNonce(), Expires: time.Now().Add(time.Minute),
		Target: target, NativeTitleFile: filepath.Join(fixtures, "native.txt"), OrcaTitleFile: filepath.Join(fixtures, "orca.txt")}
	unrelated := filepath.Join(fixtures, "unrelated.txt")
	for _, path := range []string{config.NativeTitleFile, config.OrcaTitleFile, unrelated} {
		if err := os.WriteFile(path, nil, 0600); err != nil {
			t.Fatal(err)
		}
	}
	path := filepath.Join(root, "lease.json")
	wire, err := json.Marshal(config)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, wire, 0600); err != nil {
		t.Fatal(err)
	}
	protectCanaryFixture(t, path)
	cfg, err := Load(path)
	if err != nil {
		t.Fatal(err)
	}
	ctx := t.Context()
	if err := cfg.Consume(); err != nil {
		t.Fatal(err)
	}
	writes := make(chan error, 1)
	core, err := engine.OpenCanary(data, target, cfg.Live, func(ctx context.Context, id, before, desired string) error {
		err := cfg.WriteFixtureOrca(ctx, id, before, desired)
		writes <- err
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	defer core.Close()
	core.SetCanaryProof(cfg.Proof)
	source := engine.SessionSource{Agent: target.Agent, Entry: target.Entry, Scope: target.SourceScope}
	sighting := engine.SessionSighting{SessionID: target.OrcaID, NativeID: target.NativeID, NativeScope: target.NativeScope,
		Verified: true, State: "ready", Revision: target.Revision}
	if err := core.ObserveSessions(ctx, source, []engine.SessionSighting{sighting}, nil); err != nil {
		t.Fatal(err)
	}
	call := func(method string, args map[string]any, result any) {
		t.Helper()
		body, err := json.Marshal(args)
		if err != nil {
			t.Fatal(err)
		}
		reply, err := core.Handle(ctx, method, body)
		if err != nil {
			t.Fatal(err)
		}
		resp, err := json.Marshal(reply)
		if err != nil {
			t.Fatal(err)
		}
		if err := json.Unmarshal(resp, result); err != nil {
			t.Fatal(err)
		}
	}
	params := map[string]any{"agent": target.Agent, "sessionId": target.NativeID, "sourceScope": target.NativeScope,
		"revision": target.Revision, "currentTitle": "", "nativeWriteProtocol": 2}
	var claim struct {
		Status    string
		Canary    *engine.CanaryWriteProof
		Candidate struct{ ID, WriteToken string }
	}
	call("title.claim", params, &claim)
	params["id"], params["writeToken"] = claim.Candidate.ID, claim.Candidate.WriteToken
	call("title.claim", params, &claim)
	if claim.Status != "authorized" || claim.Canary == nil {
		t.Fatalf("missing fixture permit: %s", claim.Status)
	}
	if err := os.WriteFile(cfg.NativeTitleFile, []byte(target.Title), 0600); err != nil {
		t.Fatal(err)
	}
	var receipt struct{ Accepted bool }
	call("title.ack", map[string]any{"agent": target.Agent, "sessionId": target.NativeID, "id": params["id"],
		"writeToken": params["writeToken"], "sourceScope": target.NativeScope, "observedTitle": target.Title}, &receipt)
	if !receipt.Accepted {
		t.Fatal("fixture receipt rejected")
	}
	core.PumpCanarySync()
	select {
	case err := <-writes:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("no Orca fixture delivery")
	}
	for path, wanted := range map[string]string{cfg.NativeTitleFile: target.Title, cfg.OrcaTitleFile: target.Title, unrelated: ""} {
		got, err := os.ReadFile(path)
		if err != nil || string(got) != wanted {
			t.Fatalf("fixture readback mismatch: %v", err)
		}
	}
}

func TestCanaryConfigRevocationExpiryAndSingleUse(t *testing.T) {
	root := t.TempDir()
	protectCanaryFixture(t, root)
	dir := filepath.Join(root, "data")
	if err := os.Mkdir(dir, 0700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("ATM_DATA_DIR", dir)
	path := filepath.Join(root, "config.json")
	c := Config{Root: root, DataDir: dir, Mode: "observe", Lease: NewNonce(), Expires: time.Now().Add(time.Minute)}
	writeConfig := func() {
		t.Helper()
		content, err := json.Marshal(c)
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, content, 0600); err != nil {
			t.Fatal(err)
		}
		protectCanaryFixture(t, path)
	}
	if _, err := Load(path); err == nil {
		t.Fatal("missing configuration accepted")
	}
	writeConfig()
	loaded, err := Load(path)
	if err != nil || !loaded.Live() {
		t.Fatalf("verified config denied: %v", err)
	}
	scope, err := loaded.Scope(NewNonce())
	if err != nil || scope == "" {
		t.Fatalf("missing derived pipe scope: %v", err)
	}
	if _, err := loaded.Scope(""); err == nil {
		t.Fatal("default pipe fallback")
	}
	if err := loaded.Consume(); err != nil {
		t.Fatal(err)
	}
	if err := loaded.Consume(); err == nil {
		t.Fatal("restart reused the same lease")
	}
	c.Expires = time.Now().Add(-time.Second)
	writeConfig()
	if _, err := Load(path); err == nil || loaded.Live() {
		t.Fatal("expired replacement kept an existing lease active")
	}
	c.Expires = time.Now().Add(time.Minute)
	c.Mode = "allow-test"
	c.Target = engine.CanaryTarget{Agent: "pi", Entry: "native"}
	writeConfig()
	if _, err := Load(path); err == nil {
		t.Fatal("incomplete target accepted")
	}
}

func protectCanaryFixture(t *testing.T, path string) {
	t.Helper()
	user, err := windows.GetCurrentProcessToken().GetTokenUser()
	if err != nil {
		t.Fatal(err)
	}
	sid := user.User.Sid
	sd, err := windows.SecurityDescriptorFromString("D:P(A;;FA;;;SY)(A;;FA;;;" + sid.String() + ")")
	if err != nil {
		t.Fatal(err)
	}
	acl, _, err := sd.DACL()
	if err != nil {
		t.Fatal(err)
	}
	err = windows.SetNamedSecurityInfo(path, windows.SE_FILE_OBJECT,
		windows.DACL_SECURITY_INFORMATION|windows.PROTECTED_DACL_SECURITY_INFORMATION|windows.OWNER_SECURITY_INFORMATION,
		sid, nil, acl, nil)
	if err != nil {
		t.Fatal(err)
	}
}
