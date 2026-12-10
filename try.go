package main

import (
	"archive/tar"
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"os/signal"
	"strings"
	"syscall"
	"time"
)

// tryCommand runs a command on the files in this folder, in a machine like
// the ones a pool's jobs get, which is then deleted. It needs no service, so
// anyone can try their work before they push it.
func tryCommand(args []string) error {
	if len(args) < 2 {
		return errors.New("testpilot try takes a pool's settings file and a command, such as\n  testpilot try pools/linux.env make test")
	}
	vars, err := readFiles(args[:1])
	if err != nil {
		return err
	}
	vars["LOG_DIR"] = "off" // the pool did not run this
	e := env{vars: vars}
	cfg := e.config()
	if err := errors.Join(e.errs...); err != nil {
		return err
	}
	if _, free := hostMemory(); free > 0 && cfg.Memory > free {
		return errors.New("the host has too little memory free for this machine, so try again later or lower MEMORY")
	}
	files, err := packFiles()
	if err != nil {
		return err
	}
	defer os.Remove(files.Name())
	defer files.Close()

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	ctx, cancel := context.WithTimeout(ctx, cfg.Timeout)
	defer cancel()
	// Any shell can run this, even the one in Windows.
	line := "cd && mkdir work && cd work && tar -xf - && (" + strings.Join(args[1:], " ") + ")"
	name := fmt.Sprintf("%s-%s-%d-%s", cfg.Host, cfg.Pool, cfg.Size, strings.ToLower(rand.Text()[:6]))
	cmd := command(ctx, cfg.Run, "try", line)
	// The slot after the pool's last is free to use while the pool runs.
	cmd.Env = backendEnv(cfg, name, "", cfg.Size)
	cmd.Stdin, cmd.Stdout, cmd.Stderr = files, os.Stdout, os.Stderr
	ownGroup(cmd)
	cmd.WaitDelay = 2 * time.Minute
	err = cmd.Run()
	killGroup(cmd)
	if ctx.Err() == context.DeadlineExceeded {
		return errors.New("the command outlasted JOB_TIMEOUT")
	}
	return err
}

// packFiles puts this folder's files in a temporary tar file. They are the
// ones git knows, or would if they were added, so whatever git ignores, such
// as passwords, stays here.
func packFiles() (f *os.File, err error) {
	list := exec.Command("git", "ls-files", "-z", "--cached", "--others", "--exclude-standard")
	list.Stderr = os.Stderr
	names, err := list.Output()
	if err != nil {
		return nil, errors.New("testpilot try needs a folder that is in git")
	}
	if f, err = os.CreateTemp("", "testpilot-try"); err != nil {
		return nil, err
	}
	defer func() {
		if err != nil {
			f.Close()
			os.Remove(f.Name())
		}
	}()
	w := tar.NewWriter(f)
	for name := range strings.SplitSeq(strings.TrimSuffix(string(names), "\x00"), "\x00") {
		// A file can be deleted and git not know it yet.
		if err := packFile(w, name); err != nil && !errors.Is(err, fs.ErrNotExist) {
			return nil, err
		}
	}
	if err := w.Close(); err != nil {
		return nil, err
	}
	_, err = f.Seek(0, io.SeekStart)
	return f, err
}

func packFile(w *tar.Writer, name string) error {
	info, err := os.Lstat(name)
	if err != nil {
		return err
	}
	link, err := "", error(nil)
	switch {
	case info.Mode()&fs.ModeSymlink != 0:
		if link, err = os.Readlink(name); err != nil {
			return err
		}
	case !info.Mode().IsRegular():
		return nil // such as a submodule
	}
	h, err := tar.FileInfoHeader(info, link)
	if err != nil {
		return err
	}
	h.Name = name
	if link != "" {
		return w.WriteHeader(h)
	}
	f, err := os.Open(name)
	if err != nil {
		return err
	}
	defer f.Close()
	if err := w.WriteHeader(h); err != nil {
		return err
	}
	_, err = io.Copy(w, f)
	return err
}
