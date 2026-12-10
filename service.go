package main

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"slices"
	"strings"
	"time"
)

// A service is where jobs come from. GitHub is built in, and a script can
// stand in for any other.
type service interface {
	// Start registers a runner that is good for one job.
	Start(ctx context.Context, name string, labels []string) (runner, error)
	// Stop removes a runner, and must fail if it is running a job. A runner
	// that is already gone is not an error.
	Stop(ctx context.Context, r runner) error
	// Check proves the service can be reached, and says what it found.
	Check(ctx context.Context) (string, error)
}

// A runner is one registration. Its key is whatever the machine needs to
// collect its job, and only the machine has to understand it.
type runner struct {
	name string
	id   int64 // GitHub's ID for it
	key  string
	gone bool // its machine no longer runs, so it has no job
}

// A script is a service reached by running a program with start, stop,
// check or setup. See testpilot help services.
type script struct {
	path string
	env  []string
}

func (s script) Start(ctx context.Context, name string, labels []string) (runner, error) {
	key, err := s.run(ctx, "start", "TESTPILOT_NAME="+name, "TESTPILOT_LABELS="+strings.Join(labels, ","))
	if err == nil && key == "" {
		err = fmt.Errorf("%s start printed nothing", s.path)
	}
	if err == nil && strings.ContainsAny(key, "\r\n") {
		err = fmt.Errorf("%s start printed more than one line", s.path)
	}
	return runner{name: name, key: key}, err
}

func (s script) Stop(ctx context.Context, r runner) error {
	vars := []string{"TESTPILOT_NAME=" + r.name, "TESTPILOT_KEY=" + r.key}
	if r.gone {
		vars = append(vars, "TESTPILOT_GONE=yes")
	}
	_, err := s.run(ctx, "stop", vars...)
	return err
}

func (s script) Check(ctx context.Context) (string, error) {
	return s.run(ctx, "check")
}

func (s script) run(ctx context.Context, verb string, vars ...string) (string, error) {
	ctx, cancel := context.WithTimeout(ctx, time.Minute)
	defer cancel()
	cmd := command(ctx, s.path, verb)
	cmd.Env = slices.Concat(os.Environ(), s.env, vars)
	ownGroup(cmd)
	cmd.WaitDelay = 5 * time.Second
	out, err := cmd.Output()
	if exit, ok := errors.AsType[*exec.ExitError](err); ok {
		err = fmt.Errorf("%w\n%s", err, bytes.TrimSpace(exit.Stderr))
	}
	if err != nil {
		err = fmt.Errorf("%s %s failed, %w", s.path, verb, err)
	}
	return strings.TrimSpace(string(out)), err
}
