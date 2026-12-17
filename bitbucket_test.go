package main

import (
	"bufio"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"
)

// A bitbucket is a fake Bitbucket Cloud for one workspace or repository. It
// refuses what the real one was seen to refuse on 2026-12-11, in the same
// words, so that a script that sends the wrong thing fails here too.
type bitbucket struct {
	fakeService // what every fake service has, for the tests they share
	t           *testing.T
	scope       string

	mu      sync.Mutex
	runners []*bbRunner
	made    int
	calls   []string // each request, such as "GET /pipelines-config/runners"
	odd     bbAnswer // for requests that start with odd.call, if that is set
}

type bbAnswer struct {
	call   string
	status int
	body   string
}

type bbRunner struct {
	id, name string
	labels   []string
}

func newBitbucket(t *testing.T, scope string) *bitbucket {
	b := &bitbucket{t: t, scope: scope}
	srv := httptest.NewServer(b)
	t.Cleanup(srv.Close)
	b.url = srv.URL
	return b
}

// add puts runners there as an earlier pool would have left them.
func (b *bitbucket) add(names ...string) {
	b.mu.Lock()
	defer b.mu.Unlock()
	for _, name := range names {
		b.made++
		b.runners = append(b.runners, &bbRunner{id: fmt.Sprint("u-", b.made), name: name, labels: []string{"self.hosted", "linux.shell"}})
	}
}

func (b *bitbucket) names() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	var names []string
	for _, r := range b.runners {
		names = append(names, r.name)
	}
	return strings.Join(names, " ")
}

// labels returns the labels of the runner that was made first.
func (b *bitbucket) labels() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return strings.Join(b.runners[0].labels, " ")
}

// oddly makes requests that start with call get an answer out of the
// ordinary, until call is empty.
func (b *bitbucket) oddly(call string, status int, body string) {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.odd = bbAnswer{call, status, body}
}

// said returns the requests so far, and forgets them.
func (b *bitbucket) said() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	calls := strings.Join(b.calls, ", ")
	b.calls = nil
	return calls
}

var (
	bbLabel    = regexp.MustCompile(`^[a-z0-9]+(\.[a-z0-9]+)*$`)
	bbReserved = regexp.MustCompile(`^(linux|macos|windows|bitbucket|atlassian)`)
	bbRunnerID = regexp.MustCompile(`^/pipelines-config/runners/%7B([^/%]+)%7D$`)
	bbPlatform = []string{"linux", "linux.shell", "linux.arm64", "macos", "windows"}
)

// bbLabels returns the labels a runner gets for the ones it was sent, or why
// Bitbucket refuses them.
func bbLabels(sent []string) (labels []string, refusal string) {
	labels = []string{"self.hosted"}
	platforms, custom := 0, 0
	for _, l := range sent {
		switch {
		case slices.Contains(labels, l):
			continue
		case slices.Contains(bbPlatform, l):
			platforms++
		case l == "":
			return nil, "Every custom label cannot be empty."
		case len(l) > 50:
			return nil, "Every custom label cannot be more than 50 characters."
		case !bbLabel.MatchString(l):
			return nil, "Every custom label must be named in the allowed pattern (lowercase alphanumeric characters and dots only)."
		case bbReserved.MatchString(l):
			return nil, "There are disallowed system labels."
		default:
			custom++
		}
		labels = append(labels, l)
	}
	switch {
	case platforms > 1:
		return nil, "Only one platform label must be provided."
	case custom > 10:
		return nil, "The number of custom labels cannot be more than 10."
	case platforms == 0:
		labels = append(labels, "linux")
	}
	return labels, ""
}

