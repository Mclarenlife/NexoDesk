package updates

import (
	"context"
	"errors"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"time"
)

// Launch starts a copy of the currently trusted updater outside the app folder.
// It is never launched from downloaded executable code before replacement.
func (m *Manager) Launch(executable string, parentPID int) error {
	if parentPID <= 0 || parentPID != os.Getppid() {
		return errors.New("update must be scheduled by the desktop parent")
	}
	state, err := m.load()
	if err != nil {
		return err
	}
	if m.preparedOperation == "" || state.Status != "waiting" || state.OperationID != m.preparedOperation {
		return errors.New("scheduled operation changed")
	}
	workerDir := filepath.Join(m.StateDir, "worker-"+token())
	if err := os.Mkdir(workerDir, 0700); err != nil {
		return err
	}
	name := "nexodesk-updater"
	if runtime.GOOS == "windows" {
		name += ".exe"
	}
	path := filepath.Join(workerDir, name)
	in, err := os.Open(executable)
	if err != nil {
		return err
	}
	defer in.Close()
	out, err := os.OpenFile(path, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0700)
	if err != nil {
		return err
	}
	_, err = io.Copy(out, in)
	closeErr := out.Close()
	if err != nil {
		return err
	}
	if closeErr != nil {
		return closeErr
	}
	cmd := exec.Command(path, "--apply-state", m.StatePath(), "--parent-pid", strconv.Itoa(parentPID), "--operation", m.preparedOperation)
	detach(cmd)
	if err = cmd.Start(); err != nil {
		return err
	}
	return cmd.Process.Release()
}
func (m *Manager) WaitAndApply(ctx context.Context, parentPID int, operationIDs ...string) error {
	operationID := m.preparedOperation
	if len(operationIDs) > 1 {
		return errors.New("invalid operation identity")
	}
	if len(operationIDs) == 1 {
		operationID = operationIDs[0]
	}
	if operationID == "" {
		return errors.New("missing scheduled operation identity")
	}
	if parentPID <= 0 {
		return errors.New("invalid desktop parent")
	}
	ticker := time.NewTicker(time.Second)
	defer ticker.Stop()
	for {
		state, e := m.load()
		if e != nil {
			return e
		}
		if state.Status != "waiting" || state.OperationID != operationID {
			return errors.New("scheduled update was cancelled")
		}
		if deadline, e := time.Parse(time.RFC3339, state.WaitUntil); e != nil || !deadline.After(time.Now()) {
			_ = m.FailWaiting(operationID, "等待退出已超时，本次操作已取消。")
			return context.DeadlineExceeded
		}
		alive, err := parentAlive(parentPID)
		if err != nil {
			_ = m.FailWaiting(operationID, "无法确认主程序状态，更新已取消；当前版本保持不变。")
			return err
		}
		if !alive {
			break
		}
		select {
		case <-ctx.Done():
			_ = m.FailWaiting(operationID, "等待退出已超时，更新已取消。请结束远程会话并退出 NexoDesk 后重试。")
			return ctx.Err()
		case <-ticker.C:
		}
	}
	// The GUI-owned helper notices its parent exit every two seconds. Give it a
	// bounded grace period, then let rename fail safely if anything still holds it.
	select {
	case <-ctx.Done():
		_ = m.FailWaiting(operationID, "更新等待已取消，当前版本保持不变。")
		return ctx.Err()
	case <-time.After(3 * time.Second):
	}
	if err := m.Apply(operationID); err != nil {
		_ = m.FailWaiting(operationID, "安装未完成，旧版或完整备份已保留。请关闭其他 NexoDesk 进程后重试；仍失败时请手动恢复备份。")
		return err
	}
	return nil
}
