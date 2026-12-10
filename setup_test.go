package main

import (
	"context"
	"crypto/rand"
	"crypto/rsa"
	"crypto/x509"
	"encoding/json"
	"encoding/pem"
	"html"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"regexp"
	"strings"
	"testing"
	"time"
)

// TestSetup plays the browser's part in making an App.
func TestSetup(t *testing.T) {
	for target, want := range map[string]string{
		"acme":     "/organizations/acme/settings/apps/new organization_self_hosted_runners",
		"acme/api": "/settings/apps/new administration",
	} {
		rsaKey, _ := rsa.GenerateKey(rand.Reader, 2048)
		key := string(pem.EncodeToMemory(&pem.Block{Type: "RSA PRIVATE KEY", Bytes: x509.MarshalPKCS1PrivateKey(rsaKey)}))
		asked := 0
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			switch r.Method + " " + r.URL.Path {
			case "POST /app-manifests/c0de/conversions":
				if r.Header.Get("Authorization") != "" {
					t.Error("the code was sent with a token")
				}
				json.NewEncoder(w).Encode(map[string]any{"id": 7, "html_url": "https://github.com/apps/x", "pem": key})
			case "GET /app/installations":
				if asked++; asked == 1 {
					http.Error(w, "busy", http.StatusBadGateway)
					return
				}
				io.WriteString(w, `[{"id": 8, "account": {"login": "other"}}, {"id": 9, "account": {"login": "Acme"}}]`)
			default:
				http.Error(w, "unexpected", http.StatusNotFound)
			}
		}))
		defer srv.Close()
		ln, err := net.Listen("tcp", "127.0.0.1:0")
		if err != nil {
			t.Fatal(err)
		}
		g := &GitHub{API: srv.URL, Target: target, HTTP: srv.Client()}
		ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
		defer cancel()
		type made struct {
			key string
			err error
		}
		done := make(chan made, 1)
		go func() {
			k, err := g.create(ctx, ln, "https://github.com")
			done <- made{k, err}
		}()

		browser := &http.Client{CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
		get := func(path string) (*http.Response, string) {
			resp, err := browser.Get("http://" + ln.Addr().String() + path)
			if err != nil {
				t.Fatal(err)
			}
			defer resp.Body.Close()
			b, _ := io.ReadAll(resp.Body)
			return resp, html.UnescapeString(string(b))
		}
		_, page := get("/")
		path, permission, _ := strings.Cut(want, " ")
		if !strings.Contains(page, `action="https://github.com`+path+`?state=`) || !strings.Contains(page, `"`+permission+`":"write"`) {
			t.Errorf("%s got the page %s", target, page)
		}
		if resp, _ := get("/done?code=c0de&state=wrong"); resp.StatusCode != http.StatusBadRequest {
			t.Errorf("a wrong state got %s", resp.Status)
		}
		state := regexp.MustCompile(`state=(\w+)`).FindStringSubmatch(page)[1]
		resp, _ := get("/done?code=c0de&state=" + url.QueryEscape(state))
		if got := resp.Header.Get("Location"); got != "https://github.com/apps/x/installations/new" {
			t.Errorf("the browser was sent to %q", got)
		}
		m := <-done
		if m.err != nil || m.key != key || g.AppID != "7" {
			t.Fatalf("got App %s, %v", g.AppID, m.err)
		}
		g.Key = rsaKey
		if err := g.waitInstalled(ctx, time.Millisecond); err != nil || g.InstallID != "9" {
			t.Errorf("got installation %q, %v", g.InstallID, err)
		}
	}
}

func TestSetupRefuses(t *testing.T) {
	t.Chdir(t.TempDir())
	for _, bad := range [][]string{nil, {"github"}, {"github", "a", "b"}, {"github", "a/b/c"}, {"github", `a" b`}, {"github", ""}, {"missing.sh", "acme"}} {
		if err := setup(bad); err == nil {
			t.Errorf("setup %q was allowed", bad)
		}
	}
	for _, name := range []string{"app.pem", "host.env"} {
		os.WriteFile(name, []byte("mine"), 0o600)
		if err := setup([]string{"github", "acme"}); err == nil || !strings.Contains(err.Error(), name+" is already there") {
			t.Errorf("with %s, got %v", name, err)
		}
	}
}

// A service script can set itself up.
func TestSetupScript(t *testing.T) {
	run := writeScript(t, `[ "$1 $2" = "setup groups/1" ] && echo SERVICE_TOKEN=s3cret`,
		`if ("$args" -eq "setup groups/1") { "SERVICE_TOKEN=s3cret" } else { exit 1 }`)
	t.Chdir(t.TempDir())
	if err := setup([]string{run, "other"}); err == nil {
		t.Error("a script that failed was believed")
	}
	if err := setup([]string{run, "groups/1"}); err != nil {
		t.Fatal(err)
	}
	vars, err := readFiles([]string{"host.env"})
	if err != nil || vars["SERVICE"] != run || vars["SERVICE_TOKEN"] != "s3cret" || vars["LOG_DIR"] == "" {
		t.Errorf("got %v, %v", vars, err)
	}

	noisy := writeScript(t, "echo hello", `"hello"`)
	t.Chdir(t.TempDir())
	if err := setup([]string{noisy, "x"}); err == nil || !strings.Contains(err.Error(), "NAME=value") {
		t.Errorf("got %v", err)
	}
	if _, err := os.Stat("host.env"); err == nil {
		t.Error("host.env was written")
	}
}
