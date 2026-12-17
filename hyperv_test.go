package main

import (
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"
)

// fakeHyperV is Hyper-V as far as hyperv.ps1 uses it, in PowerShell. Each
// machine is a file of its own, so that it outlives the backend that made it.
// A disk is a file that names its parent.
const fakeHyperV = `
function vms { Join-Path $env:HV vm }
function save($v) { $v | ConvertTo-Json -Compress | Set-Content (Join-Path (vms) $v.Name) }
function said($s) { Add-Content (Join-Path $env:HV said) $s }
function Get-VM {
  [CmdletBinding()] param([Parameter(Position = 0)] $Name)
  $all = Get-ChildItem (vms) -File | ForEach-Object { Get-Content $_.FullName -Raw | ConvertFrom-Json }
  if (-not $Name) { return $all }
  $v = $all | Where-Object Name -eq $Name
  if (-not $v) { Write-Error "Hyper-V was unable to find a virtual machine with name $Name" }
  $v
}
function New-VHD {
  [CmdletBinding()] param($Path, $ParentPath, [switch] $Differencing)
  if (-not (Test-Path $ParentPath)) { throw "there is no disk $ParentPath" }
  if (Test-Path $Path) { throw "the file $Path exists" }
  Set-Content $Path "on $ParentPath"
  said "disk $(Split-Path -Leaf $Path) on $(Split-Path -Leaf $ParentPath)"
}
function New-VM {
  [CmdletBinding()] param($Name, $Generation, $VHDPath, $SwitchName, $MemoryStartupBytes)
  if (Test-Path (Join-Path (vms) $Name)) { throw "the machine $Name exists" }
  save ([pscustomobject]@{ Name = $Name; State = 'Off'; Notes = ''; Disk = $VHDPath })
  said "new $Name with $($MemoryStartupBytes / 1MB) MB"
}
function Set-VM {
  [CmdletBinding()] param($Name, $ProcessorCount, $AutomaticCheckpointsEnabled, $Notes)
  $v = Get-VM $Name
  $v.Notes = $Notes
  save $v
  said "set $Name to $ProcessorCount cores"
}
function Set-VMFirmware { [CmdletBinding()] param($VMName, $EnableSecureBoot) }
function Get-NetIPAddress { $env:HOSTIPS -split ' ' | ForEach-Object { [pscustomobject]@{ IPAddress = $_ } } }
function Add-VMNetworkAdapterExtendedAcl {
  [CmdletBinding()] param($VMName, $Action, $Direction, $RemoteIPAddress, $LocalPort, $RemotePort, $Protocol, $Weight, $Stateful, $IdleSessionTimeout)
  $null = Get-VM $VMName
  said "acl $Weight $Action $Direction $(if ($RemoteIPAddress) { $RemoteIPAddress } else { 'any' }) $Protocol $LocalPort $RemotePort $(if ($Stateful) { 'stateful' })".Trim()
}
function Start-VM {
  [CmdletBinding()] param($Name)
  said "start $Name"
  $v = Get-VM $Name
  $v.State = if ($env:DIES) { 'Off' } else { 'Running' }
  save $v
}
function Get-VMNetworkAdapter {
  [CmdletBinding()] param($VMName)
  if ((Get-VM $VMName).State -eq 'Running') { [pscustomobject]@{ IPAddresses = 'fe80::1', '127.0.0.1' } }
}
function Stop-VM {
  [CmdletBinding()] param([Parameter(Position = 0)] $VM, $Name, [switch] $TurnOff, [switch] $Force)
  $v = Get-VM $(if ($VM) { $VM.Name } else { $Name })
  if ($v) { $v.State = 'Off'; save $v }
}
function Remove-VM {
  [CmdletBinding()] param([Parameter(Position = 0)] $VM, $Name, [switch] $Force)
  $v = Get-VM $(if ($VM) { $VM.Name } else { $Name })
  if (-not $v) { return }
  if ($v.State -ne 'Off') { throw "the machine $($v.Name) is running" }
  Remove-Item (Join-Path (vms) $v.Name)
  said "removed $($v.Name)"
}
`