func (b *bitbucket) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	b.mu.Lock()
	defer b.mu.Unlock()
	answer := func(status int, body string, args ...any) {
		w.WriteHeader(status)
		fmt.Fprintf(w, body, args...)
	}
	refuse := func(why string) {
		answer(400, `{"key": "agent-service.request.bad-request", "message": %q, "arguments": {}}`, why)
	}
	// The path is taken as it was sent. A runner's ID must come in braces,
	// and the braces percent encoded.
	path, found := strings.CutPrefix(r.RequestURI, "/2.0/"+b.scope)
	path, query, _ := strings.Cut(path, "?")
	call := r.Method + " " + path
	b.calls = append(b.calls, call)
	b.asked.Add(1)
	if r.Header.Get("Authorization") != "Bearer s3cret" {
		answer(401, `{"type": "error", "error": {"message": "Token is invalid, expired, or not supported for this endpoint."}}`)
		return
	}
	// What a 429 from Bitbucket holds was not seen.
	if status := b.refuse.Swap(0); status != 0 {
		if b.after != "" {
			w.Header().Set("Retry-After", b.after)
		}
		answer(int(status), "")
		return
	}
	if b.odd.call != "" && strings.HasPrefix(call, b.odd.call) {
		answer(b.odd.status, "%s", b.odd.body)
		return
	}
	if (r.Method == "POST" || r.Method == "PUT") && r.Header.Get("Content-Type") != "application/json" {
		answer(415, `{"code": 415, "message": "HTTP 415 Unsupported Media Type"}`)
		return
	}
	var sent struct {
		Name   string
		Labels []string
	}
	json.NewDecoder(r.Body).Decode(&sent)
	show := func(r *bbRunner, more string) string {
		state := `"status": "ONLINE", "updated_on": "2026-12-11T17:23:00.994859Z", "cordoned": false`
		if b.busy.Load() {
			state += `, "step": {"uuid": "{s-s}", "type": "PIPELINE_STEP"}`
		}
		labels, _ := json.Marshal(r.labels)
		return fmt.Sprintf(`{"uuid": "{%s}", "name": %q, "labels": %s, "state": {%s}%s}`, r.id, r.name, labels, state, more)
	}
	id := bbRunnerID.FindStringSubmatch(path)
	at := -1
	if id != nil {
		at = slices.IndexFunc(b.runners, func(r *bbRunner) bool { return r.id == id[1] })
	}
	switch {
	case !found:
		answer(404, `{"type": "error", "error": {"message": "Resource not found"}}`)
	case call == "GET ":
		if _, repo, ok := strings.Cut(b.scope, "repositories/"); ok {
			answer(200, `{"uuid": "{r-r}", "full_name": %q, "workspace": {"uuid": "{w-w}"}}`, repo)
		} else {
			answer(200, `{"uuid": "{w-w}", "slug": "acme"}`)
		}
	case call == "GET /pipelines-config/runners":
		// Ten to a page unless more are asked for, and never more than 100.
		q := r.URL.Query()
		size, _ := strconv.Atoi(q.Get("pagelen"))
		if size < 1 {
			size = 10
		}
		page, _ := strconv.Atoi(q.Get("page"))
		from := min(max(page-1, 0)*min(size, 100), len(b.runners))
		var values []string
		for _, r := range b.runners[from:min(from+min(size, 100), len(b.runners))] {
			values = append(values, show(r, ""))
		}
		answer(200, `{"page": %d, "values": [%s], "size": %d, "pagelen": %d}`, max(page, 1), strings.Join(values, ", "), len(b.runners), len(values))
	case call == "POST /pipelines-config/runners":
		labels, refusal := bbLabels(sent.Labels)
		switch {
		case sent.Name == "":
			refuse("The name cannot be empty.")
		case len(sent.Name) > 50:
			refuse("The name cannot be more than 50 characters.")
		case refusal != "":
			refuse(refusal)
		default:
			b.made++
			n := fmt.Sprint(b.made)
			b.runners = append(b.runners, &bbRunner{id: "u-" + n, name: sent.Name, labels: labels})
			answer(200, "%s", show(b.runners[len(b.runners)-1], `, "oauth_client": {"id": "id-`+n+`", "secret": "sec-`+n+`"}`))
		}
	case id == nil || query != "":
		answer(404, `{"type": "error", "error": {"message": "Resource not found"}}`)
	case at < 0:
		answer(404, `{"key": "agent-service.runner.not-found", "message": "Runner with the uuid {%s} not found."}`, id[1])
	case r.Method == "GET":
		answer(200, "%s", show(b.runners[at], ""))
	case r.Method == "PUT":
		// The answer shows the runner as it was, or as it is. Both were seen.
		was := show(b.runners[at], "")
		if labels, refusal := bbLabels(sent.Labels); sent.Name == "" {
			refuse("Cannot build RepositoryRunner, some of required attributes are not set [name]")
		} else if refusal != "" {
			refuse(refusal)
		} else {
			b.runners[at].name, b.runners[at].labels = sent.Name, labels
			answer(200, "%s", was)
		}
	case r.Method == "DELETE":
		// Bitbucket deletes a runner in the middle of a step too.
		b.runners = slices.Delete(b.runners, at, at+1)
		w.WriteHeader(204)
	default:
		answer(405, "")
	}
}

// bbScript is bitbucket.sh for a scope of the fake, as a pool would run it.
func bbScript(t *testing.T, b *bitbucket) *script {
	return &script{path: serviceScript(t, "bitbucket"), env: []string{"SERVICE_URL=" + b.url, "SERVICE_TOKEN=s3cret", "SERVICE_SCOPE=" + b.scope, "TMPDIR=" + t.TempDir()}}
}

