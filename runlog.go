package main

import (
	"bytes"
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"log/slog"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"
)

const stamp = "2006-01-02T15:04:05.000Z07:00"

// A run is one runner's life, from the moment its machine starts to boot to
// the moment it is gone. Testpilot learns what happened by reading the
// backend's output. The GitHub runner says when it is ready and when a job
// starts and ends, and the hook in the runner image prints lines such as
//
//	::testpilot:: REPOSITORY=acme/api
//
// to name the job it picked up.
type run struct {
	record
	start, ready, job, jobEnd time.Time
	serverURL                 string
}

// A record is one line of runs.jsonl.
type record struct {
	Time       string   `json:"time"`
	Host       string   `json:"host"`
	Pool       string   `json:"pool"`
	Slot       int      `json:"slot"`
	Runner     string   `json:"runner"`
	Labels     []string `json:"labels"`
	Backend    string   `json:"backend"`
	Image      string   `json:"image,omitempty"`
	ImageID    string   `json:"image_id,omitempty"`
	Repository string   `json:"repository,omitempty"`
	Workflow   string   `json:"workflow,omitempty"`
	Job        string   `json:"job,omitempty"`
	RunID      string   `json:"run_id,omitempty"`
	RunAttempt string   `json:"run_attempt,omitempty"`
	RunURL     string   `json:"run_url,omitempty"`
	SHA        string   `json:"sha,omitempty"`
	Ref        string   `json:"ref,omitempty"`
	Actor      string   `json:"actor,omitempty"`
	Event      string   `json:"event,omitempty"`
	Result     string   `json:"result,omitempty"`
	QueueMS    *int64   `json:"queue_ms,omitempty"`
	BootMS     int64    `json:"boot_ms,omitempty"`
	IdleMS     int64    `json:"idle_ms,omitempty"`
	JobMS      int64    `json:"job_ms,omitempty"`
	TotalMS    int64    `json:"total_ms"`
	Expired    bool     `json:"expired"`
	Kept       string   `json:"kept,omitempty"` // set if the machine was kept
	Version    string   `json:"runner_version,omitempty"`
	Error      string   `json:"error,omitempty"`
	Log        string   `json:"log,omitempty"`
}

func newRun(cfg config, name string, slot int) *run {
	now := time.Now()
	r := &run{start: now, record: record{
		Time: now.UTC().Format(stamp), Host: cfg.Host, Pool: cfg.Pool, Slot: slot, Runner: name,
		Labels: cfg.Labels, Backend: cfg.Backend, Image: cfg.Image,
	}}
	// A disk image is known by when it was last written. Backends that use
	// other images can name the build with an IMAGE_ID line.
	if fi, err := os.Stat(cfg.Image); err == nil && fi.Mode().IsRegular() {
		r.ImageID = fi.ModTime().UTC().Format(stamp)
	}
	return r
}

func (r *run) line(s string) {
	now := time.Now()
	if _, kv, ok := strings.Cut(s, "::testpilot:: "); ok {
		key, val, _ := strings.Cut(kv, "=")
		val = short(val)
		// The hook runs before the job's first step, so the first value is
		// the one to trust.
		if f := r.jobField(strings.TrimSpace(key)); f != nil && *f == "" {
			*f = val
		}
		return
	}
	switch {
	case r.Version == "" && strings.HasPrefix(s, "Current runner version: '"):
		r.Version = short(strings.Trim(s[len("Current runner version:"):], " '"))
	case r.ready.IsZero() && strings.Contains(s, "Listening for Jobs"):
		r.ready = now
	case r.job.IsZero() && strings.Contains(s, "Running job:"):
		r.job = now
	case r.jobEnd.IsZero() && strings.Contains(s, "completed with result:"):
		r.jobEnd = now
		_, result, _ := strings.Cut(s, "completed with result:")
		r.Result = short(result)
	}
}

// short keeps a value from the job from getting out of hand.
func short(s string) string {
	s = strings.TrimSpace(s)
	return s[:min(len(s), 256)]
}