// fakeGuest is ssh to a guest. A probe reads its standard input, as ssh
// would. The runner prints the configuration
// it got and how its job went, and any other command runs here.
const fakeGuest = `#!/usr/bin/env bash
while [ $# -gt 0 ]; do case $1 in -t) t=yes ;; *@*) shift; break ;; esac; shift; done
case "$*" in
  'exit 0') cat > /dev/null ;;
  sync) ;;
  '') [ -n "$t" ] && echo "a shell" ;;
  start-runner) read -r key; echo "the runner got $key"
    [ -z "$LONG" ] || { head -c "$LONG" /dev/zero | tr '\0' a; echo; }
    echo "Job test completed with result: ${RESULT:-Succeeded}" ;;
  say\ *) echo "$*" ;;
  *) exec bash -c "$*" ;;
esac
`

type hyperv struct {
	t                    *testing.T
	dir, ps, image, kept string
}

func newHyperV(t *testing.T) *hyperv {
	if runtime.GOOS == "windows" {
		t.Skip("the fake guest needs bash")
	}
	ps, err := exec.LookPath("pwsh")
	if err != nil {
		t.Skip("there is no PowerShell")
	}
	dir := t.TempDir()
	for _, d := range []string{"vm", "temp", "bin", "home"} {
		os.Mkdir(filepath.Join(dir, d), 0o700)
	}
	backend, _ := filepath.Abs("backends/hyperv.ps1")
	os.WriteFile(filepath.Join(dir, "fake.ps1"), []byte(fakeHyperV+"\n& '"+backend+"' @args\nexit $LASTEXITCODE\n"), 0o600)
	os.WriteFile(filepath.Join(dir, "bin", "ssh"), []byte(fakeGuest), 0o755)
	h := &hyperv{t: t, dir: dir, ps: ps, image: filepath.Join(dir, "image.vhdx"), kept: filepath.Join(dir, "logs", "kept", "linux")}
	os.WriteFile(h.image, []byte("an image"), 0o600)
	return h
}

// cmd is hyperv.ps1, to be run.
func (h *hyperv) cmd(env []string, args ...string) *exec.Cmd {
	cmd := exec.Command(h.ps, append([]string{"-NoProfile", "-NonInteractive", "-File", filepath.Join(h.dir, "fake.ps1")}, args...)...)
	cmd.Dir = h.dir
	cmd.Env = append(append(os.Environ(), "PATH="+filepath.Join(h.dir, "bin")+string(os.PathListSeparator)+os.Getenv("PATH"),
		"HV="+h.dir, "TEMP="+filepath.Join(h.dir, "temp"), "HOME="+filepath.Join(h.dir, "home"), "IMAGE="+h.image,
		"SSH_KEY=key", "HOSTIPS=127.0.0.1 ::1 192.168.77.1 fe80::1%12 203.0.113.7", "POOL=linux", "TESTPILOT_SLOT=0", "TESTPILOT_KEY=k", "CPUS=2", "MEMORY_MB=1024"), env...)
	return cmd
}

// run runs hyperv.ps1, and returns what it printed and its exit status.
func (h *hyperv) run(env []string, stdin string, args ...string) (string, int) {
	cmd := h.cmd(env, args...)
	cmd.Stdin = strings.NewReader(stdin)
	out, _ := cmd.CombinedOutput()
	return string(out), cmd.ProcessState.ExitCode()
}

// machine leaves a machine as if a backend had made it.
func (h *hyperv) machine(name, notes string) {
	b, _ := json.Marshal(map[string]string{"Name": name, "State": "Running", "Notes": notes})
	os.WriteFile(filepath.Join(h.dir, "vm", name), b, 0o600)
	os.WriteFile(filepath.Join(h.dir, "temp", name+".vhdx"), nil, 0o600)
}

