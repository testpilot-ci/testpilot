//go:build !windows

package main

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"runtime"
	"strings"
	"syscall"
)

// hostMemory returns how much memory the host has, and how much is free, in
// bytes. A Mac does not say what is free, so it counts as all of it.
func hostMemory() (total, free int64) {
	if runtime.GOOS == "darwin" {
		out, _ := exec.Command("sysctl", "-n", "hw.memsize").Output()
		fmt.Sscan(string(out), &total)
		return total, total
	}
	b, _ := os.ReadFile("/proc/meminfo")
	for line := range strings.Lines(string(b)) {
		var name string
		var kb int64
		fmt.Sscan(line, &name, &kb)
		switch name {
		case "MemTotal:":
			total = kb << 10
		case "MemAvailable:":
			free = kb << 10
		}
	}
	return total, free
}

func command(ctx context.Context, path string, args ...string) *exec.Cmd {
	return exec.CommandContext(ctx, path, args...)
}

func findProgram(path string) error {
	_, err := exec.LookPath(path)
	return err
}

// ownGroup runs a script in a process group of its own, so that stopping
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
