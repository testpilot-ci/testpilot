package main

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"
)

// fakePodman puts a podman on the path that writes down how it was called.
// info answers with FAKE_INFO, and run prints FAKE_SAYS. The firewall drops
// what it is sent, so a connection to the host waits until timeout gives up.
// Without it the connection is refused at once.
func fakePodman(t *testing.T, guarded bool) (bin, calls string) {
	bin = t.TempDir()
	calls = filepath.Join(bin, "calls")
	os.WriteFile(filepath.Join(bin, "podman"), []byte(`#!/usr/bin/env bash
echo "$*" >> "`+calls+`"
case $1 in
  info) echo "$FAKE_INFO" ;;
  image) echo sha256:0123 ;;
  run) printf '%s\n' "${FAKE_SAYS:-}" ;;
esac
`), 0o755)
	os.WriteFile(filepath.Join(bin, "ip"), []byte("#!/bin/sh\necho '192.0.2.1 via 10.0.0.1 dev eth0 src 10.0.0.2 uid 1'\n"), 0o755)
	ends := map[bool]string{true: "124", false: "1"}[guarded]
	os.WriteFile(filepath.Join(bin, "timeout"), []byte("#!/bin/sh\ncase \"$*\" in *' 10.0.0.2') exit "+ends+" ;; esac\nexit 2\n"), 0o755)
	return bin, calls
}

// podman.sh runs docker.sh with Podman, and refuses to run a job whose
// limits Podman cannot keep, or one that the firewall does not guard.
func TestPodmanBackend(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("podman.sh is for Linux")
	}
	all := "v2 systemd [cpuset cpu io memory pids]"
	run := func(guarded bool, env []string, args ...string) (string, string, int) {
		bin, calls := fakePodman(t, guarded)
		cmd := exec.Command("bash", append([]string{"backends/podman.sh"}, args...)...)
		cmd.Env = append(append(os.Environ(), "PATH="+bin+string(os.PathListSeparator)+os.Getenv("PATH"), "XDG_RUNTIME_DIR="+t.TempDir(),
			"IMAGE=testpilot/runner-linux", "POOL=linux", "TESTPILOT_NAME=srv-a.linux-0-abc", "TESTPILOT_SLOT=0", "TESTPILOT_KEY=k",
			"CPUS=1", "MEMORY_MB=512", "FAKE_INFO="+all, "FAKE_SAYS=Job test completed with result: Succeeded"), env...)
		out, _ := cmd.CombinedOutput()
		got, _ := os.ReadFile(calls)
		return string(out), string(got), cmd.ProcessState.ExitCode()
	}

	// A job gets a network of its own, and the limits.
	out, calls, rc := run(true, nil)
	if rc != 0 || !strings.Contains(calls, "run --name srv-a.linux-0-abc --label testpilot.pool=linux") ||
		!strings.Contains(calls, " --network pasta --init --memory 512m --pids-limit 8192 --log-driver none --cpuset-cpus ") {
		t.Errorf("a job ended with %d and said %q, after\n%s", rc, out, calls)
	}
	if _, calls, _ := run(true, []string{"NETWORK=testpilot"}); !strings.Contains(calls, " --network testpilot ") {
		t.Errorf("NETWORK was not kept, in\n%s", calls)
	}

	// A failed job is kept as docker.sh keeps it, in the words Podman takes.
	_, calls, rc = run(true, []string{"FAKE_SAYS=Job test completed with result: Failed", "KEEP_FAILED=1"})
	if rc != 0 || !strings.Contains(calls, "\ncommit -q --change LABEL testpilot.pool=linux") ||
		!strings.Contains(calls, "\nimages --filter label=testpilot.pool=linux --filter reference=testpilot/kept --format {{.Repository}}:{{.Tag}}\n") {
		t.Errorf("a failed job ended with %d, after\n%s", rc, calls)
	}

	// Limits that Podman cannot keep stop the job before it starts, and
	// testpilot try takes that for a machine that never ran.
	says := "podman.sh needs cgroup v2, lingering for "
	for _, info := range []string{"v2 systemd [cpu io memory pids]", "v2 systemd [cpuset cpu io pids]", "v2 cgroupfs [cpuset cpu io memory pids]", "v1 systemd [cpuset cpu io memory pids]", ""} {
		for _, args := range [][]string{nil, {"try", "true"}} {
			out, calls, rc := run(true, []string{"FAKE_INFO=" + info}, args...)
			if want := map[bool]int{true: 1, false: 125}[args == nil]; rc != want || !strings.Contains(out, says) || strings.Contains(calls, "run ") {
				t.Errorf("with %q, %v ended with %d and said %q, after\n%s", info, args, rc, out, calls)
			}
		}
	}

	// Nor does a job start where the firewall is not loaded, unless the
	// host guards its network otherwise. testpilot try runs a person's own
	// command, and does not look.
	out, calls, rc = run(false, nil)
	if rc != 1 || !strings.Contains(out, "the firewall of deploy/testpilot.nft is not loaded for ") || strings.Contains(calls, "run ") {
		t.Errorf("without the firewall a job ended with %d and said %q, after\n%s", rc, out, calls)
	}
	if out, _, rc := run(false, []string{"FIREWALL=own"}); rc != 0 {
		t.Errorf("with FIREWALL=own a job ended with %d and said %q", rc, out)
	}
	if out, _, rc := run(false, nil, "try", "true"); rc != 0 {
		t.Errorf("testpilot try ended with %d and said %q", rc, out)
	}
}

