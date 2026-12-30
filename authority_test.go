package main

import (
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/rsa"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/base64"
	"encoding/pem"
	"math/big"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"
)

// ownServer is a server whose certificate no public authority knows, and
// the file that SERVICE_CA would name for it.
func ownServer(t *testing.T) (*httptest.Server, string) {
	t.Helper()
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Write([]byte("hello " + r.Header.Get("X-Token")))
	}))
	t.Cleanup(srv.Close)
	file := filepath.Join(t.TempDir(), "authority.pem")
	os.WriteFile(file, pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: srv.Certificate().Raw}), 0o644)
	return srv, file
}

// SERVICE_CA's file holds certificates in PEM and nothing else, and what is
// wrong with it is said.
func TestAuthorityFile(t *testing.T) {
	_, good := ownServer(t)
	a, err := readAuthority(good)
	if err != nil || !strings.HasPrefix(a.word, " ca=MII") || strings.ContainsAny(a.word[1:], " \n") {
		t.Fatalf("a good file gave %v, %v", a, err)
	}
	key, _ := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	old := &x509.Certificate{SerialNumber: big.NewInt(1), Subject: pkix.Name{CommonName: "Old Authority"}, NotBefore: time.Now().Add(-48 * time.Hour), NotAfter: time.Now().Add(-24 * time.Hour), IsCA: true, BasicConstraintsValid: true}
	der, _ := x509.CreateCertificate(rand.Reader, old, old, &key.PublicKey, key)
	pkcs, _ := x509.MarshalPKCS8PrivateKey(key)
	cert, _ := os.ReadFile(good)
	dir := t.TempDir()
	for name, c := range map[string]struct{ text, want string }{
		"empty":   {"", "holds no certificate in PEM"},
		"words":   {"trust me", "holds more than certificates in PEM"},
		"after":   {string(cert) + "and more", "holds more than certificates in PEM"},
		"key":     {string(cert) + string(pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: pkcs})), "holds a private key, and only certificates belong in it"},
		"broken":  {"-----BEGIN CERTIFICATE-----\nAAAA\n-----END CERTIFICATE-----\n", "cannot be read"},
		"ended":   {string(pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der})), "its certificate of Old Authority ended on"},
		"too big": {strings.Repeat(string(cert), 40), "SERVICE_CA may hold 16 KB at most"},
	} {
		file := filepath.Join(dir, name)
		os.WriteFile(file, []byte(c.text), 0o644)
		if _, err := readAuthority(file); err == nil || !strings.Contains(err.Error(), c.want) {
			t.Errorf("%s gave %v, want %q", name, err, c.want)
		}
	}
	// The settings name the file and what is wrong with it.
	_, _, err = load(map[string]string{"SERVICE": "none", "POOL": "p", "LOG_DIR": "off", "SERVICE_CA": filepath.Join(dir, "words")})
	if err == nil || !strings.Contains(err.Error(), "SERVICE_CA names "+filepath.Join(dir, "words")+", which cannot be used (it holds more than certificates in PEM") {
		t.Errorf("the settings gave %v", err)
	}
}

// SERVICE_CA takes a company's real chain, a root and three intermediates
// with three more roots of a bundle, all of 4096 bits, and refuses a file
// past 16 KB.
func TestAuthorityRoom(t *testing.T) {
	key, err := rsa.GenerateKey(rand.Reader, 4096)
	if err != nil {
		t.Fatal(err)
	}
	var chain []byte
	for i, name := range []string{"Acme Root CA 2026", "Acme Issuing CA 1", "Acme Issuing CA 2", "Acme Server CA", "Acme Old Root CA", "Acme Partner Root CA", "Acme Lab Root CA"} {
		c := &x509.Certificate{SerialNumber: big.NewInt(int64(i + 1)), Subject: pkix.Name{CommonName: name, Organization: []string{"Acme Corporation"}, OrganizationalUnit: []string{"Information Security"}, Country: []string{"US"}},
			NotBefore: time.Now().Add(-time.Hour), NotAfter: time.Now().Add(10 * 365 * 24 * time.Hour), IsCA: true, BasicConstraintsValid: true, KeyUsage: x509.KeyUsageCertSign | x509.KeyUsageCRLSign}
		der, err := x509.CreateCertificate(rand.Reader, c, c, &key.PublicKey, key)
		if err != nil {
			t.Fatal(err)
		}
		chain = append(chain, pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der})...)
	}
	dir := t.TempDir()
	file := filepath.Join(dir, "chain.pem")
	os.WriteFile(file, chain, 0o644)
	if a, err := readAuthority(file); err != nil || strings.Count(a.word, ",") != 6 {
		t.Errorf("a chain of seven in %d bytes gave %v", len(chain), err)
	}
	big := filepath.Join(dir, "big.pem")
	os.WriteFile(big, append(chain, chain...), 0o644)
	_, _, err = load(map[string]string{"SERVICE": "none", "POOL": "p", "LOG_DIR": "off", "SERVICE_CA": big})
	if err == nil || !strings.Contains(err.Error(), "SERVICE_CA may hold 16 KB at most") || strings.Contains(err.Error(), "cannot be used") {
		t.Errorf("a file past 16 KB gave %v", err)
	}
}