// there lists the machines and disks there are.
func (h *hyperv) there() string {
	var found []string
	for _, d := range []string{"vm", "temp"} {
		names, _ := os.ReadDir(filepath.Join(h.dir, d))
		for _, n := range names {
			found = append(found, n.Name())
		}
	}
	slices.Sort(found)
	return strings.Join(found, " ")
}

// said returns what Hyper-V was asked to do, and forgets it.
func (h *hyperv) said() string {
	path := filepath.Join(h.dir, "said")
	b, _ := os.ReadFile(path)
	os.Remove(path)
	return strings.TrimSpace(string(b))
}

// sorted sorts words.
func sorted(s string) string {
	words := strings.Fields(s)
	slices.Sort(words)
	return strings.Join(words, " ")
}

// hypervMarks returns the mark of a process that runs, of one that is gone,
// and of one that runs but began at another time, as a number that was used
// again would.
func hypervMarks(t *testing.T, ps string) (live, dead, again string) {
	sleep := exec.Command("sleep", "30")
	if err := sleep.Start(); err != nil {
		t.Fatal(err)
	}
	pid := strconv.Itoa(os.Getpid())
	out, err := exec.Command(ps, "-NoProfile", "-Command", "(Get-Process -Id "+pid+").StartTime.ToUniversalTime().Ticks; (Get-Process -Id "+strconv.Itoa(sleep.Process.Pid)+").StartTime.ToUniversalTime().Ticks").Output()
	sleep.Process.Kill()
	sleep.Wait()
	ticks := strings.Fields(string(out))
	if err != nil || len(ticks) != 2 {
		t.Fatalf("no marks, %q, %v", out, err)
	}
	return "testpilot " + pid + " " + ticks[0], "testpilot " + strconv.Itoa(sleep.Process.Pid) + " " + ticks[1], "testpilot " + pid + " 1"
}

// When a pool starts, hyperv.ps1 removes the machines of any slot of the
// pool whose backend is gone, and says so. It removes no other, and none
// at all when the pool is not starting, but for the slot's own, as before.
func TestHypervSweep(t *testing.T) {
	h := newHyperV(t)
	live, dead, again := hypervMarks(t, h.ps)
	h.machine("srv-a.linux-0-left00", "")       // the slot's own, which goes in any case
	h.machine("srv-a.linux-7-left07", dead)     // from when SIZE was larger
	h.machine("srv-a.linux-6-again6", again)    // its process's number was used again
	h.machine("srv-a.linux-1-alive1", live)     // a slot that runs
	h.machine("srv-a.linux-5-nomark", "")       // made before machines were marked
	h.machine("srv-a.linux-vm-0-other", dead)   // another pool's
	h.machine("srv-a.linux-0-0-other", dead)    // another pool's
	h.machine("try-srv-a.linux-2-atry00", dead) // testpilot try's
	h.machine("a-persons-own", dead)
	stay := "a-persons-own a-persons-own.vhdx srv-a.linux-0-0-other srv-a.linux-0-0-other.vhdx srv-a.linux-1-alive1 srv-a.linux-1-alive1.vhdx " +
		"srv-a.linux-5-nomark srv-a.linux-5-nomark.vhdx srv-a.linux-vm-0-other srv-a.linux-vm-0-other.vhdx try-srv-a.linux-2-atry00 try-srv-a.linux-2-atry00.vhdx"

	out, code := h.run([]string{"TESTPILOT_NAME=srv-a.linux-0-new000", "GUEST_CMD=start-runner"}, "")
	if code != 0 || strings.Contains(out, "removed") || h.there() != sorted(stay+" srv-a.linux-6-again6 srv-a.linux-6-again6.vhdx srv-a.linux-7-left07 srv-a.linux-7-left07.vhdx") {
		t.Errorf("a pool that was not starting gave %d, %s\nand left %s", code, out, h.there())
	}
	out, code = h.run([]string{"TESTPILOT_NAME=srv-a.linux-0-new001", "TESTPILOT_SWEEP=yes"}, "")
	if code != 0 || strings.Count(out, "removed") != 2 || !strings.Contains(out, "removed the machine srv-a.linux-7-left07, which an earlier run of this pool left behind") || !strings.Contains(out, "srv-a.linux-6-again6") {
		t.Errorf("the pool gave %d and said %s", code, out)
	}
	if got := h.there(); got != stay {
		t.Errorf("after the pool started there are\n%s, want\n%s", got, stay)
	}
	if out, _ := h.run([]string{"TESTPILOT_NAME=srv-a.linux-0-new002", "TESTPILOT_SWEEP=yes"}, ""); strings.Contains(out, "removed") {
		t.Errorf("with nothing left the pool said %s", out)
	}
}