// The IDs are asked for once on a Mac too, whose ps ends its line with spaces.
func TestBitbucketAsksOnceOnAMac(t *testing.T) {
	b := newBitbucket(t, "repositories/acme/api")
	if !strings.HasSuffix(serviceScript(t, "bitbucket"), ".sh") {
		t.Skip("Windows has no ps")
	}
	s, bin := bbScript(t, b), filepath.Dir(writeScript(t, "echo 'Thu Dec 17 13:04:41 2026    '", ""))
	entries, _ := os.ReadDir(bin)
	if err := os.Rename(filepath.Join(bin, entries[0].Name()), filepath.Join(bin, "ps")); err != nil {
		t.Fatal(err)
	}
	s.env = append(s.env, "PATH="+bin+":"+os.Getenv("PATH"))
	for _, name := range []string{"srv-a-linux-0-abc123", "srv-a-linux-0-def456"} {
		b.said()
		if _, err := s.Start(t.Context(), name, nil); err != nil {
			t.Fatal(err)
		}
	}
	if got := b.said(); got != "POST /pipelines-config/runners" {
		t.Errorf("the next start asked %s", got)
	}
}

// A runner is made where the scope says, with labels Bitbucket takes, and its
// key carries the IDs its machine needs. The IDs are asked for once.
func TestBitbucketStart(t *testing.T) {
	b := newBitbucket(t, "repositories/acme/api")
	s, ctx := bbScript(t, b), t.Context()

	r, err := s.Start(ctx, "srv-a-linux-0-abc123", []string{"self-hosted", "Srv_A", "linux", "x64", "macos-15", "-my label-", "srv-a", "linux-big"})
	if err != nil || r.key != "u-1 id-1 sec-1 w-w r-r" {
		t.Errorf("start gave %q, %v", r.key, err)
	}
	if got, want := b.said(), "GET , GET /pipelines-config/runners, POST /pipelines-config/runners"; got != want {
		t.Errorf("the first start asked\n%s\nwant\n%s", got, want)
	}
	if got, want := b.labels(), "self.hosted linux.shell my.label srv.a x64"; b.names() != "srv-a-linux-0-abc123" || got != want {
		t.Errorf("the runner %s has the labels %s, want %s", b.names(), got, want)
	}
	if r, err := s.Start(ctx, "srv-a-linux-0-def456", nil); err != nil || r.key != "u-2 id-2 sec-2 w-w r-r" || b.said() != "POST /pipelines-config/runners" {
		t.Errorf("the next start gave %q, %v", r.key, err)
	}

	w := newBitbucket(t, "workspaces/acme")
	s = bbScript(t, w)
	if r, err := s.Start(ctx, "srv-a-linux-0-abc123", nil); err != nil || r.key != "u-1 id-1 sec-1 w-w" {
		t.Errorf("a workspace's start gave %q, %v", r.key, err)
	}
}

// What Bitbucket would refuse, or answer badly, fails with its reason, and
// never with a key that is not one.
func TestBitbucketStartFails(t *testing.T) {
	b := newBitbucket(t, "workspaces/acme")
	s, ctx := bbScript(t, b), t.Context()
	fails := func(what, want string, name string, labels ...string) {
		t.Helper()
		if r, err := s.Start(ctx, name, labels); err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%s gave %q, %v, want an error with %q", what, r.key, err, want)
		}
	}
	fails("eleven labels", "ten labels of your own", "srv-a-linux-0-abc123", "1", "2", "3", "4", "5", "6", "7", "8", "9", "10", "11")
	fails("a long name", "Bitbucket answered 400. The name cannot be more than 50 characters.", strings.Repeat("n", 44)+"-abc123")
	fails("a long label", "Every custom label cannot be more than 50 characters.", "srv-a-linux-0-abc123", strings.Repeat("l", 51))
	if b.names() != "" {
		t.Errorf("runners were made all the same, %s", b.names())
	}

	b.oddly("POST", 200, `{"type": "pipeline_runner"}`)
	fails("an answer without a key", "exit status", "srv-a-linux-1-abc123")
	for _, body := range []string{`<html>Sign in</html>`, `{}`} {
		b.oddly("GET", 200, body)
		fails("a scope without an ID", "exit status", "srv-a-linux-2-abc123")
	}
	b.oddly("GET", 403, `{"type": "error", "error": {"message": "Your credentials lack one or more required privilege scopes.", "detail": {"required": ["read:workspace:bitbucket"], "granted": []}}}`)
	fails("a token without a scope", "Bitbucket answered 403. Your credentials lack one or more required privilege scopes. The token needs read:workspace:bitbucket.", "srv-a-linux-3-abc123")

	for _, scope := range []string{"workspaces/", "workspaces/a/b", "repositories/acme", "repositories/a/b/c", "teams/acme", "workspaces/a b"} {
		s.env[2] = "SERVICE_SCOPE=" + scope
		b.said()
		if _, err := s.Check(ctx); err == nil || !strings.Contains(err.Error(), "SERVICE_SCOPE must be") || b.said() != "" {
			t.Errorf("the scope %q gave %v", scope, err)
		}
	}
}

