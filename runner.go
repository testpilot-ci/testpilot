package main

import (
	"bufio"
	"context"
	"crypto/rand"
	"fmt"
	"io"
	"log/slog"
	"os"
	"os/exec"
	"slices"
	"strconv"
	"strings"
	"sync/atomic"
	"syscall"
	"time"
)

// keepAlive keeps one slot filled with a runner until ctx is cancelled.
func keepAlive(ctx context.Context, cfg config, gh *GitHub, slot int) {
	for ctx.Err() == nil {
		name := fmt.Sprintf("%s-%s-%d-%s", cfg.Host, cfg.Pool, slot, strings.ToLower(rand.Text()[:6]))
		if err := once(ctx, cfg, gh, name, slot); err != nil && ctx.Err() == nil {
			slog.Error("runner failed", "runner", name, "err", err, "retry_in", cfg.Retry)
			select {
			case <-ctx.Done():
			case <-time.After(cfg.Retry):
			}
		}
	}
}

// once registers a runner, runs the backend for it, and cleans up after it.
func once(ctx context.Context, cfg config, gh *GitHub, name string, slot int) error {
	id, jit, err := gh.JITConfig(ctx, name, cfg.Labels)
	if err != nil {
		return err
	}
	defer func() {
		// GitHub removes a runner once its job is done. This catches the
		// ones that never got that far.
		ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 30*time.Second)
		defer cancel()
		if err := gh.DeleteRunner(ctx, id); err != nil {
			slog.Warn("could not delete runner", "runner", name, "err", err)
		}
	}()

	// A runner that has waited longer than RUNNER_TTL is replaced. GitHub
	// refuses to delete a runner that is running a job, so asking it first
	// means a busy runner is never cut short.
	ctx, stop := context.WithCancel(ctx)
	defer stop()
	var expired atomic.Bool
	if cfg.TTL > 0 {
		t := time.AfterFunc(cfg.TTL, func() {
			if gh.DeleteRunner(ctx, id) == nil {
				expired.Store(true)
				stop()
			}
		})
		defer t.Stop()
	}

	r := newRun(cfg, name, slot)
	log := openRunLog(cfg.LogDir, r)
	slog.Info("runner started", "runner", name)
	err = backend(ctx, cfg, name, jit, slot, func(s string) { r.line(s); log.line(s) })
	if expired.Load() {
		err = nil
	}
	rec := r.finish(err, expired.Load())
	log.close(&rec)
	slog.Info("runner finished", "runner", name, "result", rec.Result, "repository", rec.Repository,
		"job_ms", rec.JobMS, "total_ms", rec.TotalMS, "expired", rec.Expired, "err", rec.Error)
	return err
}

// backend runs the backend script, passing each line it prints to onLine and
// echoing it to standard output. The script gets its own process group, so a
// timeout or shutdown stops everything it started, not just the script.
func backend(ctx context.Context, cfg config, name, jit string, slot int, onLine func(string)) error {
	ctx, cancel := context.WithTimeout(ctx, cfg.Timeout)
	defer cancel()

	pr, pw, err := os.Pipe()
	if err != nil {
		return err
	}
	defer pr.Close()

	// The App's credentials stay with testpilot.
	env := slices.DeleteFunc(os.Environ(), func(kv string) bool { return strings.HasPrefix(kv, "GITHUB_") })

	cmd := exec.CommandContext(ctx, cfg.Run)
	cmd.Env = append(env, "RUNNER_NAME="+name, "RUNNER_JIT="+jit, "RUNNER_SLOT="+strconv.Itoa(slot))
	cmd.Stdout, cmd.Stderr = pw, pw
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	cmd.Cancel = func() error { return syscall.Kill(-cmd.Process.Pid, syscall.SIGTERM) }
	cmd.WaitDelay = 2 * time.Minute

	done := make(chan struct{})
	go func() {
		defer close(done)
		sc := bufio.NewScanner(pr)
		sc.Buffer(nil, 1<<20)
		for sc.Scan() {
			onLine(sc.Text())
			fmt.Printf("[%s] %s\n", name, sc.Bytes())
		}
		io.Copy(io.Discard, pr)
	}()

	err = cmd.Run()
	if cmd.Process != nil {
		syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL)
	}
	pw.Close()
	<-done
	return err
}