// A machine that stops while it boots fails the backend at once, rather than
// when BOOT_TIMEOUT comes, and is removed.
func TestHypervDiesBooting(t *testing.T) {
	h := newHyperV(t)
	out, code := h.run([]string{"TESTPILOT_NAME=srv-a.linux-0-dies00", "DIES=yes"}, "")
	if code != 1 || !strings.Contains(out, "the VM exited while booting") || h.there() != "" {
		t.Errorf("it gave %d and said %s\nand left %q", code, out, h.there())
	}
}

// testpilot try runs a line in a new machine, with the backend's standard
// input, and exits as the line does. A failure before the line runs exits
// with 125. The machine has a name no pool takes for its own, and a try
// removes those that earlier ones left when they were killed.
func TestHypervTry(t *testing.T) {
	h := newHyperV(t)
	_, dead, _ := hypervMarks(t, h.ps)
	live, _, _ := hypervMarks(t, h.ps)
	h.machine("try-srv-a.linux-4-left00", dead)
	h.machine("try-srv-a.linux-4-alive0", live)
	h.machine("open-a1b2c3-srv-a.linux-0-kept00", dead)
	h.machine("open-a1b2c3-srv-a.linux-vm-0-kept00", dead) // another pool's
	h.machine("srv-a.linux-4-slot04", dead)                // a slot's, which only its pool removes
	before := h.there()
	name := "TESTPILOT_NAME=srv-a.linux-4-try000"
	out, code := h.run([]string{name}, "what was sent\n", "try", `cd && read -r line && echo "$line and \"a  quote\"" && exit 7`)
	if code != 7 || !strings.Contains(out, `what was sent and "a  quote"`) {
		t.Errorf("try gave %d and %s", code, out)
	}
	if !strings.Contains(out, "removed the machine try-srv-a.linux-4-left00, which an earlier testpilot try or open left behind") ||
		!strings.Contains(out, "removed the machine open-a1b2c3-srv-a.linux-0-kept00,") || strings.Count(out, "removed the machine") != 2 {
		t.Errorf("try said %s", out)
	}
	if got, want := h.there(), sorted(strings.NewReplacer("try-srv-a.linux-4-left00.vhdx", "", "try-srv-a.linux-4-left00", "", "open-a1b2c3-srv-a.linux-0-kept00.vhdx", "", "open-a1b2c3-srv-a.linux-0-kept00 ", " ").Replace(before)); got != want {
		t.Errorf("after try there are\n%s, want\n%s", got, want)
	}
	if said := h.said(); !strings.Contains(said, "new try-srv-a.linux-4-try000 with 1024 MB") || !strings.Contains(said, "set try-srv-a.linux-4-try000 to 2 cores") {
		t.Errorf("Hyper-V was asked %s", said)
	}
	for _, c := range []struct{ env, says string }{
		{"IMAGE=", "set IMAGE"},
		{"DIES=yes", "the VM exited while booting"},
	} {
		if out, code := h.run([]string{name, c.env}, "", "try", "true"); code != 125 || !strings.Contains(out, c.says) {
			t.Errorf("try with %s gave %d and %s", c.env, code, out)
		}
	}
	if out, code := h.run([]string{name}, "", "check"); code != 125 || !strings.Contains(out, "hyperv.ps1 has no check") {
		t.Errorf("an unknown word gave %d and %s", code, out)
	}
}