// slot is what the runner is doing now.
func (r *run) slot() slot {
	s := slot{Runner: r.Runner, State: "starting", Since: r.start}
	if !r.ready.IsZero() {
		s.State, s.Since = "idle", r.ready
	}
	if !r.job.IsZero() {
		s.State, s.Since = "busy", r.job
		s.Repository, s.Job = r.Repository, r.record.Job
	}
	return s
}

func (r *run) jobField(key string) *string {
	switch key {
	case "REPOSITORY":
		return &r.Repository
	case "WORKFLOW":
		return &r.Workflow
	case "JOB":
		return &r.Job
	case "RUN_ID":
		return &r.RunID
	case "RUN_ATTEMPT":
		return &r.RunAttempt
	case "SHA":
		return &r.SHA
	case "REF":
		return &r.Ref
	case "ACTOR":
		return &r.Actor
	case "EVENT_NAME":
		return &r.Event
	case "SERVER_URL":
		return &r.serverURL
	case "KEPT":
		return &r.Kept
	case "IMAGE_ID":
		return &r.ImageID
	}
	return nil
}

// finish completes the record once the runner is gone.
func (r *run) finish(err error, expired bool) record {
	end := time.Now()
	ms := func(from, to time.Time) int64 { return to.Sub(from).Milliseconds() }

	rec := r.record
	rec.TotalMS, rec.Expired = ms(r.start, end), expired
	if err != nil {
		rec.Error = err.Error()
	}
	if !r.ready.IsZero() {
		rec.BootMS = ms(r.start, r.ready)
	}
	if !r.job.IsZero() {
		rec.IdleMS = ms(cmp.Or(r.ready, r.start), r.job)
		rec.JobMS = ms(r.job, cmp.Or(r.jobEnd, end))
	}
	if r.serverURL != "" && rec.Repository != "" && rec.RunID != "" {
		rec.RunURL = r.serverURL + "/" + rec.Repository + "/actions/runs/" + rec.RunID
	}
	return rec
}

func (r record) failed() bool { return r.Error != "" || r.Result == "Failed" }

// A runLog keeps one runner's output in LOG_DIR/<day>/<runner>.log and adds
// its record to runs.jsonl in the same folder. A nil runLog does nothing,
// which is how logging is turned off. The file never passes most bytes,
// unless most is 0.
type runLog struct {
	dir, day, name string
	f              *os.File
	most, size     int64
	cut            bool // it has said that it takes no more
}

// logTail is the room a log keeps for its last two lines, the one that says
// it was cut and the one that says how the runner finished.
const logTail = 1 << 10

func openRunLog(dir string, most int64, r *run) *runLog {
	if dir == "" {
		return nil
	}
	day := r.start.Format(time.DateOnly)
	name := filepath.Join(day, r.Runner+".log")
	if err := os.MkdirAll(filepath.Join(dir, day), 0o700); err != nil {
		slog.Warn("no run log for this runner", "err", err)
		return nil
	}
	f, err := os.OpenFile(filepath.Join(dir, name), os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o600)
	if err != nil {
		slog.Warn("no run log for this runner", "err", err)
		return nil
	}
	size, _ := fmt.Fprintf(f, "# testpilot runner=%s host=%s pool=%s slot=%d backend=%s image=%s\n",
		r.Runner, r.Host, r.Pool, r.Slot, r.Backend, r.Image)
	return &runLog{dir: dir, day: day, name: name, f: f, most: most, size: int64(size)}
}

// line adds a line of the runner's output, with its time. A line counts for
// all that is written of it. The first one that no longer fits is left out
// and said to be, and so is every line after it.
func (l *runLog) line(s string) {
	if l == nil || l.cut {
		return
	}
	line := time.Now().UTC().Format(stamp) + " " + s + "\n"
	if l.size += int64(len(line)); l.most > 0 && l.size > l.most-logTail {
		l.cut, line = true, "# the runner printed more, which is left out as the log reached LOG_SIZE\n"
	}
	io.WriteString(l.f, line)
}

