package main

import (
	"context"
	"crypto/rand"
	"crypto/rsa"
	"crypto/x509"
	"encoding/json"
	"encoding/pem"
	"io"
	"maps"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"
)

// fakeGitHub answers the few API calls Testpilot makes.
type fakeGitHub struct {
	mu      sync.Mutex
	tokens  int
	created int
	deleted []string
	busy    bool
}

func (f *fakeGitHub) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	f.mu.Lock()
	defer f.mu.Unlock()
	runners := "/orgs/acme/actions/runners"
	switch {
	case r.URL.Path == "/app/installations/42/access_tokens":
		f.tokens++
		w.WriteHeader(http.StatusCreated)
		json.NewEncoder(w).Encode(map[string]any{"token": "ghs_test", "expires_at": time.Now().Add(time.Hour)})
	case r.Header.Get("Authorization") != "token ghs_test":
		http.Error(w, "bad token", http.StatusUnauthorized)
	case r.Method == "POST" && r.URL.Path == runners+"/generate-jitconfig":
		var body struct{ Name string }
		json.NewDecoder(r.Body).Decode(&body)
		f.created++
		w.WriteHeader(http.StatusCreated)
		json.NewEncoder(w).Encode(map[string]any{"runner": map[string]any{"id": f.created}, "encoded_jit_config": "JIT-" + body.Name})
	case r.Method == "GET" && r.URL.Path == "/repos/acme/api/actions/runs/42/attempts/1/jobs":
		io.WriteString(w, `{"jobs": [
			{"runner_name": null, "created_at": "2026-12-09T23:10:00Z", "started_at": "2026-12-09T23:10:01Z"},
			{"runner_name": "srv-a-linux-0-abc", "created_at": "2026-12-09T23:10:32Z", "started_at": "2026-12-09T23:15:36Z"}]}`)
	case r.Method == "GET" && r.URL.Path == runners:
		json.NewEncoder(w).Encode(map[string]any{"total_count": 7})
	case r.Method == "DELETE" && strings.HasPrefix(r.URL.Path, runners+"/"):
		f.deleted = append(f.deleted, r.URL.Path)
		if f.busy {
			http.Error(w, "Runner is currently running a job", http.StatusUnprocessableEntity)
			return
		}
		w.WriteHeader(http.StatusNoContent)
	default:
		http.Error(w, "unexpected "+r.Method+" "+r.URL.Path, http.StatusNotFound)
	}
}

func newGitHub(t *testing.T, fake *fakeGitHub) *GitHub {
	srv := httptest.NewServer(fake)
	t.Cleanup(srv.Close)
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	return &GitHub{API: srv.URL, Target: "acme", AppID: "1", InstallID: "42", GroupID: 1, Key: key, HTTP: srv.Client()}
}

// script writes a backend, in shell or, on Windows, in PowerShell.
func script(t *testing.T, sh, ps1 string) string {
	name, body := "backend.sh", "#!/bin/sh\n"+sh+"\n"
	if runtime.GOOS == "windows" {
		name, body = "backend.ps1", ps1+"\n"
	}
	path := filepath.Join(t.TempDir(), name)
	if err := os.WriteFile(path, []byte(body), 0o755); err != nil {
		t.Fatal(err)
	}
	return path
}

func testConfig(run string) config {
	return config{Pool: "linux", Host: "srv-a", Labels: []string{"linux"}, Run: run, Backend: "backend.sh", Timeout: time.Minute}
}

