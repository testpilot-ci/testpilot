package main

import (
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

// release/sign.sh signs a release only when its files are what its tag
// builds, and only with the key in release/key.gpg. A small program stands
// in for Testpilot, throwaway keys for the release key, and a fake gh for
// GitHub. A person checks the release with the commands in help setup.
func TestSignRelease(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("release/sign.sh runs on Linux")
	}
	for _, tool := range []string{"gpg", "gpgv", "gpgconf", "git", "zip", "unzip", "sha256sum"} {
		if _, err := exec.LookPath(tool); err != nil {
			t.Skip("signing needs " + tool)
		}
	}
	here, _ := os.Getwd()
	dir := t.TempDir()
	sh := func(script string, env ...string) (string, error) {
		cmd := exec.Command("bash", "-c", "set -e\n"+script)
		cmd.Dir = dir
		cmd.Env = append(os.Environ(), append([]string{"LC_ALL=C", "GIT_CONFIG_GLOBAL=/dev/null", "GIT_CONFIG_NOSYSTEM=1", "PATH=" + filepath.Join(dir, "bin") + ":" + os.Getenv("PATH")}, env...)...)
		out, err := cmd.CombinedOutput()
		return string(out), err
	}
	t.Cleanup(func() { sh("GNUPGHOME=release-home gpgconf --kill all; GNUPGHOME=other-home gpgconf --kill all") })
	if out, err := sh(`
mkdir -m 700 release-home other-home
GNUPGHOME=release-home gpg --batch --passphrase '' --quick-gen-key 'Release Test' ed25519 sign 1d
GNUPGHOME=other-home gpg --batch --passphrase '' --quick-gen-key 'Other Test' ed25519 sign 1d
mkdir bin
printf '#!/bin/sh\ncase $2 in download) mkdir -p "$5"; cp "$FAKE_RELEASE"/* "$5" ;; upload) cp "$4" "$FAKE_RELEASE" ;; esac\n' > bin/gh
chmod +x bin/gh

mkdir src && cd src
mkdir release backends services deploy images
touch LICENSE NOTICE README.md backends/a services/a deploy/a images/a
cp "$HERE/go.mod" "$HERE"/release/*.sh .
mv *.sh release/
printf 'package main\n\nvar version = "dev"\n\nfunc main() { println(version) }\n' > main.go
GNUPGHOME=../release-home gpg --export > release/key.gpg
git init -q && git add -A && git -c user.name=t -c user.email=t@t commit -qm one && git tag v1.0.0

git archive v1.0.0 | (mkdir ../good && tar -x -C ../good) && ../good/release/build.sh v1.0.0
git archive v1.0.0 | (mkdir ../evil && tar -x -C ../evil) && echo 'func init() { version = "evil" }' >> ../evil/main.go && ../evil/release/build.sh v1.0.0
`, "HERE="+here); err != nil {
		t.Fatalf("%v\n%s", err, out)
	}

	// Each case makes its own copy of a release, and signs it.
	sign := func(name, key, prepare string) (string, error) {
		return sh(prepare+"\nsrc/release/sign.sh v1.0.0", "FAKE_RELEASE="+filepath.Join(dir, name), "GNUPGHOME="+filepath.Join(dir, key+"-home"))
	}
	refused := func(name, key, prepare, why string) {
		t.Helper()
		out, err := sign(name, key, prepare)
		if err == nil || !strings.Contains(out, why) || !strings.HasSuffix(out, ", nothing signed\n") {
			t.Errorf("%s: want %q, got %v\n%s", name, why, err, out)
		}
		if _, err := os.Stat(filepath.Join(dir, name, "checksums.txt.asc")); err == nil {
			t.Errorf("%s: a signature was uploaded", name)
		}
	}
	check := func(name string) (string, error) {
		return sh("cd "+name+" && cp ../src/release/key.gpg . && gpgv --keyring ./key.gpg checksums.txt.asc checksums.txt && sha256sum -c --ignore-missing checksums.txt", "GNUPGHOME="+t.TempDir())
	}

	if out, err := sign("signed", "release", "cp -r good/dist signed"); err != nil {
		t.Fatalf("a good release was not signed: %v\n%s", err, out)
	}
	if out, err := check("signed"); err != nil || !strings.Contains(out, `Good signature from "Release Test"`) {
		t.Errorf("a signed release does not check: %v\n%s", err, out)
	}
	refused("changed", "release", "cp -r good/dist changed && echo x >> changed/testpilot-darwin-arm64.tar.gz", "a file does not match checksums.txt")
	refused("rebuilt", "release", "cp -r evil/dist rebuilt", "testpilot-darwin-amd64.tar.gz differs from what v1.0.0 builds")
	refused("wrongkey", "other", "cp -r good/dist wrongkey", "does not have the secret key")
	refused("twokeys", "release", "cp -r good/dist twokeys && cp src/release/key.gpg key && trap 'mv key src/release/key.gpg' EXIT && GNUPGHOME=other-home gpg --export >> src/release/key.gpg", "release/key.gpg must hold one key")

	// A signature by any other key fails the check a person makes.
	if out, err := sh(`cp -r good/dist forged && GNUPGHOME=other-home gpg --armor --detach-sign forged/checksums.txt`); err != nil {
		t.Fatal(out)
	}
	if out, err := check("forged"); err == nil {
		t.Errorf("a signature by another key checks\n%s", out)
	}
}
