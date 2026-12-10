package main

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"unsafe"
)

// hostMemory returns how much memory the host has, and how much is free, in
// bytes.
func hostMemory() (total, free int64) {
	var m struct {
		length, load                                                     uint32
		total, free, totalPage, freePage, totalVirtual, freeVirtual, ext uint64
	}
	m.length = uint32(unsafe.Sizeof(m))
	syscall.NewLazyDLL("kernel32.dll").NewProc("GlobalMemoryStatusEx").Call(uintptr(unsafe.Pointer(&m)))
	return int64(m.total), int64(m.free)
}

// command runs PowerShell scripts through PowerShell, and anything else
// directly.
func command(ctx context.Context, path string, args ...string) *exec.Cmd {
	if isScript(path) {
		args = append([]string{"-NoProfile", "-NonInteractive", "-ExecutionPolicy", "Bypass", "-File", path}, args...)
		return exec.CommandContext(ctx, "powershell.exe", args...)
	}
	return exec.CommandContext(ctx, path, args...)
}

func findProgram(path string) error {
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
