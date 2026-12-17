package main

import (
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"testing"
	"time"
)

// This test program plays another, such as a runner, when it is started with
// TESTPILOT_PRETEND, as a PowerShell script cannot start a shell script.
func init() {
	if play, ok := os.LookupEnv("TESTPILOT_PRETEND"); ok {
		os.Exit(pretend(play))
	}
}

// pretend notes its words in NOTES/started, and what a file of options it is
// given holds in NOTES/options, and then prints each line of play. A line
// that starts with + does something instead. +clone makes the clone that
// Bitbucket's runner makes, +config keeps the config.toml beside it, +sleep
// waits that many milliseconds, and +exit ends with that status.
func pretend(play string) int {
	notes, work := os.Getenv("NOTES"), ""
	var args strings.Builder
	for _, a := range os.Args[1:] {
		args.WriteString(a + "\n")
		if file, ok := strings.CutPrefix(a, "@"); ok {
			b, _ := os.ReadFile(file)
			os.WriteFile(filepath.Join(notes, "options"), b, 0o600)
		}
		if _, w, ok := strings.Cut(a, "directory.working="); ok {
			work = w
		}
	}
	os.WriteFile(filepath.Join(notes, "started"), []byte(args.String()), 0o600)
	for line := range strings.Lines(play) {
		line = strings.TrimRight(line, "\r\n")
		word, rest, _ := strings.Cut(line, " ")
		n, _ := strconv.Atoi(rest)
		switch word {
		case "+clone":
			clone := filepath.Join(work, "u-1", "build", ".git")
			os.MkdirAll(clone, 0o700)
			os.WriteFile(filepath.Join(clone, "config"), []byte("[remote \"origin\"]\n\turl = https://bitbucket.org/acme/api.git\n"), 0o600)
		case "+config":
			b, _ := os.ReadFile("config.toml")
			os.WriteFile(filepath.Join(notes, "config.toml"), b, 0o600)
		case "+sleep":
			time.Sleep(time.Duration(n) * time.Millisecond)
		case "+exit":
			return n
		default:
			fmt.Println(line)
			time.Sleep(20 * time.Millisecond)
		}
	}
	return 0
}

// windowsGuest makes a folder with this test program as the runner named
// program, and a command that runs script from images/guest in Windows
// PowerShell there, as a pool's GUEST_CMD does.
func windowsGuest(t *testing.T, script, program, play string) (*exec.Cmd, func(string) string) {
	if runtime.GOOS != "windows" {
		t.Skip("the Windows guest's scripts need Windows")
	}
	bin := t.TempDir()
	self, _ := os.Executable()
	b, err := os.ReadFile(self)
	if err != nil {
		t.Fatal(err)
	}
	os.WriteFile(filepath.Join(bin, program+".exe"), b, 0o755)
	here, _ := filepath.Abs(filepath.Join("images", "guest", script))
	cmd := exec.CommandContext(t.Context(), "powershell.exe", "-NoProfile", "-NonInteractive", "-ExecutionPolicy", "Bypass", "-File", here)
	cmd.Env = append(os.Environ(), "PATH="+bin+string(os.PathListSeparator)+os.Getenv("PATH"), "RUNNER_DIR="+bin, "NOTES="+bin, "TESTPILOT_PRETEND="+play)
	return cmd, func(name string) string {
		b, err := os.ReadFile(filepath.Join(bin, name))
		if err != nil {
			return "missing"
		}
		return strings.TrimSpace(strings.ReplaceAll(string(b), "\r", ""))
	}
}

// inOrder reports the first of want that is not in out after the one before.
func inOrder(out string, want ...string) string {
	for _, w := range want {
		i := strings.Index(out, w)
		if i < 0 {
			return w
		}
		out = out[i+len(w):]
	}
	return ""
}

// slotOf reads what a machine printed as testpilot status does.
func slotOf(out string) (r *run, rec record) {
	r = newRun(testConfig(""), "x", 0)
	for line := range strings.Lines(out) {
		r.line(strings.TrimSpace(line))
	}
	b, _ := json.Marshal(r.slot())
	json.Unmarshal(b, &rec)
	return r, rec
}

// A GitLab job on Windows runs in pwsh by GitLab's shell executor, and the
// machine says what start-gitlab says on Linux, so that status and the logs
// name it.
func TestStartGitLabOnWindows(t *testing.T) {
	cmd, noted := windowsGuest(t, "start-gitlab.ps1", "gitlab-runner", `+config
time="2026-12-17T10:00:00Z" level=info msg="Starting runner for https://gitlab.example.com with token tok ..." builds=0 max_builds=1
time="2026-12-17T10:00:02Z" level=info msg="Checking for jobs... received" job=7 repo_url="https://gitlab.example.com/acme/team/api.git" job_name="build all" runner=tok
time="2026-12-17T10:00:09Z" level=info msg="Job succeeded" duration_s=7 job=7 project=1 runner=tok
+exit 3
`)
	cmd.Stdin = strings.NewReader("7 tok https://gitlab.example.com later=x\n")
	b, err := cmd.CombinedOutput()
	out := strings.ReplaceAll(string(b), "\r", "")
	if exit, ok := err.(*exec.ExitError); !ok || exit.ExitCode() != 3 {
		t.Errorf("it ended with %v, and the runner with 3", err)
	}
	if missing := inOrder(out, "Starting runner for", "\nListening for Jobs\n", "::testpilot:: REPOSITORY=acme/team/api\n::testpilot:: JOB=build all\nRunning job: build all\n",
		`msg="Job succeeded"`, "\nJob completed with result: Succeeded\n"); missing != "" {
		t.Errorf("it did not say %q\n%s", missing, out)
	}
	if r, rec := slotOf(out); r.job.IsZero() || rec.Repository != "acme/team/api" || rec.Job != "build all" {
		t.Errorf("status has %+v\n%s", rec, out)
	}
	config := noted("config.toml")
	for _, want := range []string{`url = "https://gitlab.example.com"`, `token = "tok"`, `executor = "shell"`, `shell = "pwsh"`} {
		if !strings.Contains(config, want) {
			t.Errorf("the runner's config.toml has no %s\n%s", want, config)
		}
	}
	if got := noted("started"); got != "--log-format\ntext\nrun-single\n--config\nconfig.toml\n--runner\ntestpilot\n--max-builds\n1" {
		t.Errorf("the runner was started with\n%s", got)
	}
}
