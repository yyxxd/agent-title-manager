package orcasync

import (
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"testing"

	"github.com/yyxxd/agent-title-manager/internal/engine"
	"golang.org/x/sys/windows"
)

func TestRenamePermitAfterPreparation(t *testing.T) {
	for _, tc := range []struct {
		path    string
		want    error
		permits int
	}{
		{filepath.Join(t.TempDir(), "missing.exe"), engine.ErrOrcaCLIStart, 0},
		{os.Args[0], engine.ErrSyncStale, 1},
	} {
		cmd := exec.CommandContext(t.Context(), tc.path, "chat", "rename", "-test.run=^$")
		hideWindow(cmd)
		calls := 0
		wait, err := startPermittedCLI(cmd, func(func() error) error { calls++; return engine.ErrSyncStale })
		if wait != nil || !errors.Is(err, tc.want) || calls != tc.permits {
			t.Fatalf("permits=%d err=%v", calls, err)
		}
		if calls > 0 && (cmd.ProcessState == nil || cmd.ProcessState.Success()) {
			t.Fatal("denied launcher was not terminated and reaped")
		}
	}
	for code, want := range map[error]error{
		windows.ERROR_NOT_SUPPORTED:    engine.ErrOrcaJobUnsupported,
		windows.ERROR_NOT_ENOUGH_QUOTA: engine.ErrOrcaJobQuota,
		windows.ERROR_ACCESS_DENIED:    engine.ErrOrcaJobDenied,
	} {
		if jobPreparationError(code) != want {
			t.Fatal(code)
		}
	}
}