// With SERVICE_CA, Testpilot's own requests to a GitHub Enterprise Server
// are checked by the authority, a service script is told the file's whole
// path, and each machine's line ends with the certificates. Without it
// nothing changes, and a try or an open, which have no line, get none.
func TestAuthorityIsHandedOn(t *testing.T) {
	srv, file := ownServer(t)
	if _, err := (&http.Client{}).Get(srv.URL); err == nil {
		t.Fatal("the server's certificate is trusted without the authority")
	}
	e := env{vars: map[string]string{"SERVICE_CA": file, "POOL": "p", "LOG_DIR": "off", "GITHUB_SCOPE": "o", "GITHUB_APP_ID": "1", "GITHUB_INSTALLATION_ID": "2", "GITHUB_URL": srv.URL}}
	cfg := e.config()
	gh := e.github()
	res, err := gh.HTTP.Get(srv.URL)
	if err != nil {
		t.Fatalf("GitHub's client did not trust the authority, %v", err)
	}
	res.Body.Close()
	a, _ := readAuthority(file)
	if cfg.Trusts != a.word || cfg.Trusts != " ca="+base64.StdEncoding.EncodeToString(srv.Certificate().Raw) {
		t.Errorf("the machines' word is %q", cfg.Trusts)
	}
	if env := backendEnv(cfg, "n", "one job key", 0); !strings.Contains(strings.Join(env, "\n"), "TESTPILOT_KEY=one job key"+a.word+"\n") {
		t.Error("a machine's line does not end with the authority")
	}
	if env := strings.Join(backendEnv(cfg, "n", "", 0), "\n"); !strings.Contains(env, "TESTPILOT_KEY=\n") || strings.Contains(env, "SERVICE_CA") {
		t.Error("a try has a line, or a backend sees the setting")
	}
	e = env{vars: map[string]string{"POOL": "p", "LOG_DIR": "off"}}
	if cfg := e.config(); cfg.Trusts != "" || !strings.Contains(strings.Join(backendEnv(cfg, "n", "k", 0), "\n"), "TESTPILOT_KEY=k\n") {
		t.Error("without the setting a machine's line changed")
	}
	if runtime.GOOS == "windows" {
		return
	}
	// A script that is started in another folder finds the file.
	t.Chdir(filepath.Dir(file))
	path := writeScript(t, `echo "$SERVICE_CA"`, "")
	_, svc, err := load(map[string]string{"SERVICE": path, "BACKEND": path, "LABELS": "l", "POOL": "p", "LOG_DIR": "off", "SERVICE_CA": filepath.Base(file)})
	if err != nil {
		t.Fatal(err)
	}
	real, _ := filepath.EvalSymlinks(file)
	if got, err := svc.(*script).run(t.Context(), "check"); err != nil || (got != file && got != real) {
		t.Errorf("the script was told %q, %v", got, err)
	}
}

// The service scripts' requests are checked by the authority and by the
// public ones, and fail without it, as no checking is turned off. Setup
// prints the setting with the file's whole path, for host.env.
func TestServiceScriptsCheckByTheAuthority(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("lib.sh needs bash, and lib.ps1 does the same on Windows")
	}
	srv, file := ownServer(t)
	lib, _ := filepath.Abs("services/lib.sh")
	run := func(does string, env ...string) (string, error) {
		cmd := exec.Command("bash", "-c", `set -euo pipefail; header="X-Token: t0k"; . "$0"; `+does, lib)
		cmd.Dir = filepath.Dir(file)
		cmd.Env = append(os.Environ(), env...)
		out, err := cmd.CombinedOutput()
		return string(out), err
	}
	if out, err := run(`call "`+srv.URL+`"`, "SERVICE_CA="+filepath.Base(file)); err != nil || out != "hello t0k" {
		t.Errorf("with the authority the call gave %q, %v", out, err)
	}
	if out, err := run(`call "` + srv.URL + `"`); err == nil || !strings.Contains(out, "certificate") {
		t.Errorf("without the authority the call gave %q, %v", out, err)
	}
	// The public ones stay trusted beside it, and the file that holds both
	// is gone when the script ends.
	out, err := run(`grep -c BEGIN "$trusts"; echo "$trusts"`, "SERVICE_CA="+file, "CURL_CA_BUNDLE="+file)
	count, made, _ := strings.Cut(strings.TrimSpace(out), "\n")
	if _, gone := os.Stat(made); err != nil || count != "2" || made == "" || gone == nil {
		t.Errorf("the file of both held %q, %v, and is still there: %v", out, err, gone == nil)
	}
	if out, err := run(`:`, "SERVICE_CA=/nowhere/ca.pem"); err == nil || !strings.Contains(out, "SERVICE_CA names /nowhere/ca.pem, which cannot be read") {
		t.Errorf("a file that is not there gave %q, %v", out, err)
	}
	real, _ := filepath.EvalSymlinks(file)
	if out, _ := run(`setup_done Said A=1 2>/dev/null`, "SERVICE_CA="+filepath.Base(file)); out != "A=1\nSERVICE_CA="+file+"\n" && out != "A=1\nSERVICE_CA="+real+"\n" {
		t.Errorf("setup printed %q", out)
	}
	if out, _ := run(`setup_done Said A=1 2>/dev/null`); out != "A=1\n" {
		t.Errorf("setup without it printed %q", out)
	}
}
