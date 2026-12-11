package main

import (
	"cmp"
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"html"
	"net"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"regexp"
	"runtime"
	"strconv"
	"strings"
	"syscall"
	"time"
)

// setupAddr is where setup's page is. The port is always the same, so that
// the page can be reached through ssh on a machine without a browser.
const setupAddr = "127.0.0.1:8066"

// An org is an organization's name, and a repo is owner/repo.
var validTarget = regexp.MustCompile(`^[\w.-]+(/[\w.-]+)?$`)

// setup connects this machine to a service, and writes the settings that go
// with it to the current folder. GitHub is built in, and a service script can
// set itself up.
func setup(args []string) error {
	if len(args) != 2 {
		return errors.New("testpilot setup takes a service and who to connect to, such as\n  testpilot setup github my-org")
	}
	dir, err := os.Getwd()
	if err != nil {
		return err
	}
	file := filepath.Join(dir, "host.env")
	if _, err := os.Lstat(file); err == nil {
		return fmt.Errorf("%s is already there. Move it away to start over.", file)
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	var lines []string
	if service, target := args[0], args[1]; service == "github" {
		lines, err = setupGitHub(ctx, target, dir)
	} else {
		lines, err = (&script{path: service}).setup(ctx, target)
	}
	if err != nil {
		return err
	}
	lines = append(lines, "LOG_DIR="+defaultLogs(dir))
	if err := writeNew(file, strings.Join(lines, "\n")+"\n"); err != nil {
		return err
	}
	fmt.Printf("Connected to %s. The settings are in %s.\n", args[1], file)
	return nil
}

// setup runs a service script with the word setup. The script can talk to the
// user over standard error and input, and prints the settings it wants.
func (s *script) setup(ctx context.Context, target string) ([]string, error) {
	path, err := filepath.Abs(s.path)
	if err != nil {
		return nil, err
	}
	if err := findProgram(path); err != nil {
		return nil, fmt.Errorf("there is no service %s (%v)", s.path, err)
	}
	cmd := command(ctx, path, "setup", target)
	cmd.Stdin, cmd.Stderr = os.Stdin, os.Stderr
	out, err := cmd.Output()
	if err != nil {
		return nil, fmt.Errorf("%s could not set itself up, %w", s.path, err)
	}
	lines := []string{"SERVICE=" + path}
	for line := range strings.Lines(string(out)) {
		line = strings.TrimSpace(line)
		if name, _, ok := strings.Cut(line, "="); !ok || !validName(name) {
			return nil, fmt.Errorf("%s setup printed a line that is not NAME=value", s.path)
		}
		lines = append(lines, line)
	}
	return lines, nil
}

// setupGitHub makes a GitHub App for the user to own, and puts its key in dir.
func setupGitHub(ctx context.Context, target, dir string) ([]string, error) {
	if !validTarget.MatchString(target) {
		return nil, errors.New("testpilot setup github takes your organization, or owner/repo for a personal account")
	}
	keyFile := filepath.Join(dir, "app.pem")
	if _, err := os.Lstat(keyFile); err == nil {
		return nil, fmt.Errorf("%s is already there. Move it away to start over.", keyFile)
	}
	ln, err := net.Listen("tcp", setupAddr)
	if err != nil {
		return nil, err
	}
	fmt.Printf("Open http://%s in a browser.\n", setupAddr)
	fmt.Printf("If this machine has none, connect to it with ssh -L 8066:%s first.\n\n", setupAddr)
	openBrowser("http://" + setupAddr)

	g := &GitHub{API: "https://api.github.com", Target: target, HTTP: &http.Client{Timeout: 30 * time.Second}}
	key, err := g.create(ctx, ln, "https://github.com")
	if err != nil {
		return nil, err
	}
	if err := writeNew(keyFile, key); err != nil {
		return nil, err
	}
	if g.Key, err = loadKey(keyFile); err != nil {
		return nil, err
	}
	fmt.Println("Your App is made. Now install it on the page that opened.")
	if err := g.waitInstalled(ctx, 3*time.Second); err != nil {
		return nil, err
	}
	return []string{
		"GITHUB_TARGET=" + g.Target,
		"GITHUB_APP_ID=" + g.AppID,
		"GITHUB_INSTALLATION_ID=" + g.InstallID,
		"GITHUB_APP_KEY=" + keyFile,
	}, nil
}

// create has the user make an App on GitHub, and returns its private key.
// GitHub fills in its form from a manifest the browser sends, and then sends
// the browser back here with a code to trade for the key.
func (g *GitHub) create(ctx context.Context, ln net.Listener, web string) (string, error) {
	owner, _, personal := strings.Cut(g.Target, "/")
	here, state := "http://"+ln.Addr().String(), rand.Text()
	form := web + "/organizations/" + owner + "/settings/apps/new?state=" + state
	permissions := map[string]string{"actions": "read", "organization_self_hosted_runners": "write"}
	if personal {
		form = web + "/settings/apps/new?state=" + state
		permissions = map[string]string{"actions": "read", "administration": "write"}
	}
	// GitHub takes a name of 34 letters or fewer, and only if nobody has it.
	name := "Testpilot " + owner
	name = name[:min(len(name), 29)] + " " + strings.ToLower(rand.Text()[:4])
	manifest, err := json.Marshal(map[string]any{
		"name":                name,
		"url":                 "https://testpilot.ci",
		"hook_attributes":     map[string]any{"url": "https://testpilot.ci", "active": false},
		"redirect_url":        here + "/done",
		"public":              false,
		"default_permissions": permissions,
	})
	if err != nil {
		return "", err
	}

	type result struct {
		key string
		err error
	}
	results := make(chan result, 1)
	mux := http.NewServeMux()
	mux.HandleFunc("GET /{$}", func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprintf(w, setupPage, html.EscapeString(g.Target), html.EscapeString(form), html.EscapeString(string(manifest)))
	})
	mux.HandleFunc("GET /done", func(w http.ResponseWriter, r *http.Request) {
		if r.FormValue("state") != state {
			http.Error(w, "This page has expired. Run testpilot setup github again.", http.StatusBadRequest)
			return
		}
		var app struct {
			ID  int64  `json:"id"`
			URL string `json:"html_url"`
			Key string `json:"pem"`
		}
		_, err := g.do(ctx, "POST", "/app-manifests/"+url.PathEscape(r.FormValue("code"))+"/conversions", "", nil, &app)
		if err != nil {
			http.Error(w, "GitHub did not make the App. Run testpilot setup github again.", http.StatusBadGateway)
		} else {
			g.AppID = strconv.FormatInt(app.ID, 10)
			http.Redirect(w, r, app.URL+"/installations/new", http.StatusFound)
		}
		select {
		case results <- result{app.Key, err}:
		default:
		}
	})
	srv := &http.Server{Handler: mux, ReadHeaderTimeout: 10 * time.Second}
	go srv.Serve(ln)
	defer func() {
		ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
		defer cancel()
		srv.Shutdown(ctx)
	}()
	select {
	case r := <-results:
		return r.key, r.err
	case <-ctx.Done():
		return "", errors.New("stopped before the App was made")
	}
}