// With KEEP_FAILED, the disk of a failed job is kept in LOG_DIR, as many as
// it says, and testpilot open starts a shell in a copy of one. A job that
// passes keeps nothing, and neither does a pool without KEEP_FAILED or
// without LOG_DIR.
func TestHypervKeeps(t *testing.T) {
	h := newHyperV(t)
	kept := func() string {
		names, _ := filepath.Glob(filepath.Join(h.kept, "*"))
		for i := range names {
			names[i] = filepath.Base(names[i])
		}
		return strings.Join(names, " ")
	}
	job := func(name string, env ...string) string {
		out, code := h.run(append([]string{"TESTPILOT_NAME=srv-a.linux-0-" + name}, env...), "")
		if code != 0 || !strings.Contains(out, "the runner got k") || h.there() != "" {
			t.Fatalf("the job %s gave %d and %s\nand left %q", name, code, out, h.there())
		}
		return out
	}
	job("pass00", "KEEP_FAILED=2")
	job("fail00", "RESULT=Failed")
	job("fail01", "RESULT=Failed", "KEEP_FAILED=2", "LOG_DIR=off")
	if got := kept(); got != "" {
		t.Errorf("there was kept %q", got)
	}
	for _, name := range []string{"fail02", "fail03", "fail04"} {
		if out := job(name, "RESULT=Failed", "KEEP_FAILED=2"); !strings.Contains(out, "::testpilot:: KEPT=yes") {
			t.Errorf("the job %s said %s", name, out)
		}
		time.Sleep(20 * time.Millisecond)
	}
	if got := kept(); got != "srv-a.linux-0-fail03.base srv-a.linux-0-fail03.vhdx srv-a.linux-0-fail04.base srv-a.linux-0-fail04.vhdx" {
		t.Errorf("there was kept %q", got)
	}
	h.said()

	// Opening one leaves it as it was, so it is not taken for the newest.
	out, code := h.run([]string{"TESTPILOT_NAME=srv-a.linux-0-fail03"}, "", "open")
	if code != 0 || !strings.Contains(out, "a shell") || h.there() != "" {
		t.Errorf("open gave %d and %s\nand left %q", code, out, h.there())
	}
	if said := h.said(); !regexp.MustCompile(`^disk open-\w{6}-srv-a\.linux-0-fail03\.vhdx on srv-a\.linux-0-fail03\.vhdx\n`).MatchString(said) {
		t.Errorf("Hyper-V was asked %s", said)
	}
	job("fail05", "RESULT=Failed", "KEEP_FAILED=2")
	if got := kept(); got != "srv-a.linux-0-fail04.base srv-a.linux-0-fail04.vhdx srv-a.linux-0-fail05.base srv-a.linux-0-fail05.vhdx" {
		t.Errorf("there was kept %q", got)
	}

	// One that is gone, or older than IMAGE, cannot be opened.
	if out, code := h.run([]string{"TESTPILOT_NAME=srv-a.linux-0-fail03"}, "", "open"); code != 125 || !strings.Contains(out, "that machine is no longer kept") {
		t.Errorf("open of one that went gave %d and %s", code, out)
	}
	later := time.Now().Add(time.Hour)
	os.Chtimes(h.image, later, later)
	if out, code := h.run([]string{"TESTPILOT_NAME=srv-a.linux-0-fail05"}, "", "open"); code != 125 || !strings.Contains(out, "IMAGE has been rebuilt since") || h.there() != "" {
		t.Errorf("open of one older than IMAGE gave %d and %s", code, out)
	}
}