// jsonl keeps the slots of one process from writing to runs.jsonl at the same
// time. Each record goes out in a single write, so pools that share a folder
// do not interleave either.
var jsonl sync.Mutex

func (l *runLog) close(rec *record) {
	if l == nil {
		return
	}
	rec.Log = l.name
	fmt.Fprintf(l.f, "# finished result=%s total_ms=%d expired=%t error=%s\n", rec.Result, rec.TotalMS, rec.Expired, short(rec.Error))
	l.f.Close()

	b, err := json.Marshal(rec)
	if err == nil {
		jsonl.Lock()
		err = appendFile(filepath.Join(l.dir, l.day, "runs.jsonl"), append(b, '\n'))
		jsonl.Unlock()
	}
	if err != nil {
		slog.Warn("could not record the run", "err", err)
	}
}

func appendFile(path string, b []byte) error {
	f, err := os.OpenFile(path, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o600)
	if err != nil {
		return err
	}
	_, err = f.Write(b)
	return errors.Join(err, f.Close())
}

// recentRuns returns up to n of the newest records in dir, oldest first.
func recentRuns(dir string, n int) ([]record, error) {
	days, err := os.ReadDir(dir)
	if err != nil {
		return nil, err
	}
	var recs []record
	for i := len(days) - 1; i >= 0 && len(recs) < n; i-- {
		recs = append(dayRuns(dir, days[i].Name()), recs...)
	}
	return recs[max(0, len(recs)-n):], nil
}

// dayRuns returns the records of one day in dir, oldest first.
func dayRuns(dir, day string) []record {
	b, _ := os.ReadFile(filepath.Join(dir, day, "runs.jsonl"))
	var recs []record
	for line := range bytes.Lines(b) {
		var rec record
		if json.Unmarshal(line, &rec) == nil {
			recs = append(recs, rec)
		}
	}
	return recs
}

// pruneLoop deletes old run logs, now and every ten minutes.
func pruneLoop(ctx context.Context, cfg config) {
	if cfg.LogDir == "" {
		return
	}
	for {
		if cfg.Retention > 0 {
			prune(cfg.LogDir, time.Now().Add(-cfg.Retention))
		}
		if cfg.LogTotal > 0 {
			trim(cfg.LogDir, cfg.LogTotal)
		}
		select {
		case <-ctx.Done():
			return
		case <-time.After(10 * time.Minute):
		}
	}
}

// trim deletes the oldest runner logs until the rest fit in total bytes. The
// records in runs.jsonl stay, as they are small.
func trim(dir string, total int64) {
	paths, _ := filepath.Glob(filepath.Join(dir, "????-??-??", "*.log"))
	var logs []fs.FileInfo
	path := map[fs.FileInfo]string{}
	for _, p := range paths {
		if fi, err := os.Stat(p); err == nil {
			logs, path[fi] = append(logs, fi), p
			total -= fi.Size()
		}
	}
	slices.SortFunc(logs, func(a, b fs.FileInfo) int { return a.ModTime().Compare(b.ModTime()) })
	for _, fi := range logs {
		if total >= 0 {
			return
		}
		if os.Remove(path[fi]) == nil {
			slog.Info("deleted an old run log to save space", "log", path[fi])
			total += fi.Size()
		}
	}
}

// prune deletes the folders of days before a time.
func prune(dir string, before time.Time) {
	cutoff := before.Format(time.DateOnly)
	days, _ := os.ReadDir(dir)
	for _, d := range days {
		if _, err := time.Parse(time.DateOnly, d.Name()); err != nil || !d.IsDir() || d.Name() >= cutoff {
			continue
		}
		if os.RemoveAll(filepath.Join(dir, d.Name())) == nil {
			slog.Info("deleted old run logs", "day", d.Name())
		}
	}
}