// A slot's first start since its pool began deletes the runners of its own
// named makes a runner's name as the pool does, for a host, a pool and a
// slot.
func named(host, pool string, slot int) string {
	return runnerName(config{Host: host, Pool: pool}, slot)
}

// A slot's first start since its pool began deletes the runners of its own
// name, wherever they are in the list, and no others.
func TestBitbucketSweeps(t *testing.T) {
	b := newBitbucket(t, "workspaces/acme")
	s, ctx := bbScript(t, b), t.Context()
	for n := range 100 {
		b.add(fmt.Sprint("other-", n))
	}
	// The pool linux-1 has a slot 0, whose runners start like those of the
	// pool linux in its slot 1. So do those of slot 10.
	mine := named("srv-a", "linux", 1)
	// The host srv with the pool a-linux would read the same without the dot.
	others := []string{named("srv-a", "linux", 0), named("srv-a", "linux", 10), named("srv-b", "linux", 1), named("srv-a", "linux-1", 0), named("srv", "a-linux", 1), mine[:strings.LastIndex(mine, "-")]}
	b.add(named("srv-a", "linux", 1))
	b.add(others...)
	b.add(named("srv-a", "linux", 1))
	if _, err := s.Start(ctx, mine, nil); err != nil {
		t.Fatal(err)
	}
	if got, want := strings.Fields(b.names())[100:], append(others, mine); !slices.Equal(got, want) {
		t.Errorf("after the first start there are\n%s\nwant\n%s", got, want)
	}

	// A leftover that cannot be deleted is no reason to make one more.
	old, next := named("srv-a", "linux", 2), named("srv-a", "linux", 2)
	b.add(old)
	b.oddly("DELETE", 500, "")
	if r, err := s.Start(ctx, next, nil); err == nil || strings.Contains(b.names(), next) {
		t.Errorf("start gave %q, %v with a leftover it could not delete", r.key, err)
	}
	b.oddly("", 0, "")
	if _, err := s.Start(ctx, next, nil); err != nil || strings.Contains(b.names(), old) {
		t.Errorf("the next start gave %v and left %s", err, b.names())
	}

	// It reads ten pages at most, so a leftover past 1,000 runners stays.
	b = newBitbucket(t, "workspaces/acme")
	s = bbScript(t, b)
	for n := range 1200 {
		b.add(fmt.Sprint("other-", n))
	}
	old = named("srv-a", "linux", 0)
	b.add(old)
	if _, err := s.Start(ctx, named("srv-a", "linux", 0), nil); err != nil || !strings.Contains(b.names(), old) {
		t.Errorf("start gave %v with 1,200 runners", err)
	}
	if got := strings.Count(b.said(), "GET /pipelines-config/runners"); got != 10 {
		t.Errorf("start read %d pages of runners, want 10", got)
	}
}

// Stop holds steps off before it asks, deletes only a runner that says it is
// idle, and takes one that is gone as stopped.
func TestBitbucketStop(t *testing.T) {
	b := newBitbucket(t, "workspaces/acme")
	s, ctx := bbScript(t, b), t.Context()
	start := func() runner {
		t.Helper()
		r, err := s.Start(ctx, "srv-a-linux-0-abc123", []string{"x64"})
		if err != nil {
			t.Fatal(err)
		}
		b.said()
		return r
	}
	const one = "/pipelines-config/runners/%7Bu-"

	r := start()
	if err := s.Stop(ctx, r); err != nil || b.names() != "" {
		t.Errorf("stopping an idle runner gave %v and left %q", err, b.names())
	}
	if got, want := b.said(), "PUT "+one+"1%7D, GET "+one+"1%7D, DELETE "+one+"1%7D"; got != want {
		t.Errorf("stop asked\n%s\nwant\n%s", got, want)
	}
	if err := s.Stop(ctx, r); err != nil {
		t.Errorf("stopping a runner that is gone gave %v", err)
	}

	r = start()
	b.busy.Store(true)
	if err := s.Stop(ctx, r); err == nil || !strings.Contains(err.Error(), "the runner is busy") || b.names() == "" {
		t.Errorf("stopping a busy runner gave %v and left %q", err, b.names())
	}
	if got := b.labels(); got != "self.hosted linux.arm64" {
		t.Errorf("steps were not held off, as the runner has the labels %s", got)
	}
	b.busy.Store(false)
	for _, body := range []string{`<html>Sign in</html>`, `{}`, `{"state": {}}`, `{"state": {"status": "ONLINE", "step": null}}`} {
		b.oddly("GET", 200, body)
		if err := s.Stop(ctx, r); err == nil || b.names() == "" {
			t.Errorf("stop gave %v and left %q when Bitbucket said %s", err, b.names(), body)
		}
	}
	b.oddly("DELETE", 500, "")
	if err := s.Stop(ctx, r); err == nil {
		t.Error("stop took a delete that failed as done")
	}
	b.oddly("", 0, "")

	// Its machine is gone, so there is nothing to ask.
	b.busy.Store(true)
	r.gone = true
	b.said()
	if err := s.Stop(ctx, r); err != nil || b.names() != "" || b.said() != "DELETE "+one+"2%7D" {
		t.Errorf("stopping a runner whose machine is gone gave %v and left %q", err, b.names())
	}
	if err := s.Stop(ctx, r); err != nil {
		t.Errorf("stopping it again gave %v", err)
	}
}

