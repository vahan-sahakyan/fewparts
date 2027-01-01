//go:build unix

package pages

import (
	"os/exec"
	"syscall"
)

// alone gives a program a group of its own, so that all that it starts can be stopped with it.
func alone(cmd *exec.Cmd) { cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true} }

func kill(cmd *exec.Cmd) { syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL) }
