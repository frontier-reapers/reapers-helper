//go:build !windows

package ghost

import "os/exec"

func hideWindow(*exec.Cmd) {}