func TestOnce(t *testing.T) {
	fake := &fakeGitHub{}
	gh := newGitHub(t, fake)
	out := filepath.Join(t.TempDir(), "out")
	t.Setenv("GITHUB_APP_KEY", "/secret.pem")
	t.Setenv("GITHUB_TOKEN", "kept")
	cfg := testConfig(script(t,
		`echo "$TESTPILOT_NAME $TESTPILOT_SLOT $TESTPILOT_JIT ${GITHUB_APP_KEY:-hidden} $GITHUB_TOKEN $IMAGE" > `+out,
		`$k = if ($env:GITHUB_APP_KEY) { $env:GITHUB_APP_KEY } else { 'hidden' }; "$env:TESTPILOT_NAME $env:TESTPILOT_SLOT $env:TESTPILOT_JIT $k $env:GITHUB_TOKEN $env:IMAGE" | Set-Content -Encoding ascii '`+out+`'`))
	cfg.Env = []string{"IMAGE=runner-linux"}

	if err := once(t.Context(), cfg, gh, "srv-a-linux-3-abc", 3); err != nil {
		t.Fatal(err)
	}
	got, _ := os.ReadFile(out)
	if want := "srv-a-linux-3-abc 3 JIT-srv-a-linux-3-abc hidden kept runner-linux"; strings.TrimSpace(string(got)) != want {
		t.Errorf("backend saw %q, want %q", got, want)
	}
	if len(fake.deleted) != 1 {
		t.Errorf("deleted %v, want the one runner", fake.deleted)
	}

	once(t.Context(), cfg, gh, "srv-a-linux-3-def", 3)
	if fake.tokens != 1 {
		t.Errorf("fetched %d installation tokens, want 1", fake.tokens)
	}
}

func TestTimeoutStopsBackend(t *testing.T) {
	cfg := testConfig(script(t, "sleep 60", "Start-Sleep 60"))
	cfg.Timeout = 200 * time.Millisecond
	start := time.Now()
	if err := backend(t.Context(), cfg, "x", "jit", 0, func(string) {}); err == nil {
		t.Error("a killed backend should report an error")
	}
	if d := time.Since(start); d > 10*time.Second {
		t.Errorf("backend took %v to stop", d)
	}
}

func TestIdleRunnerExpires(t *testing.T) {
	gh := newGitHub(t, &fakeGitHub{})
	cfg := testConfig(script(t, "sleep 60", "Start-Sleep 60"))
	cfg.TTL = 300 * time.Millisecond
	start := time.Now()
	if err := once(t.Context(), cfg, gh, "idle", 0); err != nil {
		t.Errorf("an expired runner is not a failure, got %v", err)
	}
	if d := time.Since(start); d < cfg.TTL || d > 10*time.Second {
		t.Errorf("idle runner lived %v, want about %v", d, cfg.TTL)
	}
}

func TestBusyRunnerIsNotExpired(t *testing.T) {
	gh := newGitHub(t, &fakeGitHub{busy: true})
	cfg := testConfig(script(t, "sleep 1", "Start-Sleep 1"))
	cfg.TTL = 100 * time.Millisecond
	start := time.Now()
	once(t.Context(), cfg, gh, "busy", 0)
	if d := time.Since(start); d < time.Second {
		t.Errorf("busy runner was cut short after %v", d)
	}
}

func TestRunRecord(t *testing.T) {
	r := newRun(testConfig(""), "x", 0)
	r.start = time.Now().Add(-time.Second)
	for _, s := range []string{
		"Listening for Jobs",
		"::testpilot:: REPOSITORY=acme/api",
		"::testpilot:: RUN_ID=42",
		"::testpilot:: SERVER_URL=https://github.com",
		"::testpilot:: WORKFLOW=CI build",
		"::testpilot:: SECRET=ignored",
		"Running job: test",
		"::testpilot:: REPOSITORY=evil/spoof",
		"Job test completed with result: Failed",
	} {
		r.line(s)
	}
	rec := r.finish(nil, false)

	if rec.Repository != "acme/api" || rec.Workflow != "CI build" || rec.Result != "Failed" {
		t.Errorf("got %+v", rec)
	}
	if rec.RunURL != "https://github.com/acme/api/actions/runs/42" {
		t.Errorf("run_url %q", rec.RunURL)
	}
	if rec.BootMS < 900 || rec.TotalMS < rec.BootMS {
		t.Errorf("boot_ms %d, total_ms %d", rec.BootMS, rec.TotalMS)
	}
}

