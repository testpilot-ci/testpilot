package main

import (
	"bufio"
	"context"
	"crypto/rand"
	"fmt"
	"io"
	"log/slog"
	"os"
	"slices"
	"strconv"
	"strings"
	"sync/atomic"
	"time"
)

// keepAlive keeps one slot filled with a runner until ctx is cancelled. The
// pause after a failure doubles each time, up to ten minutes, so that a
// broken image does not register runners all day.
func keepAlive(ctx context.Context, cfg config, svc service, slot int) {
	failures := 0
	for ctx.Err() == nil {
		name := fmt.Sprintf("%s-%s-%d-%s", cfg.Host, cfg.Pool, slot, strings.ToLower(rand.Text()[:6]))
		err := once(ctx, cfg, svc, name, slot)
		if err == nil || ctx.Err() != nil {
			failures = 0
			continue
		}
		failures++
		pause := min(cfg.Retry<<min(failures-1, 10), max(cfg.Retry, 10*time.Minute))
		slog.Error("runner failed", "runner", name, "err", err, "retry_in", pause)
		if failures == 5 {
			slog.Error("five runners in a row have failed. Check the backend and its image with testpilot check --boot.", "pool", cfg.Pool, "slot", slot)
		}
		select {
		case <-ctx.Done():
		case <-time.After(pause):
		}
	}
}

// once registers a runner, runs the backend for it, and cleans up after it.
func once(ctx context.Context, cfg config, svc service, name string, slot int) error {
	reg, err := svc.Start(ctx, name, cfg.Labels)
	if err != nil {
		return err
	}
	defer func() {
		// The service removes a runner once its job is done. This catches
		// the ones that never got that far.
		ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 30*time.Second)
		defer cancel()
		if err := svc.Stop(ctx, reg); err != nil {
			slog.Warn("could not delete runner", "runner", name, "err", err)
		}
	}()

	// A runner that has waited longer than RUNNER_TTL is replaced. A service
	// refuses to stop a runner that is running a job, so asking it first
	// means a busy runner is never cut short.
	parent := ctx
	ctx, stop := context.WithCancel(ctx)
	defer stop()
	var expired atomic.Bool
	if cfg.TTL > 0 {
		t := time.AfterFunc(cfg.TTL, func() {
			if svc.Stop(ctx, reg) == nil {
				expired.Store(true)
				stop()
			}
		})
		defer t.Stop()
	}

	r := newRun(cfg, name, slot)
	log := openRunLog(cfg.LogDir, r)
	slog.Info("runner started", "runner", name)
	err = backend(ctx, cfg, name, reg.key, slot, func(s string) { r.line(s); log.line(s) })
	stopped := parent.Err() != nil && !expired.Load()
	if expired.Load() || stopped {
		err = nil
	}
	rec := r.finish(err, expired.Load())
	if stopped && rec.Result == "" {
		rec.Result = "stopped"
	}
	if gh, ok := svc.(*GitHub); ok && rec.RunID != "" && !stopped {
		ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
		if d, err := gh.QueueTime(ctx, rec.Repository, rec.RunID, rec.RunAttempt, name); err == nil {
			ms := d.Milliseconds()
			rec.QueueMS = &ms
		}
		cancel()
	}
	log.close(&rec)
	slog.Info("runner finished", "runner", name, "result", rec.Result, "repository", rec.Repository,
		"job_ms", rec.JobMS, "total_ms", rec.TotalMS, "expired", rec.Expired, "err", rec.Error)
	return err
}

// backend runs the backend script, passing each line it prints to onLine and
// echoing it to standard output. A timeout or shutdown stops everything the
// script started, not just the script.
func backend(ctx context.Context, cfg config, name, key string, slot int, onLine func(string)) error {
	ctx, cancel := context.WithTimeout(ctx, cfg.Timeout)
	defer cancel()

	pr, pw, err := os.Pipe()
	if err != nil {
		return err
	}
	defer pr.Close()

	// The service's credentials stay with Testpilot.
	env := slices.DeleteFunc(os.Environ(), func(kv string) bool { k, _, _ := strings.Cut(kv, "="); return secret(k) })
	env = append(env, cfg.Env...)

	cmd := command(ctx, cfg.Run)
	cmd.Env = append(env, "TESTPILOT_NAME="+name, "TESTPILOT_KEY="+key, "TESTPILOT_SLOT="+strconv.Itoa(slot))
	cmd.Stdout, cmd.Stderr = pw, pw
	ownGroup(cmd)
	cmd.WaitDelay = 2 * time.Minute

	done := make(chan struct{})
	go func() {
		defer close(done)
		sc := bufio.NewScanner(pr)
		sc.Buffer(nil, 1<<20)
		for sc.Scan() {
			line := strings.TrimSuffix(sc.Text(), "\r")
			onLine(line)
			fmt.Printf("[%s] %s\n", name, line)
		}
		io.Copy(io.Discard, pr)
	}()

	err = cmd.Run()
	killGroup(cmd)
	pw.Close()
	<-done
	return err
}
