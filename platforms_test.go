package main

import (
	"encoding/json"
	"fmt"
	"io"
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

// bitbucketPlay is what Bitbucket's runner 8.0.0 prints for one step that
// passes, and the second it would take if it were let.
const bitbucketPlay = `[2026-12-11 12:23:00,117] Runner version: VERSION
[2026-12-11 12:23:00,200] Updating runner state to "ONLINE".
[2026-12-11 12:23:30,200] Updating runner state to "ONLINE".
[2026-12-11 12:23:31,000] Executing step. StepId{accountUuid={w-w}, repositoryUuid={r-r}, pipelineUuid={p-p}, stepUuid={s-1}}
+clone
[2026-12-11 12:23:32,000] Updating step progress to BUILDING.
[2026-12-11 12:23:40,000] Updating step progress to PARSING_TEST_RESULTS.
+sleep 200
[2026-12-11 12:23:41,000] Completing step with result Result{status=PASSED, error=None}.
[2026-12-11 12:23:41,100] Setting runner state to not executing step.
+sleep 3000
[2026-12-11 12:23:44,000] Executing step. StepId{accountUuid={w-w}, repositoryUuid={r-r}, pipelineUuid={p-p}, stepUuid={s-2}}
`

// A Bitbucket step on Windows runs in Bitbucket's Windows runner, which is
// held where the step's own work is over until standard input ends, and is
// ended once the step is reported, before it takes another.
func TestStartBitbucketOnWindows(t *testing.T) {
	cmd, noted := windowsGuest(t, "start-bitbucket.ps1", "java", strings.Replace(bitbucketPlay, "VERSION", "8.0.0", 1))
	in, _ := cmd.StdinPipe()
	out, _ := os.CreateTemp(t.TempDir(), "out")
	defer out.Close()
	cmd.Stdout, cmd.Stderr = out, out
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	io.WriteString(in, "u-1 id-1 sec-1 w-w r-r later=x\n")
	said := func() string { b, _ := os.ReadFile(out.Name()); return strings.ReplaceAll(string(b), "\r", "") }
	for start := time.Now(); !strings.Contains(said(), "::testpilot:: LEAVING\n"); time.Sleep(50 * time.Millisecond) {
		if time.Since(start) > 30*time.Second {
			t.Fatalf("it never said that it is leaving\n%s", said())
		}
	}
	time.Sleep(time.Second)
	if got := said(); !strings.HasSuffix(got, "] Updating step progress to PARSING_TEST_RESULTS.\n::testpilot:: LEAVING\n") {
		t.Errorf("the runner went on while standard input was open\n%s", got)
	}
	in.Close()
	err := cmd.Wait()
	got := said()
	if missing := inOrder(got, "] Runner version: 8.0.0\nCurrent runner version: '8.0.0'\n", "ONLINE\".\nListening for Jobs\n", "stepUuid={s-1}}\n::testpilot:: RUN_ID=p-p\n::testpilot:: JOB=s-1\nRunning job: s-1\n",
		"] Updating step progress to BUILDING.\n::testpilot:: REPOSITORY=acme/api\n", "\nJob completed with result: Succeeded\n"); err != nil || missing != "" || strings.Contains(got, "s-2") {
		t.Errorf("it gave %v, and did not say %q, or took a second step\n%s", err, missing, got)
	}
	started := "\n" + noted("started") + "\n"
	for _, option := range []string{"account.uuid={w-w}", "repository.uuid={r-r}", "uuid={u-1}", "oauth.client.id=id-1", "runtime=windows-powershell", "shutdown.timeout.seconds=604800"} {
		if !strings.Contains(started, "\n-Dbitbucket.pipelines.runner."+option+"\n") {
			t.Errorf("java was started without %s\n%s", option, started)
		}
	}
	if !strings.Contains(started, "\n-XX:-UsePerfData\n-XX:+DisableAttachMechanism\n") || strings.Contains(started, "sec-1") {
		t.Errorf("java was started with\n%s", started)
	}
	if options := noted("options"); options != `"-Dbitbucket.pipelines.runner.oauth.client.secret=sec-1"` {
		t.Errorf("java's options were %q", options)
	}
	if r, rec := slotOf(got); r.job.IsZero() || rec.Repository != "acme/api" || rec.Job != "s-1" {
		t.Errorf("status has %+v", rec)
	}
}

// A runner of another version is ended before it takes a step, and a
// workspace's runner has no repository.
func TestStartBitbucketOnWindowsFailsClosed(t *testing.T) {
	cmd, _ := windowsGuest(t, "start-bitbucket.ps1", "java", strings.Replace(bitbucketPlay, "VERSION", "9.1.0", 1))
	cmd.Stdin = strings.NewReader("u-1 id-1 sec-1 w-w r-r\n")
	b, err := cmd.CombinedOutput()
	out := strings.ReplaceAll(string(b), "\r", "")
	if err == nil || !strings.HasSuffix(out, "start-bitbucket ended the runner. It is version 9.1.0, and only 8.0.0 is known to stop after one step.\n") || strings.Contains(out, "Executing step") {
		t.Errorf("a newer runner gave %v\n%s", err, out)
	}
	cmd, noted := windowsGuest(t, "start-bitbucket.ps1", "java", "+exit 0\n")
	cmd.Stdin = strings.NewReader("u-1 id-1 sec-1 w-w\n")
	if out, err := cmd.CombinedOutput(); err != nil || !strings.Contains(noted("started"), "\n-Dbitbucket.pipelines.runner.repository.uuid=\n") {
		t.Errorf("a workspace's runner gave %v\n%s\n%s", err, out, noted("started"))
	}
}

// On macOS, Bitbucket's runner is told it runs there, and the runners of
// GitLab and Bitbucket give a job's git no credential helper, as over ssh the
// keychain is shut. macOS's sed reads neither \n nor \t, so the step's IDs
// and its repository are found without them, which a sed that refuses them
// shows here.
func TestGuestOnAMac(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("the guest scripts need bash")
	}
	sed, err := exec.LookPath("sed")
	if err != nil {
		t.Skip("there is no sed")
	}
	here, _ := filepath.Abs("images/guest")
	for _, system := range []string{"Darwin", "Linux"} {
		bin := t.TempDir()
		for name, does := range map[string]string{
			"uname":         "echo " + system,
			"login":         `exec sh -c "$2"`,
			"sed":           `for a; do case $a in *'\n'*|*'\t'*) echo "sed: this sed reads no \\n or \\t" >&2; exit 1 ;; esac; done; exec ` + sed + ` "$@"`,
			"gitlab-runner": `echo "git=$GIT_CONFIG_COUNT,$GIT_CONFIG_KEY_0,$GIT_CONFIG_VALUE_0"`,
			"java": `for a; do case $a in *directory.working=*) clone=${a#*=}/u-1/build/.git ;; *runtime=*) echo "$a" ;; esac; done
				echo "git=$GIT_CONFIG_COUNT,$GIT_CONFIG_KEY_0,$GIT_CONFIG_VALUE_0"
				mkdir -p "$clone"; printf '[remote "origin"]\n\turl = https://bitbucket.org/acme/api.git\n' > "$clone/config"
				echo '[2026-12-11 12:23:00,117] Runner version: 8.0.0'
				echo '[2026-12-11 12:23:10,637] Executing step. StepId{accountUuid={w-w}, repositoryUuid={r-r}, pipelineUuid={p-p}, stepUuid={s-1}}'
				echo '[2026-12-11 12:23:12,347] Updating step progress to BUILDING.'`,
		} {
			os.WriteFile(filepath.Join(bin, name), []byte("#!/bin/sh\n"+does+"\n"), 0o755)
		}
		git := map[string]string{"Darwin": "git=1,credential.helper,", "Linux": "git=,,"}[system]
		for script, want := range map[string][]string{
			"start-gitlab": {git},
			"start-bitbucket": {map[string]string{"Darwin": "runtime=macos-bash", "Linux": "runtime=linux-shell"}[system], git,
				"::testpilot:: RUN_ID=p-p\n::testpilot:: JOB=s-1\nRunning job: s-1\n", "::testpilot:: REPOSITORY=acme/api\n"},
		} {
			cmd := exec.Command("bash", filepath.Join(here, script))
			cmd.Env = append(os.Environ(), "PATH="+bin+string(os.PathListSeparator)+os.Getenv("PATH"), "TMPDIR="+bin, "RUNNER_DIR="+bin,
				"SHELL="+filepath.Join(bin, "login"), "TESTPILOT_KEY=7 tok https://gitlab.example.com r-r")
			if script == "start-bitbucket" {
				cmd.Env = append(cmd.Env, "TESTPILOT_KEY=u-1 id-1 sec-1 w-w r-r")
			}
			b, _ := cmd.CombinedOutput()
			if missing := inOrder(string(b), want...); missing != "" || strings.Contains(string(b), "this sed") {
				t.Errorf("on %s %s did not say %q\n%s", system, script, missing, b)
			}
		}
	}
}

// serviceScript is the script of a service in services, as a pool runs it
// on this system, the one for Windows PowerShell on Windows and the one for
// bash elsewhere. Elsewhere, TESTPILOT_PWSH may name a PowerShell, and then
// the one for Windows is run in it, as on Windows.
func serviceScript(t *testing.T, name string) string {
	here, _ := filepath.Abs(filepath.Join("services", name))
	pwsh := os.Getenv("TESTPILOT_PWSH")
	switch {
	case runtime.GOOS == "windows":
		return here + ".ps1"
	case pwsh == "":
		return here + ".sh"
	}
	run := filepath.Join(t.TempDir(), name+".ps1")
	os.WriteFile(run, []byte("#!/bin/sh\nexec "+pwsh+" -NoProfile -NonInteractive -File "+here+".ps1 \"$@\"\n"), 0o755)
	return run
}
