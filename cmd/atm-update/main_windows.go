package main

import (
	"fmt"
	"os"
	"path/filepath"
	"time"

	"github.com/yyxxd/agent-title-manager/internal/update"
)

// atm-update is launched by the desktop app after verification. It waits for
// the app to exit, runs the original NSIS installer and restarts the result.
func main() {
	if len(os.Args) != 2 {
		fmt.Fprintln(os.Stderr, "用法: atm-update.exe <交接参数.json>")
		os.Exit(2)
	}
	handoff, err := update.ReadHandoff(os.Args[1])
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(2)
	}
	logPath := filepath.Join(handoff.DataDir, "update-helper.log")
	log, logErr := os.OpenFile(logPath, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0600)
	if logErr == nil {
		defer log.Close()
		fmt.Fprintf(log, "start pid=%d isolated=%t\n", handoff.AppPID, handoff.Isolated)
	}
	started := time.Now()
	status := update.RunHandoffWithStatus(handoff, update.NewWindowsHelper(handoff).Deps(update.PublicKey()), func(status update.Status) error {
		return update.WriteStatus(handoff.DataDir, status)
	})
	if logErr == nil {
		elapsed := time.Since(started).Milliseconds()
		if status.OK {
			fmt.Fprintf(log, "result ok=true message=已更新到 %s elapsed_ms=%d\n", status.Version, elapsed)
		} else {
			fmt.Fprintf(log, "result ok=false elapsed_ms=%d\n", elapsed)
		}
	}
	if !status.OK {
		os.Exit(1)
	}
}