// Bitbucket fails a step when no runner is online, and says so. A runner
// that is paused keeps its step, and matches no step of ours.
func TestBitbucketPause(t *testing.T) {
	b := newBitbucket(t, "workspaces/acme")
	s, ctx := bbScript(t, b), t.Context()
	if !s.Drops(ctx) {
		t.Error("bitbucket.sh does not know the word online")
	}
	r, err := s.Start(ctx, "srv-a-linux-0-abc123", []string{"x64"})
	if err != nil {
		t.Fatal(err)
	}
	b.busy.Store(true)
	if err := s.Pause(ctx, r); err != nil || b.labels() != "self.hosted linux.arm64" || b.names() != "srv-a-linux-0-abc123" {
		t.Errorf("pause gave %v, and left %q with the labels %s", err, b.names(), b.labels())
	}
	r.key = "u-9 id sec w-w"
	if s.Pause(ctx, r) == nil {
		t.Error("pausing a runner that is not there passed")
	}
}

// Check proves that runners can be made and deleted, and leaves none.
func TestBitbucketCheck(t *testing.T) {
	b := newBitbucket(t, "repositories/acme/api")
	s, ctx := bbScript(t, b), t.Context()
	if found, err := s.Check(ctx); err != nil || found != "Bitbucket lets us manage runners for repositories/acme/api." || b.names() != "" {
		t.Errorf("check gave %q, %v and left %q", found, err, b.names())
	}
	if got, want := b.said(), "GET , POST /pipelines-config/runners, DELETE /pipelines-config/runners/%7Bu-1%7D"; got != want {
		t.Errorf("check asked\n%s\nwant\n%s", got, want)
	}
	b.oddly("DELETE", 500, "")
	if _, err := s.Check(ctx); err == nil {
		t.Error("check passed though its runner could not be deleted")
	}
}

// Left names the runners of a host, for testpilot remove, and says nothing
// when there are none.
func TestBitbucketLeft(t *testing.T) {
	b := newBitbucket(t, "workspaces/acme")
	s, ctx := bbScript(t, b), t.Context()
	if said := s.left(ctx, "srv-a"); said != "" {
		t.Errorf("with no runners it said %q", said)
	}
	mine := []string{named("srv-a", "linux", 0), named("srv-a", "vm", 1)}
	b.add(mine[0], named("srv-ab", "linux", 0), named("srv-a-b", "linux", 0), "other", mine[1])
	want := "Bitbucket still lists these runners with this host's name, and their keys still work.\nDelete them under Runners, in the Pipelines settings of workspaces/acme.\n" + strings.Join(mine, "\n")
	if said := s.left(ctx, "srv-a"); said != want {
		t.Errorf("it said\n%s\nwant\n%s", said, want)
	}

	// It names twenty and counts the rest.
	for n := range 30 {
		b.add(named("srv-a", "big", n))
	}
	if said := s.left(ctx, "srv-a"); strings.Count(said, "\n") != 22 || !strings.HasSuffix(said, "\nand 12 more") {
		t.Errorf("with 32 runners it said\n%s", said)
	}
}

