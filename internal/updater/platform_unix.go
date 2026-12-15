//go:build !windows

package updater

import (
	"fmt"
	"os"
	"os/exec"
	"syscall"
	"time"
)

func replaceExecutable(targetPath, stagedPath string) (string, error) {
	mode := os.FileMode(0o755)
	if info, err := os.Stat(targetPath); err == nil {
		mode = info.Mode().Perm() | 0o111
	}
	if err := os.Chmod(stagedPath, mode); err != nil {
		return "", fmt.Errorf("chmod staged binary: %w", err)
	}
	if err := os.Rename(stagedPath, targetPath); err != nil {
		return "", fmt.Errorf("replace executable: %w", err)
	}
	return "", nil
}

func relaunchExecutable(exePath string, args []string, waitPID int) error {
	cmd := exec.Command(exePath, args...)
	cmd.Env = mergeWaitPIDEnv(os.Environ(), waitPID)
	cmd.SysProcAttr = &syscall.SysProcAttr{
		Setsid: true,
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
	deadline := time.Now().Add(timeout)
	for {
		err := syscall.Kill(pid, 0)
		if err == syscall.ESRCH {
			return
		}
		if timeout > 0 && time.Now().After(deadline) {
			return
		}
		time.Sleep(50 * time.Millisecond)
	}
}