// With a real Podman, set TESTPILOT_PODMAN=yes to try podman.sh. The user
// needs what testpilot help setup asks for, but the firewall, as the test
// sets FIREWALL=own. It builds a small image from busybox.
func TestPodmanReal(t *testing.T) {
	if os.Getenv("TESTPILOT_PODMAN") == "" {
		t.Skip("set TESTPILOT_PODMAN=yes to try a real Podman")
	}
	// Not in /tmp, which may not be the folder that Podman sees there.
	dir, err := os.MkdirTemp(".", "podman-test-")
	if err != nil {
		t.Fatal(err)
	}
	defer os.RemoveAll(dir)
	os.WriteFile(filepath.Join(dir, "Containerfile"), []byte("FROM docker.io/library/busybox\nENTRYPOINT [\"echo\", \"Job test completed with result: Failed\"]\n"), 0o644)
	image := fmt.Sprintf("testpilot-test/podman-%d", time.Now().UnixNano())
	if out, err := exec.Command("podman", "build", "-q", "-t", image, dir).CombinedOutput(); err != nil {
		t.Fatalf("podman build gave %s, %v", out, err)
	}
	name := strings.ReplaceAll(image[len("testpilot-test/"):], "-", ".")
	kept := "testpilot/kept:" + name
	defer exec.Command("podman", "rmi", "-f", image, kept).Run()
	backend := func(args ...string) (string, int) {
		cmd := exec.Command("bash", append([]string{"backends/podman.sh"}, args...)...)
		cmd.Env = append(os.Environ(), "IMAGE="+image, "POOL=podman-test", "TESTPILOT_NAME="+name, "TESTPILOT_SLOT=0", "TESTPILOT_KEY=k",
			"CPUS=1", "MEMORY_MB=256", "FIREWALL=own", "KEEP_FAILED=1")
		out, _ := cmd.CombinedOutput()
		return string(out), cmd.ProcessState.ExitCode()
	}

	out, rc := backend("try", "cat /sys/fs/cgroup/memory.max /sys/fs/cgroup/pids.max; nproc; exit 7")
	if rc != 7 || !strings.Contains(out, "268435456\n8192\n1\n") {
		t.Errorf("testpilot try ended with %d and said %q", rc, out)
	}
	out, rc = backend()
	if rc != 0 || !strings.Contains(out, "::testpilot:: KEPT=yes") {
		t.Errorf("a failed job ended with %d and said %q", rc, out)
	}
	if err := exec.Command("podman", "image", "exists", kept).Run(); err != nil {
		t.Errorf("the failed job was not kept, %v", err)
	}
	if left, _ := exec.Command("podman", "ps", "-a", "-q", "--filter", "name="+name).Output(); len(left) > 0 {
		t.Errorf("containers were left, %s", left)
	}
}