// fakeJava prints what Bitbucket's runner 8.0.0 printed on 2026-12-11, for
// the part that PLAY names. It notes how it was started, and what it had
// last printed when it was told to stop. Like the real one, it finishes its
// step when told, and takes another if it was not.
const fakeJava = `#!/usr/bin/env bash
{ printf '%s\n' "$@"; env; } >"$NOTES/started"
for a; do
  case $a in
    @*) cat "${a#@}" >"$NOTES/options" ;;
    *directory.working=*) clone=${a#*=}/u-1/build/.git ;;
  esac
done
last= told=
say() { last=$1; echo "[2026-12-11 12:23:00,373] $1"; }
trap 'echo "$last" >"$NOTES/told"; told=yes; say "Updating runner state to \"OFFLINE\"."' TERM
[ "$PLAY" != deaf ] || trap '' TERM
# The real runner goes on after a third of a second. This one waits longer,
# so that a slow test is not taken for a late signal.
pause() { for _ in $(seq "${PAUSES:-100}"); do [ -n "$told" ] || [ "$PLAY" = deaf ] || sleep 0.05; done; }
step() {
  say "Setting runner state to executing step."
  say "Executing step. StepId{accountUuid={w-w}, repositoryUuid={r-r}, pipelineUuid={p-p}, stepUuid={s-$1}}"
  [ "$1" = 1 ] || { sleep 0.5; touch "$NOTES/second"; }
  if [ "$PLAY" != skipped ]; then
    mkdir -p "$clone"
    printf '[core]\n\tbare = false\n[remote "origin"]\n\turl = http://bitbucket.org/acme/api\n\tfetch = +refs/heads/main:refs/remotes/origin/main\n' >"$clone/config"
    say "Updating step progress to BUILDING."
  fi
  say "Executing build script in native script."
  sleep 0.2
  case $PLAY in
    skipped) say "Step was already complete skipping." ;;
    stopped) say "Updating step progress to PARSING_TEST_RESULTS."; pause; say "Tearing down directories."
      say "Step was completed with result: Result{status=COMPLETED, error=None}." ;;
    failed) say "Updating step progress to PARSING_TEST_RESULTS."; pause; say "Tearing down directories."
      say "Completing step with result Result{status=FAILED, error=None}." ;;
    *) say "Updating step progress to PARSING_TEST_RESULTS."; pause; say "Tearing down directories."
      say "Completing step with result Result{status=PASSED, error=None}." ;;
  esac
  say "Setting runner state to not executing step."
  pause
}
version=8.0.0
[ "$PLAY" != newer ] || version=9.1.0
[ "$PLAY" = mute ] || say "Runner version: $version"
say 'Updating runner status to "ONLINE" and checking for new steps assigned to the runner after 0 seconds and then every 30 seconds.'
say 'Updating runner state to "ONLINE".'
case $PLAY in
  denied) say 'An error occurred whilst updating runner state to "ONLINE".'
    say 'Updating runner state to "ONLINE".'; say 'An error occurred whilst updating runner state to "ONLINE".'; exit ;;
  idle) say 'Updating runner state to "ONLINE".'; say 'Updating runner state to "ONLINE".'; exit ;;
esac
step 1
[ -n "$told" ] || step 2
say "Shutdown completed"
`

// guest runs start-bitbucket in an image whose java plays a part. It returns
// what was printed, and reads what the java noted.
func guest(t *testing.T, play, key string, stdin string) (out string, err error, noted func(string) string) {
	if runtime.GOOS == "windows" {
		t.Skip("the scripts need bash")
	}
	home := t.TempDir()
	os.MkdirAll(filepath.Join(home, "bitbucket-runner", "bin"), 0o700)
	os.WriteFile(filepath.Join(home, "java"), []byte(fakeJava), 0o700)
	cmd := exec.CommandContext(t.Context(), "bash", "images/guest/start-bitbucket")
	cmd.Env = []string{"HOME=" + home, "SHELL=" + os.Getenv("SHELL"), "TMPDIR=" + home, "PATH=" + home + string(os.PathListSeparator) + os.Getenv("PATH"), "NOTES=" + home, "PLAY=" + play, "TESTPILOT_KEY=" + key}
	cmd.Stdin = strings.NewReader(stdin)
	// A java that start-bitbucket ended can leave a command of its own, such
	// as the mkdir of its clone, still writing in home. So all of them go,
	// and home is emptied once they have, before the test's own clean-up.
	ownGroup(cmd)
	t.Cleanup(func() {
		killGroup(cmd)
		for end := time.Now().Add(5 * time.Second); os.RemoveAll(home) != nil && time.Now().Before(end); {
			time.Sleep(10 * time.Millisecond)
		}
	})
	b, err := cmd.CombinedOutput()
	return string(b), err, func(name string) string {
		b, err := os.ReadFile(filepath.Join(home, name))
		if err != nil {
			return "missing"
		}
		return strings.TrimSpace(string(b))
	}
}