func TestRunLog(t *testing.T) {
	gh := newGitHub(t, &fakeGitHub{})
	cfg := testConfig(script(t,
		`echo "Listening for Jobs"; echo "::testpilot:: REPOSITORY=acme/api"; echo "::testpilot:: RUN_ID=42"; echo "::testpilot:: RUN_ATTEMPT=1"; echo "boot noise" >&2; echo "Job test completed with result: Succeeded"`,
		`"Listening for Jobs"; "::testpilot:: REPOSITORY=acme/api"; "::testpilot:: RUN_ID=42"; "::testpilot:: RUN_ATTEMPT=1"; [Console]::Error.WriteLine("boot noise"); "Job test completed with result: Succeeded"`))
	cfg.LogDir = t.TempDir()

	if err := once(t.Context(), cfg, gh, "srv-a-linux-0-abc", 0); err != nil {
		t.Fatal(err)
	}
	runs, err := recentRuns(cfg.LogDir, 10)
	if err != nil || len(runs) != 1 {
		t.Fatalf("recentRuns gave %v, %v", runs, err)
	}
	rec := runs[0]
	if rec.Runner != "srv-a-linux-0-abc" || rec.Result != "Succeeded" {
		t.Errorf("record %+v", rec)
	}
	if rec.QueueMS == nil || *rec.QueueMS != 304000 {
		t.Errorf("queue_ms %v, want 304000", rec.QueueMS)
	}

	path := filepath.Join(cfg.LogDir, rec.Log)
	text, _ := os.ReadFile(path)
	for _, want := range []string{"# testpilot runner=srv-a-linux-0-abc", "boot noise", "# finished"} {
		if !strings.Contains(string(text), want) {
			t.Errorf("run log lacks %q\n%s", want, text)
		}
	}
	if strings.Contains(string(text), "JIT-") {
		t.Error("the runner configuration leaked into the run log")
	}
	if fi, _ := os.Stat(path); runtime.GOOS != "windows" && fi.Mode().Perm() != 0o600 {
		t.Errorf("run log mode %v, want 0600", fi.Mode().Perm())
	}
}

func TestPrune(t *testing.T) {
	dir := t.TempDir()
	for _, d := range []string{"2026-10-01", "2026-11-09", "2026-12-09", "notes"} {
		os.Mkdir(filepath.Join(dir, d), 0o700)
	}
	prune(dir, time.Date(2026, 11, 9, 12, 0, 0, 0, time.Local))
	var left []string
	days, _ := os.ReadDir(dir)
	for _, d := range days {
		left = append(left, d.Name())
	}
	if got := strings.Join(left, " "); got != "2026-11-09 2026-12-09 notes" {
		t.Errorf("left %q", got)
	}
}

func TestParseDuration(t *testing.T) {
	for in, want := range map[string]time.Duration{
		"1500": 1500 * time.Millisecond, "250ms": 250 * time.Millisecond,
		"6h": 6 * time.Hour, "30d": 720 * time.Hour, "0": 0,
	} {
		if got, err := parseDuration(in); err != nil || got != want {
			t.Errorf("parseDuration(%q) = %v, %v, want %v", in, got, err, want)
		}
	}
	if _, err := parseDuration("-5s"); err == nil {
		t.Error("a negative duration was accepted")
	}
}

func TestLoadReportsEveryProblem(t *testing.T) {
	_, _, err := load(map[string]string{"SIZE": "0", "LOG_DIR": "off"})
	for _, want := range []string{"POOL is not set", "RUN is not set", "GITHUB_APP_KEY is not set", "SIZE must be at least 1"} {
		if err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("error %v lacks %q", err, want)
		}
	}
}

func TestCountRunners(t *testing.T) {
	n, err := newGitHub(t, &fakeGitHub{}).CountRunners(context.Background())
	if err != nil || n != 7 {
		t.Errorf("CountRunners = %d, %v", n, err)
	}
}

