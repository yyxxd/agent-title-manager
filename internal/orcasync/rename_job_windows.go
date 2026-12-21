package orcasync

import (
	"bytes"
	"encoding/json"
	"errors"
	"os/exec"
	"unsafe"

	"github.com/yyxxd/agent-title-manager/internal/engine"
	"golang.org/x/sys/windows"
)

// 只有启动器正常退出且收到完整的官方 JSON 回包，才能排除后代仅持有
// 输出句柄造成的 WaitDelay。运行时身份、目标名称及写入回执仍由调用方核对。
func waitCLIOutput(cmd *exec.Cmd, out *bytes.Buffer) ([]byte, error) {
	err := cmd.Wait()
	raw := out.Bytes()
	if (err == nil || errors.Is(err, exec.ErrWaitDelay)) && cmd.ProcessState != nil && cmd.ProcessState.ExitCode() == 0 {
		// A launcher can leave stdout inherited by a short-lived descendant.
		// Decode exactly one complete JSON frame.  Harness/status text after the
		// frame is ignored, while another JSON-looking frame is rejected so an
		// extra or truncated response can never be accepted as success.
		var frameBytes json.RawMessage
		dec := json.NewDecoder(bytes.NewReader(raw))
		if dec.Decode(&frameBytes) != nil {
			return raw, err
		}
		var tail []byte
		if dec.More() {
			return raw, err
		}
		offset := dec.InputOffset()
		if offset < int64(len(raw)) {
			tail = bytes.TrimSpace(raw[offset:])
			if len(tail) > 0 && (tail[0] == '{' || tail[0] == '[') {
				return raw, err
			}
		}
		var frame struct {
			OK     bool
			Result json.RawMessage
			Meta   struct{ RuntimeID string } `json:"_meta"`
		}
		if json.Unmarshal(frameBytes, &frame) == nil && frame.OK && frame.Meta.RuntimeID != "" && len(frame.Result) > 0 && !bytes.Equal(frame.Result, []byte("null")) {
			return frameBytes, nil
		}
	}
	return raw, err
}

var resumeOrcaLauncher = windows.NewLazySystemDLL("ntdll.dll").NewProc("NtResumeProcess")

// 仅用于一次性 chat rename。先暂停再绑定匿名 Job，避免启动器抢先派生。
// 不枚举 PID，不接管已运行的 Orca、服务端或其他调用。
func startRenameJob(cmd *exec.Cmd, out *bytes.Buffer) (cliWait, error) {
	return startRenameWithPermit(cmd, out, nil)
}

// 启动和绑定期间进程保持暂停。只有完成持久化许可后才允许运行。
// 一旦尝试恢复执行，即使返回错误也不能推断请求未发出。
func startRenameWithPermit(cmd *exec.Cmd, out *bytes.Buffer, permit cliPermit) (cliWait, error) {
	if err := resumeOrcaLauncher.Find(); err != nil {
		return nil, engine.ErrOrcaJobUnsupported
	}
	job, err := windows.CreateJobObject(nil, nil)
	if err != nil {
		return nil, jobPreparationError(err)
	}
	var limits windows.JOBOBJECT_EXTENDED_LIMIT_INFORMATION
	limits.BasicLimitInformation.LimitFlags = windows.JOB_OBJECT_LIMIT_KILL_ON_JOB_CLOSE
	if _, err = windows.SetInformationJobObject(job, windows.JobObjectExtendedLimitInformation, uintptr(unsafe.Pointer(&limits)), uint32(unsafe.Sizeof(limits))); err != nil {
		windows.CloseHandle(job)
		return nil, jobPreparationError(err)
	}
	cmd.SysProcAttr.CreationFlags |= windows.CREATE_SUSPENDED
	cmd.Cancel = func() error {
		// 取消可能早于 Job 绑定，此时也要终止尚未运行的启动器。
		killErr := cmd.Process.Kill()
		if err := windows.TerminateJobObject(job, 1); err != nil {
			return err
		}
		return killErr
	}
	if err = cmd.Start(); err != nil {
		windows.CloseHandle(job)
		if classified := jobPreparationError(err); classified != engine.ErrOrcaJobSetup {
			return nil, classified
		}
		return nil, engine.ErrOrcaCLIStart
	}
	var bindErr error
	err = cmd.Process.WithHandle(func(h uintptr) { bindErr = windows.AssignProcessToJobObject(job, windows.Handle(h)) })
	if err == nil {
		err = bindErr
	}
	if err != nil {
		err = jobPreparationError(err)
	} else {
		resume := func() error {
			var status uintptr
			if err := cmd.Process.WithHandle(func(h uintptr) { status, _, _ = resumeOrcaLauncher.Call(h) }); err != nil {
				return err
			}
			if status != 0 {
				return windows.NTStatus(status)
			}
			return nil
		}
		if permit != nil {
			err = permit(resume)
		} else {
			err = resume()
		}
	}
	if err != nil {
		_ = cmd.Process.Kill()
		_ = cmd.Wait()
		windows.CloseHandle(job)
		return nil, err
	}
	return func() ([]byte, error) { defer windows.CloseHandle(job); return waitCLIOutput(cmd, out) }, nil
}

func jobPreparationError(err error) error {
	if errors.Is(err, windows.ERROR_NOT_ENOUGH_QUOTA) {
		return engine.ErrOrcaJobQuota
	}
	if errors.Is(err, windows.ERROR_NOT_SUPPORTED) || errors.Is(err, windows.ERROR_CALL_NOT_IMPLEMENTED) {
		return engine.ErrOrcaJobUnsupported
	}
	if errors.Is(err, windows.ERROR_ACCESS_DENIED) {
		return engine.ErrOrcaJobDenied
	}
	return engine.ErrOrcaJobSetup
}