// The machine's runner is online until its step's own work is over, is told
// to stop before the step is reported, and takes no second one.
func TestStartBitbucket(t *testing.T) {
	const key = "u-1 id-1 sec-1 w-w r-r"
	out, err, noted := guest(t, "passed", key, "")
	want := []string{"] Runner version: 8.0.0\nCurrent runner version: '8.0.0'\n", "stepUuid={s-1}}\nListening for Jobs\n::testpilot:: RUN_ID=p-p\n::testpilot:: JOB=s-1\nRunning job: s-1\n",
		"] Updating step progress to BUILDING.\n::testpilot:: REPOSITORY=acme/api\n", "\nJob completed with result: Succeeded\n", "] Shutdown completed\n"}
	at := 0
	for _, w := range want {
		i := strings.Index(out[at:], w)
		if i < 0 {
			t.Fatalf("after %d characters there is no %q in\n%s", at, w, out)
		}
		at += i
	}
	if told := noted("told"); err != nil || told != "Updating step progress to PARSING_TEST_RESULTS." || strings.Count(out, "Executing step.") != 1 {
		t.Errorf("it gave %v, and told the runner to stop after %q\n%s", err, told, out)
	}
	started := noted("started")
	for _, option := range []string{"account.uuid={w-w}", "repository.uuid={r-r}", "uuid={u-1}", "oauth.client.id=id-1", "runtime=linux-shell", "shutdown.timeout.seconds=604800"} {
		if !strings.Contains(started, "\n-Dbitbucket.pipelines.runner."+option+"\n") {
			t.Errorf("java was started without %s\n%s", option, started)
		}
	}
	if options := noted("options"); options != "-Dbitbucket.pipelines.runner.oauth.client.secret=sec-1" || strings.Contains(started, "sec-1") {
		t.Errorf("the secret is in java's command line or its environment, or not in its options, which are %q\n%s", options, started)
	}

	// A workspace's runner has no repository, and a key can come on
	// standard input.
	if out, err, noted := guest(t, "passed", "", "u-1 id-1 sec-1 w-w\n"); err != nil || !strings.Contains(noted("started"), "\n-Dbitbucket.pipelines.runner.repository.uuid=\n") {
		t.Errorf("a workspace's runner gave %v\n%s", err, out)
	}
	for play, result := range map[string]string{"failed": "Failed", "stopped": "Canceled"} {
		if out, err, _ := guest(t, play, key, ""); err != nil || !strings.Contains(out, "\nJob completed with result: "+result+"\n") {
			t.Errorf("a step that %s gave %v\n%s", play, err, out)
		}
	}
	// A step that was over before it began prints less.
	if out, err, noted := guest(t, "skipped", key, ""); err != nil || noted("told") != "Setting runner state to not executing step." || strings.Count(out, "Executing step.") != 1 {
		t.Errorf("a step that was skipped gave %v, and the runner was told to stop after %q\n%s", err, noted("told"), out)
	}
}

// While its standard input is open the machine holds its step open, with
// its runner halted where the step's own work is over.
func TestStartBitbucketHolds(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("the scripts need bash")
	}
	home := t.TempDir()
	os.MkdirAll(filepath.Join(home, "bitbucket-runner", "bin"), 0o700)
	os.WriteFile(filepath.Join(home, "java"), []byte(fakeJava), 0o700)
	out, _ := os.Create(filepath.Join(home, "out"))
	defer out.Close()
	cmd := exec.Command("bash", "images/guest/start-bitbucket")
	// Left alone, the stand-in for java goes on after a fifth of a second.
	cmd.Env = []string{"HOME=" + home, "SHELL=" + os.Getenv("SHELL"), "TMPDIR=" + home, "PATH=" + home + string(os.PathListSeparator) + os.Getenv("PATH"), "NOTES=" + home, "PLAY=passed", "PAUSES=4", "TESTPILOT_KEY=u-1 id-1 sec-1 w-w r-r"}
	cmd.Stdout, cmd.Stderr = out, out
	in, _ := cmd.StdinPipe()
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	said := func() string { b, _ := os.ReadFile(out.Name()); return string(b) }
	for start := time.Now(); !strings.Contains(said(), "::testpilot:: LEAVING\n"); time.Sleep(20 * time.Millisecond) {
		if time.Since(start) > 10*time.Second {
			t.Fatalf("it never said that it is leaving\n%s", said())
		}
	}
	time.Sleep(time.Second)
	if got := said(); !strings.HasSuffix(got, "] Updating step progress to PARSING_TEST_RESULTS.\n::testpilot:: LEAVING\n") {
		t.Errorf("the runner went on while standard input was open\n%s", got)
	}
	in.Close()
	if err := cmd.Wait(); err != nil || !strings.Contains(said(), "\nJob completed with result: Succeeded\n") {
		t.Errorf("once standard input ended it gave %v\n%s", err, said())
	}
	if told, _ := os.ReadFile(filepath.Join(home, "told")); strings.TrimSpace(string(told)) != "Updating step progress to PARSING_TEST_RESULTS." {
		t.Errorf("the runner was told to stop after %q", told)
	}
}