func TestQueueTime(t *testing.T) {
	gh := newGitHub(t, &fakeGitHub{})
	wait, err := gh.QueueTime(t.Context(), "acme/api", "42", "1", "srv-a-linux-0-abc")
	if err != nil || wait != 304*time.Second {
		t.Errorf("QueueTime = %v, %v, want 5m4s", wait, err)
	}
	for _, c := range [][3]string{{"acme/api", "42", "other"}, {"evil/api", "42", "srv-a-linux-0-abc"}, {"acme/api", "../1", "srv-a-linux-0-abc"}} {
		if _, err := gh.QueueTime(t.Context(), c[0], c[1], "1", c[2]); err == nil {
			t.Errorf("QueueTime accepted %v", c)
		}
	}
}

func TestHelpTopics(t *testing.T) {
	for _, topic := range []string{"testpilot", "setup", "backends", "images", "labels", "logs", "security"} {
		if _, err := helpFiles.ReadFile("help/" + topic + ".txt"); err != nil {
			t.Errorf("help %s: %v", topic, err)
		}
	}
}

func TestLabelsIncludeSelfHosted(t *testing.T) {
	key := filepath.Join(t.TempDir(), "app.pem")
	k, _ := rsa.GenerateKey(rand.Reader, 2048)
	os.WriteFile(key, pem.EncodeToMemory(&pem.Block{Type: "RSA PRIVATE KEY", Bytes: x509.MarshalPKCS1PrivateKey(k)}), 0o600)
	vars := map[string]string{
		"GITHUB_TARGET": "acme", "GITHUB_APP_ID": "1", "GITHUB_INSTALLATION_ID": "2", "GITHUB_APP_KEY": key,
		"POOL": "linux", "RUN": script(t, "true", "exit 0"), "LOG_DIR": "off", "IMAGE": "runner-linux",
	}
	for in, want := range map[string]string{
		"linux,x64":             "self-hosted linux x64",
		"self-hosted,linux,x64": "self-hosted linux x64",
		"linux self-hosted":     "linux self-hosted",
		"Self-Hosted,linux":     "Self-Hosted linux",
	} {
		vars["LABELS"] = in
		cfg, _, err := load(vars)
		if err != nil {
			t.Fatal(err)
		}
		if slices.ContainsFunc(cfg.Env, func(kv string) bool { return strings.HasPrefix(kv, "GITHUB_APP_KEY=") }) {
			t.Error("the App's key would reach the backend")
		}
		if !slices.Contains(cfg.Env, "IMAGE=runner-linux") {
			t.Errorf("backend environment %v lacks IMAGE", cfg.Env)
		}
		if got := strings.Join(cfg.Labels, " "); got != want+" "+cfg.Host {
			t.Errorf("LABELS=%q gave %q, want %q and the host", in, got, want)
		}
	}
}

func TestReadFiles(t *testing.T) {
	dir := t.TempDir()
	host, pool := filepath.Join(dir, "github.env"), filepath.Join(dir, "linux.env")
	os.WriteFile(host, []byte("# host\nGITHUB_TARGET=acme\nSIZE=1\n"), 0o600)
	os.WriteFile(pool, []byte("export SIZE=3\n\nLABELS=\"linux, x64\"\nIMAGE='a b'\n"), 0o600)
	vars, err := readFiles([]string{host, pool})
	if err != nil {
		t.Fatal(err)
	}
	want := map[string]string{"GITHUB_TARGET": "acme", "SIZE": "3", "LABELS": "linux, x64", "IMAGE": "a b"}
	if !maps.Equal(vars, want) {
		t.Errorf("read %v, want %v", vars, want)
	}
	os.WriteFile(pool, []byte("SIZE 3\n"), 0o600)
	if _, err := readFiles([]string{pool}); err == nil || !strings.Contains(err.Error(), "linux.env:1") {
		t.Errorf("a bad line gave %v", err)
	}
}
