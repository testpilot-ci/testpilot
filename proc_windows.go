package main

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
)

// command runs PowerShell backends through PowerShell, and anything else
// directly.
func command(ctx context.Context, path string) *exec.Cmd {
	if isScript(path) {
		return exec.CommandContext(ctx, "powershell.exe", "-NoProfile", "-NonInteractive", "-ExecutionPolicy", "Bypass", "-File", path)
	}
	return exec.CommandContext(ctx, path)
}

func findBackend(path string) error {
	if isScript(path) {
		_, err := os.Stat(path)
		return err
	}
	_, err := exec.LookPath(path)
	return err
}

func isScript(path string) bool { return strings.EqualFold(filepath.Ext(path), ".ps1") }

// Windows has no process groups to signal, so a backend that must stop is
// killed together with everything it started. Backends clean up after an
// earlier run of their slot when they start, as hyperv.ps1 does.
func ownGroup(cmd *exec.Cmd) {
	cmd.SysProcAttr = &syscall.SysProcAttr{CreationFlags: syscall.CREATE_NEW_PROCESS_GROUP}
	cmd.Cancel = func() error {
		return exec.Command("taskkill", "/T", "/F", "/PID", strconv.Itoa(cmd.Process.Pid)).Run()
	}
}

// killGroup does nothing on Windows. Once the backend has exited its
// process ID may belong to another program.
func killGroup(*exec.Cmd) {}
