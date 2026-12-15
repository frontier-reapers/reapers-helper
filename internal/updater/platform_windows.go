//go:build windows

package updater

import (
	"fmt"
	"os"
	"os/exec"
	"time"

	"golang.org/x/sys/windows"
)

func replaceExecutable(targetPath, stagedPath string) (string, error) {
	backupPath := targetPath + ".old"
	_ = os.Remove(backupPath)

	if err := os.Rename(targetPath, backupPath); err != nil {
		return "", fmt.Errorf("move running executable aside: %w", err)
	}
	if err := os.Rename(stagedPath, targetPath); err != nil {
		if rollbackErr := os.Rename(backupPath, targetPath); rollbackErr != nil {
			return "", fmt.Errorf("install update (%v) and rollback failed (%v)", err, rollbackErr)
		}
		return "", fmt.Errorf("install update: %w", err)
	}
	return backupPath, nil
}

func relaunchExecutable(exePath string, args []string, waitPID int) error {
	cmd := exec.Command(exePath, args...)
	cmd.Env = mergeWaitPIDEnv(os.Environ(), waitPID)
	cmd.SysProcAttr = &windows.SysProcAttr{
		CreationFlags: windows.CREATE_NEW_PROCESS_GROUP,
	}
	if err := cmd.Start(); err != nil {
		return fmt.Errorf("relaunch updated binary: %w", err)
	}
	_ = cmd.Process.Release()
	return nil
}

func waitForPIDExit(pid int, timeout time.Duration) {
	if pid <= 0 {
		return
	}
	handle, err := windows.OpenProcess(windows.SYNCHRONIZE, false, uint32(pid))
	if err != nil {
		return
	}
	defer windows.CloseHandle(handle)

	waitMs := uint32(windows.INFINITE)
	if timeout > 0 {
		waitMs = uint32(timeout.Milliseconds())
	}
	_, _ = windows.WaitForSingleObject(handle, waitMs)
}