// With KEEP_FAILED the backend reads what a job prints, and does so in
// pieces, so a line of a hundred megabytes takes no more of its memory than
// a short one. It passes the output on whole, and a command with spaces and
// quotes reaches the guest as it was.
func TestHypervKeepsLongLines(t *testing.T) {
	h := newHyperV(t)
	peak := func(env ...string) (int64, int64, string) {
		cmd := h.cmd(append([]string{"KEEP_FAILED=1", "RESULT=Failed"}, env...))
		var out counter
		var errs strings.Builder
		cmd.Stdout, cmd.Stderr = &out, &errs
		if err := cmd.Run(); err != nil {
			t.Fatalf("the backend failed, %v, %s", err, errs.String())
		}
		return cmd.ProcessState.SysUsage().(*syscall.Rusage).Maxrss, out.n, string(out.tail)
	}
	short, _, _ := peak("TESTPILOT_NAME=srv-a.linux-0-short0")
	long, n, tail := peak("TESTPILOT_NAME=srv-a.linux-0-long00", "LONG=100000000")
	if n < 100000000 || !strings.Contains(tail, "Job test completed with result: Failed\n::testpilot:: KEPT=yes") {
		t.Errorf("it printed %d bytes, ending %q", n, tail)
	}
	if long > short+64<<10 {
		t.Errorf("a long line took %d KB at most, and a short one %d KB", long, short)
	}
	if out, code := h.run([]string{"TESTPILOT_NAME=srv-a.linux-0-say000", "KEEP_FAILED=1", `GUEST_CMD=say "two  spaces" back\slash`}, ""); code != 0 || !strings.Contains(out, `say "two  spaces" back\slash`) {
		t.Errorf("the command gave %d and %s", code, out)
	}
}

// counter counts what is written, and keeps the end of it.
type counter struct {
	n    int64
	tail []byte
}

func (c *counter) Write(b []byte) (int, error) {
	c.n += int64(len(b))
	c.tail = append(c.tail, b...)
	if len(c.tail) > 4096 {
		c.tail = c.tail[len(c.tail)-4096:]
	}
	return len(b), nil
}

// Each machine is fenced before it starts. It may reach the internet, DNS
// and DHCP anywhere, and what ALLOW_LOCAL names, but no private or link-local
// address and none of this host's, and only this host may reach its sshd.
func TestHypervFence(t *testing.T) {
	h := newHyperV(t)
	if out, code := h.run([]string{"TESTPILOT_NAME=srv-a.linux-0-fence0", "ALLOW_LOCAL=192.168.1.5, 10.9.0.0/16"}, ""); code != 0 {
		t.Fatalf("the job gave %d and %s", code, out)
	}
	var acl []string
	for _, l := range strings.Split(h.said(), "\n") {
		if strings.HasPrefix(l, "acl ") || strings.HasPrefix(l, "start ") {
			acl = append(acl, l)
		}
	}
	// Each has a weight of its own, as Hyper-V takes no two alike, and the
	// first weigh most.
	want := []string{
		"Allow Inbound 192.168.77.1 TCP 22  stateful",
		"Allow Inbound fe80::1 TCP 22  stateful",
		"Allow Inbound 203.0.113.7 TCP 22  stateful",
		"Allow Outbound any TCP  53 stateful",
		"Allow Outbound any UDP  53 stateful",
		"Allow Outbound any UDP  67",
		"Allow Inbound any UDP 68",
		"Allow Outbound 192.168.1.5 TCP   stateful",
		"Allow Outbound 192.168.1.5 UDP   stateful",
		"Allow Outbound 10.9.0.0/16 TCP   stateful",
		"Allow Outbound 10.9.0.0/16 UDP   stateful",
	}
	for _, a := range []string{"10.0.0.0/8", "172.16.0.0/12", "192.168.0.0/16", "100.64.0.0/10", "169.254.0.0/16", "fc00::/7", "fe80::/10", "192.168.77.1", "fe80::1", "203.0.113.7"} {
		want = append(want, "Deny Inbound "+a, "Deny Outbound "+a)
	}
	for i := range want {
		want[i] = fmt.Sprintf("acl %d %s", 1000-i, want[i])
	}
	want = append(want, "start srv-a.linux-0-fence0")
	if strings.Join(acl, "\n") != strings.Join(want, "\n") {
		t.Errorf("the machine got\n%s\nwant\n%s", strings.Join(acl, "\n"), strings.Join(want, "\n"))
	}
}
