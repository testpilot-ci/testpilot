package main

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"os/signal"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"time"
)

// showWhy explains the last run that failed, or the one by the named runner.
func showWhy(args []string) error {
	name, files := splitName(args)
	vars, err := readFiles(files)
	if err != nil {
		return err
	}
	rec, err := findRun(vars, name, record.failed)
	if err != nil {
		return err
	}

	start, _ := time.Parse(stamp, rec.Time)
	took := (time.Duration(rec.TotalMS) * time.Millisecond).Round(time.Second)
	for _, l := range [][2]string{
		{"Job", strings.TrimSpace(rec.Repository + " " + rec.Job)},
		{"Result", cmp.Or(rec.Error, rec.Result)},
		{"Runner", rec.Runner},
		{"Started", start.Local().Format("Jan _2 15:04") + ", and took " + took.String()},
		{"Commit", strings.TrimSpace(rec.SHA + " " + rec.Ref)},
		{"Run", rec.RunURL},
	} {
		if l[1] != "" {
			fmt.Printf("%-9s%s\n", l[0], l[1])
		}
	}

	fmt.Println()
	for _, l := range lastLines(jobLog(vars, rec), 30) {
		fmt.Println("  " + l)
	}
	if rec.Kept != "" {
		fmt.Printf("\nThe machine was kept. To look around in a copy of it, run\n  testpilot open %s %s\n", rec.Runner, cmp.Or(strings.Join(files, " "), "file..."))
	}
	return nil
}

// openKept starts a shell in a copy of the last machine that was kept, or of
// the named one.
func openKept(args []string) error {
	name, files := splitName(args)
	cfg, _, err := settingsFor("open", files)
	if err != nil {
		return err
	}
	rec, err := findRun(map[string]string{"LOG_DIR": cfg.LogDir, "POOL": cfg.Pool}, name, func(r record) bool { return r.Kept != "" })
	if err != nil {
		return err
	}
	// Ctrl-C is for whatever runs in the shell.
	signal.Notify(make(chan os.Signal, 1), os.Interrupt)
	cmd := command(context.Background(), cfg.Run, "open")
	// The slot after the pool's last is free to use while the pool runs.
	cmd.Env = backendEnv(cfg, rec.Runner, "", cfg.Size)
	cmd.Stdin, cmd.Stdout, cmd.Stderr = os.Stdin, os.Stdout, os.Stderr
	return cmd.Run()
}

// splitName takes a runner's name off the front of a list of files.
func splitName(args []string) (name string, files []string) {
	if len(args) > 0 {
		if _, err := os.Stat(args[0]); err != nil && !strings.ContainsAny(args[0], `./\`) {
			return args[0], args[1:]
		}
	}
	return "", args
}

// findRun returns the newest run that fits, out of those by the named runner
// if there is a name, and by the pool if the settings have one. It reads the
// days from the newest back, and none older than the one that has the run.
func findRun(vars map[string]string, name string, fits func(record) bool) (record, error) {
	dir := logDir(vars)
	days, err := os.ReadDir(dir)
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return record{}, err
	}
	for _, day := range slices.Backward(days) {
		for _, r := range slices.Backward(dayRuns(dir, day.Name())) {
			if fits(r) && (name == "" || r.Runner == name) && (vars["POOL"] == "" || r.Pool == vars["POOL"]) {
				return r, nil
			}
		}
	}
	return record{}, fmt.Errorf("no such run is recorded in %s", dir)
}

// jobLog returns what a job printed, up to its error. GitHub has that. The
// run log only has what the runner itself printed, which is the next best.
func jobLog(vars map[string]string, rec record) string {
	if rec.RunID != "" && cmp.Or(vars["SERVICE"], "github") == "github" {
		e := env{vars: vars}
		svc := e.service()
		err := errors.Join(e.errs...)
		if err == nil {
			ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
			defer cancel()
			var text string
			if text, err = svc.(*GitHub).JobLog(ctx, rec); err == nil {
				if i := strings.LastIndex(text, "##[error]"); i >= 0 {
					end := strings.IndexByte(text[i:]+"\n", '\n')
					text = text[:i+end]
				}
				return text
			}
		}
		slog.Warn("GitHub gave no log for this job, so this is the runner's own", "err", err)
	}
	b, err := os.ReadFile(filepath.Join(logDir(vars), rec.Log))
	if err != nil {
		slog.Warn("the run log cannot be read", "err", err)
	}
	return string(b)
}

// when matches the time at the start of a log's line.
var when = regexp.MustCompile(`^\x{feff}?\d{4}-\d\d-\d\dT\S+ `)

// lastLines returns the last n lines of a log, without their times.
func lastLines(text string, n int) []string {
	lines := strings.Split(strings.TrimRight(text, "\r\n"), "\n")
	lines = lines[max(0, len(lines)-n):]
	for i, l := range lines {
		lines[i] = printable(when.ReplaceAllString(l, ""))
	}
	return lines
}
