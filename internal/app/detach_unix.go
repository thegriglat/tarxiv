//go:build unix

package app

import (
	"os/exec"
	"syscall"
)

// detach puts the opener in its own session: terminal signals (Ctrl-C in
// the TUI) do not reach it and it outlives tarxiv.
func detach(cmd *exec.Cmd) { cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true} }