// waitInstalled waits until the App is installed on the target's account.
func (g *GitHub) waitInstalled(ctx context.Context, pause time.Duration) error {
	owner, _, _ := strings.Cut(g.Target, "/")
	for {
		jwt, err := g.jwt(time.Now())
		if err != nil {
			return err
		}
		var found []struct {
			ID      int64 `json:"id"`
			Account struct {
				Login string `json:"login"`
			} `json:"account"`
		}
		// A request that fails is tried again, as the user may take a while.
		g.do(ctx, "GET", "/app/installations", "Bearer "+jwt, nil, &found)
		for _, f := range found {
			if strings.EqualFold(f.Account.Login, owner) {
				g.InstallID = strconv.FormatInt(f.ID, 10)
				return nil
			}
		}
		select {
		case <-ctx.Done():
			return errors.New("stopped before the App was installed. Delete it on GitHub, and app.pem here, to start over.")
		case <-time.After(pause):
		}
	}
}

// writeNew writes a file that only its owner can read.
func writeNew(path, text string) error {
	f, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return err
	}
	_, err = f.WriteString(text)
	return cmp.Or(err, f.Close())
}

// defaultLogs is where the help says to keep logs, if that is set up here.
func defaultLogs(dir string) string {
	for _, home := range []string{"/var/lib/testpilot", "/usr/local/var/testpilot"} {
		if fi, err := os.Stat(home); err == nil && fi.IsDir() {
			return home + "/logs"
		}
	}
	return filepath.Join(dir, "logs")
}

// openBrowser tries to open a page, which the user can also do themselves.
func openBrowser(page string) {
	open := []string{"xdg-open", page}
	switch runtime.GOOS {
	case "darwin":
		open[0] = "open"
	case "windows":
		open = []string{"rundll32", "url.dll,FileProtocolHandler", page}
	}
	// A browser should not be run as root.
	if os.Getenv("SUDO_USER") == "" || runtime.GOOS == "darwin" {
		exec.Command(open[0], open[1:]...).Start()
	}
}

const setupPage = `<!DOCTYPE html><meta charset="utf-8"><meta name="viewport" content="width=device-width">
<title>Testpilot setup</title>
<style>body{background:#000;color:#eee;font:18px/1.6 system-ui;display:grid;place-items:center;min-height:90vh;text-align:center}button{font:inherit;font-weight:600;padding:14px 32px;border:0;border-radius:99px;cursor:pointer}</style>
<form method="post" action="%[2]s"><h1>Connect %[1]s</h1><p>GitHub will make an App that only you own.</p>
<input type="hidden" name="manifest" value="%[3]s"><button>Continue to GitHub</button></form>
`