// A runner that does not stop is ended before its second step can run any
// command, and that is an error.
func TestStartBitbucketFailsClosed(t *testing.T) {
	out, err, noted := guest(t, "deaf", "u-1 id-1 sec-1 w-w r-r", "")
	time.Sleep(time.Second)
	if err == nil || !strings.HasSuffix(out, "start-bitbucket ended the runner. It took a second step.\n") || noted("second") != "missing" {
		t.Errorf("it gave %v\n%s", err, out)
	}
	// One whose key Bitbucket refuses is never called ready, and neither is
	// one that has asked only once.
	for _, play := range []string{"denied", "idle"} {
		out, _, _ := guest(t, play, "u-1 id-1 sec-1 w-w r-r", "")
		if got, want := strings.Count(out, "Listening for Jobs"), map[string]int{"idle": 1}[play]; got != want {
			t.Errorf("a runner that is %s was called ready %d times, want %d\n%s", play, got, want, out)
		}
		if play == "idle" && !strings.Contains(out, "ONLINE\".\n[2026-12-11 12:23:00,373] Updating runner state to \"ONLINE\".\nListening for Jobs\n") {
			t.Errorf("an idle runner was called ready too soon\n%s", out)
		}
	}
	// Only the version that was proven is run, by what the runner says of
	// itself.
	for play, why := range map[string]string{"newer": "It is version 9.1.0, and only 8.0.0 is known to stop after one step.", "mute": "It did not say which version it is."} {
		out, err, _ := guest(t, play, "u-1 id-1 sec-1 w-w r-r", "")
		if err == nil || !strings.HasSuffix(out, "start-bitbucket ended the runner. "+why+"\n") || strings.Contains(out, "Listening for Jobs") || strings.Contains(out, "Executing step") {
			t.Errorf("a runner that is %s gave %v\n%s", play, err, out)
		}
	}
}

// The service that holds the machine may end while its step runs, as a
// restart ends it, and then what start-bitbucket prints goes nowhere and its
// standard input ends. The runner finishes its step all the same, is told to
// stop once the step's own work is over, and the machine leaves.
func TestStartBitbucketOutlivesItsWatcher(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("the scripts need bash")
	}
	home := t.TempDir()
	os.MkdirAll(filepath.Join(home, "bitbucket-runner", "bin"), 0o700)
	os.WriteFile(filepath.Join(home, "java"), []byte(fakeJava), 0o700)
	cmd := exec.CommandContext(t.Context(), "bash", "images/guest/start-bitbucket")
	cmd.Env = []string{"HOME=" + home, "SHELL=" + os.Getenv("SHELL"), "TMPDIR=" + home, "PATH=" + home + string(os.PathListSeparator) + os.Getenv("PATH"), "NOTES=" + home, "PLAY=passed", "TESTPILOT_KEY=u-1 id-1 sec-1 w-w r-r"}
	in, _ := cmd.StdinPipe()
	out, _ := cmd.StdoutPipe()
	ownGroup(cmd)
	t.Cleanup(func() { killGroup(cmd) })
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	// The watcher goes once the machine is online, before its step.
	r := bufio.NewReader(out)
	for {
		line, err := r.ReadString('\n')
		if err != nil {
			t.Fatal("it never said it was online")
		}
		if line == "Listening for Jobs\n" {
			break
		}
	}
	out.Close()
	in.Close()
	done := make(chan error, 1)
	go func() { done <- cmd.Wait() }()
	select {
	case <-done:
	case <-time.After(20 * time.Second):
		t.Fatal("start-bitbucket did not end")
	}
	b, _ := os.ReadFile(filepath.Join(home, "told"))
	if told := strings.TrimSpace(string(b)); told != "Updating step progress to PARSING_TEST_RESULTS." {
		t.Errorf("the runner was told to stop after %q, so its step was cut short", told)
	}
}

// A pool of Windows or macOS machines, which its LABELS say, has Bitbucket's
// runner of that system, whose label a step asks for. Any other pool has the
// Linux Shell one, as before.
func TestBitbucketRunsOn(t *testing.T) {
	for _, c := range []struct{ setting, want string }{
		{"LABELS=macos,arm64", "self.hosted macos arm64"},
		{"LABELS=Windows x64", "self.hosted windows x64"},
		{"GUEST_CMD=powershell -NoProfile -ExecutionPolicy Bypass -File C:/testpilot/start-bitbucket.ps1", "self.hosted windows"},
		{"LABELS=x64,macos-15", "self.hosted linux.shell x64"},
		{"LABELS=", "self.hosted linux.shell"},
	} {
		b := newBitbucket(t, "workspaces/acme")
		s := bbScript(t, b)
		s.env = append(s.env, c.setting)
		// The pool gives its runners the labels in LABELS, and more.
		labels := []string{"self-hosted"}
		if l, ok := strings.CutPrefix(c.setting, "LABELS="); ok {
			labels = append(labels, strings.FieldsFunc(l, func(r rune) bool { return r == ',' || r == ' ' })...)
		}
		if _, err := s.Start(t.Context(), "srv-a-mac-0-abc123", labels); err != nil || b.labels() != c.want {
			t.Errorf("with %s the runner has %s, %v, want %s", c.setting, b.labels(), err, c.want)
		}
	}
}
