package main

import (
	"bytes"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

// Run with PRETEND_SIGN set, the test binary signs the programs it is given
// as signPE and signMachO do.
func TestMain(m *testing.M) {
	if os.Getenv("PRETEND_SIGN") != "" {
		for _, f := range os.Args[1:] {
			b, err := os.ReadFile(f)
			if err != nil {
				panic(err)
			}
			sign := signPE
			if bytes.HasPrefix(b, []byte{0xcf, 0xfa, 0xed, 0xfe}) {
				sign = signMachO
			}
			if err := os.WriteFile(f, sign(b), 0o755); err != nil {
				panic(err)
			}
		}
		os.Exit(0)
	}
	os.Exit(m.Run())
}

// release/check.sh proves a release that the release workflow made from its
// tag, and refuses any other. A small program stands in for Testpilot,
// throwaway keys for the release key, a fake gh for GitHub, and the pretend
// signers for Microsoft's and Apple's. Each release is published as the
// workflow does it, with release/repack.sh.
func TestCheckRelease(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("release/check.sh runs on Linux and macOS")
	}
	for _, tool := range []string{"gpg", "gpgv", "gpgconf", "git", "zip", "unzip", "sha256sum"} {
		if _, err := exec.LookPath(tool); err != nil {
			t.Skip("checking needs " + tool)
		}
	}
	here, _ := os.Getwd()
	me, _ := os.Executable()
	dir := t.TempDir()
	sh := func(script string, env ...string) (string, error) {
		cmd := exec.Command("bash", "-c", "set -e\n"+script)
		cmd.Dir = dir
		cmd.Env = append(os.Environ(), append([]string{"LC_ALL=C", "GIT_CONFIG_GLOBAL=/dev/null", "GIT_CONFIG_NOSYSTEM=1", "GNUPGHOME=" + filepath.Join(dir, "check-home"), "PATH=" + filepath.Join(dir, "bin") + ":" + os.Getenv("PATH")}, env...)...)
		out, err := cmd.CombinedOutput()
		return string(out), err
	}
	t.Cleanup(func() { sh("for h in release-home other-home check-home; do GNUPGHOME=$h gpgconf --kill all; done") })
	if out, err := sh(`
mkdir -m 700 release-home other-home check-home
GNUPGHOME=release-home gpg --batch --passphrase '' --quick-gen-key 'Release Test' ed25519 sign 1d
GNUPGHOME=other-home gpg --batch --passphrase '' --quick-gen-key 'Other Test' ed25519 sign 1d
mkdir bin
printf '#!/bin/sh\n[ "$2" = download ] && mkdir -p "$5" && cp "$FAKE_RELEASE"/* "$5"\n' > bin/gh
printf '#!/bin/sh\nPRETEND_SIGN=1 exec "$ME" "$@"\n' > bin/sign
chmod +x bin/*

mkdir src && cd src
mkdir release backends services deploy images
touch LICENSE NOTICE README.md backends/a services/a deploy/a images/a
cp "$HERE/../go.mod" .
cp "$HERE"/*.sh "$HERE/unsign.go" release/
printf 'package main\n\nvar version = "dev"\n\nfunc main() { println(version) }\n' > main.go
GNUPGHOME=../release-home gpg --export > release/key.gpg
git init -q && git add -A && git -c user.name=t -c user.email=t@t commit -qm one && git tag v1.0.0

git archive v1.0.0 | (mkdir ../good && tar -x -C ../good) && ../good/release/build.sh v1.0.0
git archive v1.0.0 | (mkdir ../evil && tar -x -C ../evil) && echo 'func init() { version = "evil" }' >> ../evil/main.go && ../evil/release/build.sh v1.0.0
`, "HERE="+here); err != nil {
		t.Fatalf("%v\n%s", err, out)
	}

	// publish makes the release name as the workflow would from good's
	// build, but for the Windows programs, taken from the build in windows,
	// and signs its checksums.txt with key.
	publish := func(name, windows, key string) {
		t.Helper()
		if out, err := sh(`
mkdir $NAME $NAME.signed && cp good/dist/* $NAME
for a in amd64 arm64; do
  unzip -q $WINDOWS/dist/testpilot-windows-$a.zip testpilot-windows-$a/testpilot.exe -d $NAME.signed
  tar -xzf good/dist/testpilot-darwin-$a.tar.gz -C $NAME.signed testpilot-darwin-$a/testpilot
done
sign $NAME.signed/*/testpilot*
src/release/repack.sh $NAME.signed $NAME
GNUPGHOME=$KEY-home gpg --armor --detach-sign $NAME/checksums.txt`, "ME="+me, "NAME="+name, "WINDOWS="+windows, "KEY="+key); err != nil {
			t.Fatalf("%v\n%s", err, out)
		}
	}
	check := func(name, prepare string) (string, error) {
		return sh(prepare+"\nsrc/release/check.sh v1.0.0", "FAKE_RELEASE="+filepath.Join(dir, name))
	}
	refused := func(name, prepare, why string) {
		t.Helper()
		out, err := check(name, prepare)
		if err == nil || !strings.Contains(out, why) || !strings.HasSuffix(out, ", so v1.0.0 is not proven\n") {
			t.Errorf("%s: want %q, got %v\n%s", name, why, err, out)
		}
	}

	publish("published", "good", "release")
	if out, err := check("published", ""); err != nil || !strings.Contains(out, `Good signature from "Release Test"`) || !strings.Contains(out, "Windows: testpilot.exe is the build with an Authenticode signature added") {
		t.Errorf("a release made by the workflow does not check: %v\n%s", err, out)
	}
	refused("readme", `cp -r published readme && (cd readme
tar -xzf testpilot-linux-amd64.tar.gz && echo x >> testpilot-linux-amd64/README.md && tar -czf testpilot-linux-amd64.tar.gz testpilot-linux-amd64 && rm -r testpilot-linux-amd64
sha256sum *.tar.gz *.zip > checksums.txt && rm checksums.txt.asc && GNUPGHOME=../release-home gpg --armor --detach-sign checksums.txt)`, "testpilot-linux-amd64.tar.gz differs from what v1.0.0 builds")
	refused("published", "echo x >> published/testpilot-linux-arm64.tar.gz", "a file does not match checksums.txt")

	publish("forged", "good", "other")
	refused("forged", "", "checksums.txt.asc is not a good signature by release/key.gpg")

	publish("rebuilt", "evil", "release")
	refused("rebuilt", "", "testpilot-windows-amd64.zip holds a program that is not what v1.0.0 builds")

	refused("unsigned", "cp -r good/dist unsigned && GNUPGHOME=release-home gpg --armor --detach-sign unsigned/checksums.txt", "testpilot-darwin-amd64.tar.gz holds a program that is not what v1.0.0 builds")
}
