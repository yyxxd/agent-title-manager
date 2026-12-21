package desktop

import (
	"context"
	"os"
	"os/exec"
	"runtime"
	"sync/atomic"
	"testing"
	"time"
	"unsafe"

	"github.com/yyxxd/agent-title-manager/internal/engine"
	"github.com/yyxxd/agent-title-manager/internal/orcasync"
	"golang.org/x/sys/windows"
)

// Opt-in isolated benchmark. The fake CLI is another copy of the test binary.
func TestIdleProcessTree(t *testing.T) {
	if os.Getenv("ATM_FAKE_CLI") == "1" {
		return
	}
	if os.Getenv("ATM_IDLE_BENCH") != "1" {
		t.Skip("opt-in process benchmark")
	}
	job, err := windows.CreateJobObject(nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer windows.CloseHandle(job)
	if err := windows.AssignProcessToJobObject(job, windows.CurrentProcess()); err != nil {
		t.Fatal(err)
	}
	cpu := func() int64 {
		var stats [6]int64
		if err := windows.QueryInformationJobObject(job, windows.JobObjectBasicAccountingInformation, uintptr(unsafe.Pointer(&stats)), uint32(unsafe.Sizeof(stats)), nil); err != nil {
			t.Fatal(err)
		}
		return stats[0] + stats[1]
	}
	for _, fail := range []bool{false, true} {
		for round := 1; round <= 3; round++ {
			core, err := engine.Open(t.TempDir(), func(context.Context, string, string, string) error { return nil })
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { _ = core.Close() })
			ctx, cancel := context.WithCancel(t.Context())
			var polls, starts atomic.Int32
			backend := Backend{InboxClaimDue: func(ctx context.Context, n int) ([]engine.InboxEntry, error) {
				polls.Add(1)
				return core.ClaimDueInbox(ctx, n)
			}}
			ingress := startIngress(ctx, backend)
			done := make(chan struct{})
			go func() { defer close(done); core.RunRegistryReceipts(ctx) }()
			stopped := make(chan struct{})
			go func() {
				defer close(stopped)
				runObserver(ctx, func() <-chan struct{} { return nil }, Observer{Select: func(context.Context) (string, error) { return "fixture", nil }, Run: func(ctx context.Context, _ string) error {
					if !fail {
						<-ctx.Done()
						return nil
					}
					starts.Add(1)
					cmd := exec.CommandContext(ctx, os.Args[0], "-test.run=^TestIdleProcessTree$")
					cmd.Env = append(os.Environ(), "ATM_FAKE_CLI=1")
					if err := cmd.Run(); err != nil && ctx.Err() == nil {
						t.Error(err)
					}
					return orcasync.ErrUnverifiedOrcaPeer
				}})
			}()
			time.Sleep(2 * time.Second)
			start := time.Now()
			before := cpu()
			time.Sleep(5 * time.Minute)
			elapsed := time.Since(start)
			t.Logf("identityFailure=%t round=%d CPU=%.5f%% logical=%d claims=%d fakeCLI=%d (counts include warmup)", fail, round, float64(cpu()-before)*10000/float64(elapsed)/float64(runtime.NumCPU()), runtime.NumCPU(), polls.Load(), starts.Load())
			cancel()
			ingress.stop()
			<-done
			<-stopped
			if err := core.Close(); err != nil {
				t.Fatal(err)
			}
		}
	}
}
