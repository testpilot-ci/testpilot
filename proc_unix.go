//go:build !windows

package main

import (
	"context"
	"os/exec"
	"syscall"
)

func command(ctx context.Context, path string) *exec.Cmd {
	return exec.CommandContext(ctx, path)
}

func findBackend(path string) error {
	_, err := exec.LookPath(path)
	return err
}

// ownGroup runs the backend in a process group of its own, so that stopping
// it stops everything it started. It gets SIGTERM first, to clean up.
func ownGroup(cmd *exec.Cmd) {
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	cmd.Cancel = func() error { return syscall.Kill(-cmd.Process.Pid, syscall.SIGTERM) }
}

// killGroup kills whatever the backend left running.
func killGroup(cmd *exec.Cmd) {
	if cmd.Process != nil {
		syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL)
	}
}
