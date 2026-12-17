package main

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"
)

// splits runs testpilot split on these names and returns what it printed.
func splits(t *testing.T, names string, args ...string) (out, errs string, err error) {
	t.Helper()
	var o, e strings.Builder
	err = splitCommand(args, strings.NewReader(names), &o, &e)
	return o.String(), e.String(), err
}

// However many parts there are, each test is in one of them and in one alone,
// whatever order the names come in and whatever times are known.
func TestSplitLeavesNoTestOut(t *testing.T) {
	file := filepath.Join(t.TempDir(), "times")
	var names, times []string
	for i := range 101 {
		names = append(names, fmt.Sprintf("test/%03d_test.py", i))
		if i%3 != 0 {
			times = append(times, fmt.Sprintf("%d.5 test/%03d_test.py", i%17, i))
		}
	}
	times = append(times, "90 test/gone.py")
	for _, known := range []string{"", strings.Join(times, "\r\n")} {
		os.WriteFile(file, []byte(known), 0o600)
		for _, of := range []int{1, 2, 7, 100, 101} {
			var all []string
			for part := range of {
				turned := slices.Clone(names)
				if part%2 == 1 {
					slices.Reverse(turned)
				}
				out, _, err := splits(t, strings.Join(turned, "\r\n"), "--times", file, fmt.Sprintf("%d/%d", part+1, of))
				mine := strings.Fields(out)
				if err != nil || len(mine) == 0 {
					t.Fatalf("part %d of %d is %q, %v", part+1, of, out, err)
				}
				all = append(all, mine...)
			}
			if slices.Sort(all); !slices.Equal(all, names) {
				t.Errorf("%d parts hold %d tests of %d", of, len(all), len(names))
			}
		}
	}
}

// The slow tests are spread, and a test with no time counts as a usual one.
func TestSplitByTime(t *testing.T) {
	took := map[string]float64{"a": 60, "b": 30, "c": 20, "d": 10, "e": 0}
	parts, _ := splitTests([]string{"a", "b", "c", "d", "e", "new"}, took, 2)
	if got := fmt.Sprint(parts); got != "[[a d e] [b c new]]" {
		t.Errorf("the parts are %s", got)
	}
	file := filepath.Join(t.TempDir(), "times")
	os.WriteFile(file, []byte("# seconds\n60 a\n30 b\n"), 0o600)
	_, errs, _ := splits(t, "a\nb\nnew\n", "--times", file, "1/3")
	if errs != "Part 1 of 3 has 1 of 3 tests, about 60 of 90 seconds. a alone takes 60, so more parts would not help. Split 7c79c5.\n" {
		t.Errorf("it said %q", errs)
	}
	// A path is the same test however it is written.
	os.WriteFile(file, []byte("60 t/a\n30 t/b\n"), 0o600)
	if _, errs, _ = splits(t, "./t/a\nt\\b\n", "--times", file, "2/2"); errs != "Part 2 of 2 has 1 of 2 tests, about 30 of 90 seconds. ./t/a alone takes 60, so more parts would not help. Split 39a9f5.\n" {
		t.Errorf("of paths written in other ways it said %q", errs)
	}
	if _, errs, _ = splits(t, "new\nnewer\n", "--times", file, "2/2"); !strings.Contains(errs, "not known yet, so each part has as many") {
		t.Errorf("with no time known it said %q", errs)
	}
}

// What cannot be split is an error and prints no names, as a test tool that
// is given none often runs every test.
func TestSplitRefuses(t *testing.T) {
	dir := t.TempDir()
	bad := filepath.Join(dir, "bad")
	os.WriteFile(bad, []byte("1.5 a\nslow b\n"), 0o600)
	for _, c := range []struct {
		names string
		args  []string
		want  string
	}{
		{"", []string{"1/2"}, "no test was named"},
		{"a\nb\n", []string{"1/3"}, "use 2 parts at most"},
		{"a\n", []string{"0/1"}, "is no part"},
		{"a\n", []string{"2/1"}, "is no part"},
		{"a\n", []string{"1"}, "is no part"},
		{"a\n", nil, "takes a part"},
		{"a\n", []string{"--learn"}, "is no part"},
		{"a\n", []string{"--times", filepath.Join(dir, "none"), "1/1"}, "no such file"},
		{"a\n", []string{"--times", bad, "1/1"}, "bad:2 is not the seconds"},
		{"a\n", []string{"--learn", filepath.Join(dir, "*.xml")}, "there is no report"},
	} {
		if out, _, err := splits(t, c.names, c.args...); err == nil || out != "" || !strings.Contains(err.Error(), c.want) && c.want != "no such file" {
			t.Errorf("%q with %q printed %q and said %v", c.args, c.names, out, err)
		}
	}
}

// The reports are as each tool wrote them on December 17, 2026.
func TestSplitLearns(t *testing.T) {
	for _, c := range []struct{ tool, report, names, want string }{
		{"pytest 7.2", `<testsuites><testsuite name="pytest" time="1.0"><testcase classname="tests.test_x" name="test_a" time="0.301"/><testcase classname="tests.test_x.TestB" name="test_c" time="0.601"/><testcase classname="tests.deep.test_y" name="test_d" time="0.1"/></testsuite></testsuites>`,
			"./tests/deep/test_y.py\ntests/test_x.py", "0.100 tests/deep/test_y.py\n0.902 tests/test_x.py\n"},
		{"vitest 4", `<testsuites><testsuite name="src/one.test.js" time="0.4"><testcase classname="src/one.test.js" name="slow" time="0.403"/></testsuite></testsuites>`,
			"src/one.test.js\nsrc/new.test.js", "0.400 src/one.test.js\n"},
		{"jest-junit with its file attribute", `<testsuites><testsuite name="b"><testcase classname="b fast" name="b fast" time="0.102" file="src\two.test.js"/></testsuite></testsuites>`,
			"src/two.test.js", "0.102 src/two.test.js\n"},
		{"playwright 1", `<testsuites><testsuite name="a.spec.js"><testcase name="slow" classname="a.spec.js" time="0.502"/></testsuite><testsuite name="shop/a.spec.js"><testcase name="cart › adds" classname="shop/a.spec.js" time="0.201"/></testsuite></testsuites>`,
			"tests/a.spec.js\ntests/shop/a.spec.js", "0.502 tests/a.spec.js\n0.201 tests/shop/a.spec.js\n"},
		{"playwright of two folders, which may mean either", `<testsuite name="a.spec.js"><testcase name="x" classname="a.spec.js" time="1"/><testcase name="y" classname="b.spec.js" time="2"/></testsuite>`,
			"e2e/a.spec.js\nunit/a.spec.js\nunit/b.spec.js", "2.000 unit/b.spec.js\n"},
		{"pytest, of a test called as another file is", `<testsuites><testsuite name="pytest"><testcase classname="tests.test_api" name="test_login" time="0.6"/><testcase classname="tests.test_login" name="test_x" time="0.1"/></testsuite></testsuites>`,
			"tests/test_api.py\ntests/test_login.py", "0.600 tests/test_api.py\n0.100 tests/test_login.py\n"},
		{"maven", `<testsuite name="com.acme.CartTest" time="1.3"><testcase name="adds" classname="com.acme.CartTest" time="1.2"/></testsuite>`,
			"src/test/java/com/acme/CartTest.java\nsrc/test/java/com/acme/ShopTest.java", "1.200 src/test/java/com/acme/CartTest.java\n"},
		{"gotestsum, by package", `<testsuites><testsuite name="x/a"><testcase classname="x/a" name="TestOne" time="0.3"/><testcase classname="x/a" name="TestTwo/in" time="0.2"/><testcase classname="x/a" name="TestTwo" time="0.2"/></testsuite></testsuites>`,
			"x/a\nx/b", "0.500 x/a\n"},
		{"gotestsum, of tests at once, none and kept results", `<testsuites><testsuite name="x/a" tests="2" time="1.1"><testcase classname="x/a" name="TestOne" time="1"/><testcase classname="x/a" name="TestTwo" time="1"/></testsuite><testsuite name="x/none" tests="0" time="0.000000"/><testsuite name="x/kept" time="0.000000"><testcase classname="x/kept" name="TestOne" time="1.5"/></testsuite></testsuites>`,
			"x/a\nx/kept\nx/none", "1.100 x/a\n1.500 x/kept\n0.000 x/none\n"},
		{"gotestsum, by test", `<testsuites><testsuite name="x/a"><testcase classname="x/a" name="TestOne" time="0.3"/><testcase classname="x/a" name="TestTwo/in" time="0.2"/><testcase classname="x/a" name="TestTwo" time="1,000.2"/></testsuite></testsuites>`,
			"TestOne\nTestTwo", "0.300 TestOne\n1000.200 TestTwo\n"},
	} {
		dir := t.TempDir()
		file := filepath.Join(dir, "times")
		os.WriteFile(filepath.Join(dir, "r.xml"), []byte(c.report), 0o600)
		_, _, err := splits(t, c.names, "--times", file, "--learn", filepath.Join(dir, "*.xml"))
		b, _ := os.ReadFile(file)
		if _, got, _ := strings.Cut(string(b), "\n"); err != nil || got != c.want {
			t.Errorf("from %s it learned %q, %v", c.tool, got, err)
		}
		if _, err := readTimes(file); err != nil {
			t.Errorf("what it wrote cannot be read, %v", err)
		}
	}
}

// A test in no report keeps its time, also one that is not named now, and
// reports that name none of the tests change nothing.
func TestSplitLearnsAgain(t *testing.T) {
	dir := t.TempDir()
	file, report := filepath.Join(dir, "times"), filepath.Join(dir, "r.xml")
	os.WriteFile(file, []byte("5 a\n7 gone\n9 b\n"), 0o600)
	os.WriteFile(report, []byte(`<testsuite><testcase name="a" time="1"/></testsuite>`), 0o600)
	if _, _, err := splits(t, "a\nb", "--times", file, "--learn", report); err != nil {
		t.Fatal(err)
	}
	want := "# How long each test took, in seconds, for testpilot split\n1.000 a\n9.000 b\n7.000 gone\n"
	if b, _ := os.ReadFile(file); string(b) != want {
		t.Errorf("it wrote %q", b)
	}
	if _, _, err := splits(t, "c", "--times", file, "--learn", report); err == nil {
		t.Error("reports that name none of the tests are no error")
	}
	if b, _ := os.ReadFile(file); string(b) != want {
		t.Errorf("a report of other tests left %q", b)
	}
}

// A test is in one part however a machine writes its name, and two ways to
// write it in one list go to the same part, so that it runs on one machine.
func TestSplitNamesWrittenInTwoWays(t *testing.T) {
	names := []string{"t/a/x", "t/aZ", "t/a_", "t/a-b/y", "t/b/x", "t/bZ", "t/b_"}
	parts := map[string][]int{}
	for part := 1; part <= 3; part++ {
		given := strings.Join(names, "\n")
		if part == 2 {
			given = strings.ReplaceAll(given, "/", `\`)
		}
		out, _, err := splits(t, given, fmt.Sprintf("%d/3", part))
		if err != nil {
			t.Fatal(err)
		}
		for _, name := range strings.Fields(out) {
			parts[plain(name)] = append(parts[plain(name)], part)
		}
	}
	for _, name := range names {
		if len(parts[name]) != 1 {
			t.Errorf("%s is in parts %v", name, parts[name])
		}
	}
	one, _, _ := splits(t, "a/x\n./a/x\nb\nc\n", "1/2")
	two, _, _ := splits(t, "a/x\n./a/x\nb\nc\n", "2/2")
	if strings.Contains(one, "a/x") == strings.Contains(two, "a/x") {
		t.Errorf("one test is in both parts, %q and %q", one, two)
	}
	if _, _, err := splits(t, "a\n./a\n", "1/2"); err == nil {
		t.Error("one test makes two parts")
	}
}

// Full paths, as jest --listTests has them, are other ones on each machine,
// and still each machine finds the times that were learned on another.
func TestSplitFullPaths(t *testing.T) {
	learned, other := t.TempDir(), t.TempDir()
	full := func() string {
		here, _ := os.Getwd()
		return filepath.Join(here, "t", "a") + "\n" + filepath.Join(here, "t", "b") + "\n"
	}
	t.Chdir(learned)
	os.WriteFile("r.xml", []byte(`<testsuite><testcase file="t/a" time="1"/><testcase file="t/b" time="2"/></testsuite>`), 0o600)
	if _, _, err := splits(t, full(), "--learn", "r.xml"); err != nil {
		t.Fatal(err)
	}
	b, _ := os.ReadFile(timesFile)
	t.Chdir(other)
	os.WriteFile(timesFile, b, 0o600)
	out, errs, err := splits(t, full(), "1/2")
	if here, _ := os.Getwd(); err != nil || out != filepath.Join(here, "t", "b")+"\n" {
		t.Errorf("the slowest is not in the first part, %q, %q, %v", out, errs, err)
	}
}

// A disk that is full when the names are written to a file is an error, as
// the names that are missing would not run.
func TestSplitSaysWhatItCouldNotPrint(t *testing.T) {
	full, err := os.Create(filepath.Join(t.TempDir(), "names"))
	if err != nil {
		t.Fatal(err)
	}
	full.Close()
	var errs strings.Builder
	if err := splitCommand([]string{"1/1"}, strings.NewReader("a\n"), full, &errs); err == nil {
		t.Error("names that could not be printed are no error")
	}
}

// It says that more parts would not help only where that is so, and that no
// time is known only where none is.
func TestSplitSaysWhatIsSo(t *testing.T) {
	file := filepath.Join(t.TempDir(), "times")
	os.WriteFile(file, []byte("10 a\n10 b\n"), 0o600)
	if _, errs, _ := splits(t, "a\nb\nc\nd\ne\nf\ng\nh", "--times", file, "1/4"); strings.Contains(errs, "would not help") {
		t.Errorf("of eight tests in four parts it said %q", errs)
	}
	os.WriteFile(file, []byte("0.00 a\n0.00 b\n"), 0o600)
	if _, errs, _ := splits(t, "a\nb", "--times", file, "1/2"); strings.Contains(errs, "not known") {
		t.Errorf("of tests that take no time it said %q", errs)
	}
}

// Whatever times a report has, the file that is written can be read again.
func TestSplitLearnsAbsurdTimes(t *testing.T) {
	dir := t.TempDir()
	file, report := filepath.Join(dir, "times"), filepath.Join(dir, "r.xml")
	for _, times := range [][2]string{{"9000000", "9000000"}, {"9999999.999", "1"}, {"-5", "1"}, {"NaN", "1"}, {"+Inf", "1"}, {"1e300", "1"}} {
		os.WriteFile(report, fmt.Appendf(nil, `<testsuite><testcase name="a" time="%s"/><testcase name="a" time="%s"/></testsuite>`, times[0], times[1]), 0o600)
		if _, _, err := splits(t, "a", "--times", file, "--learn", report); err != nil {
			t.Error(err)
		}
		if _, err := readTimes(file); err != nil {
			t.Errorf("after %s it cannot read its own file, %v", times, err)
		}
		os.Remove(file)
	}
}

// A report of suites within suites without end, as a fork's job may make
// one, is refused before it takes all the memory there is.
func TestSplitRefusesDeepReports(t *testing.T) {
	report := filepath.Join(t.TempDir(), "r.xml")
	os.WriteFile(report, []byte(strings.Repeat("<testsuite>", 1000)+`<testcase name="a" time="1"/>`+strings.Repeat("</testsuite>", 1000)), 0o600)
	if _, _, err := splits(t, "a", "--times", report+".times", "--learn", report); err == nil || !strings.Contains(err.Error(), "deep") {
		t.Errorf("a thousand suites within each other gave %v", err)
	}
}

// A report is read by its name even where that looks like a pattern, and
// once however often it is named.
func TestSplitReadsEachReportOnce(t *testing.T) {
	dir := t.TempDir()
	file, report := filepath.Join(dir, "times"), filepath.Join(dir, "r[1].xml")
	os.WriteFile(report, []byte(`<testsuite><testcase name="a" time="1"/></testsuite>`), 0o600)
	if _, _, err := splits(t, "a", "--times", file, "--learn", report, filepath.Join(dir, "*.xml"), report); err != nil {
		t.Fatal(err)
	}
	if took, _ := readTimes(file); took["a"] != 1 {
		t.Errorf("a report named three times gave %v", took)
	}
}

// Java and Jest write a report for each class or file, so learning from
// thousands must not go through all names again for each.
func TestSplitLearnsFromManyReports(t *testing.T) {
	dir := t.TempDir()
	var names strings.Builder
	for i := range 300 {
		fmt.Fprintf(&names, "src/test/java/com/acme/T%dTest.java\n", i)
		os.WriteFile(filepath.Join(dir, fmt.Sprintf("%d.xml", i)), fmt.Appendf(nil, `<testsuite><testcase classname="com.acme.T%dTest" name="x" time="1"/></testsuite>`, i), 0o600)
	}
	made := testing.AllocsPerRun(1, func() {
		if _, _, err := splits(t, names.String(), "--times", filepath.Join(dir, "times"), "--learn", filepath.Join(dir, "*.xml")); err != nil {
			t.Fatal(err)
		}
	})
	if made > 100_000 {
		t.Errorf("300 reports took %.0f allocations", made)
	}
}

// The command gets the names as they are, with spaces and brackets, after its
// own words or in place of {}, and split ends as it does.
func TestSplitRuns(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("the pretend tool is for a shell")
	}
	tool := writeScript(t, `for a; do printf '<%s>' "$a"; done; echo; exit 3`, "")
	names := "a b/[id].ts\na b/it's.ts\n"
	for _, c := range []struct {
		args []string
		want string
	}{
		{[]string{"1/1", tool, "-v"}, "<-v><a b/[id].ts><a b/it's.ts>\n"},
		{[]string{"1/1", tool, "{}", "--last"}, "<a b/[id].ts><a b/it's.ts><--last>\n"},
	} {
		out, errs, err := splits(t, names, c.args...)
		exit, ok := err.(*exec.ExitError)
		if out != c.want || !ok || exit.ExitCode() != 3 || status("split", err) != 3 || !strings.Contains(errs, "a b/[id].ts has a sign in its name") {
			t.Errorf("%q printed %q and %q, and ended with %v", c.args, out, errs, err)
		}
	}
}

// Where the tests cannot be split nothing is run, and the status tells that
// from a test that failed.
func TestSplitRunsNothingWithoutNames(t *testing.T) {
	ran := filepath.Join(t.TempDir(), "ran")
	tool := writeScript(t, "touch "+ran, "")
	for _, names := range []string{"", "only one\n"} {
		if _, _, err := splits(t, names, "2/2", tool); err == nil || status("split", err) != 125 {
			t.Errorf("with the names %q it ended with %v", names, err)
		}
	}
	if _, _, err := splits(t, "a\n", "1/1", filepath.Join(t.TempDir(), "none")); err == nil || status("split", err) != 125 {
		t.Errorf("a command that is not there ended with %v", err)
	}
	if _, err := os.Stat(ran); err == nil {
		t.Error("the command ran with no names")
	}
}

// The mark is the same for every part of a run, and another where a machine
// had other names or other times, as then a test may be in no part.
func TestSplitMark(t *testing.T) {
	file := filepath.Join(t.TempDir(), "times")
	os.WriteFile(file, []byte("9 a\n1 b\n5 c\n"), 0o600)
	mark := func(names string, args ...string) string {
		_, errs, err := splits(t, names, args...)
		if err != nil {
			t.Fatal(err)
		}
		_, after, _ := strings.Cut(errs, " Split ")
		return after
	}
	one := mark("a\nb\nc\nd\n", "--times", file, "1/2")
	if two := mark("d\r\n./c\nb\na\n", "--times", file, "2/2"); one != two || len(one) != len("123456.\n") {
		t.Errorf("two parts of one run are marked %q and %q", one, two)
	}
	if other := mark("a\nb\nc\nd\n", "2/2"); other == one {
		t.Errorf("a machine without the times has the same mark, %q", other)
	}
	if other := mark("a\nb\nc\n", "--times", file, "2/2"); other == one {
		t.Errorf("a machine without a test has the same mark, %q", other)
	}
}

// How tests are dealt out stays the same in every 1.x, as the machines of one
// run may have fetched two versions of it, and each works the parts out alone.
// Never change these marks.
func TestSplitDealsAsEver(t *testing.T) {
	file := filepath.Join(t.TempDir(), "times")
	var names, times []string
	for i := range 200 {
		names = append(names, fmt.Sprintf("pkg/%d/x_test.go", i*7919%200))
		if i%4 != 0 {
			times = append(times, fmt.Sprintf("%d.%03d pkg/%d/x_test.go", i*31%90, i*17%1000, i))
		}
	}
	os.WriteFile(file, []byte(strings.Join(times, "\n")), 0o600)
	for part, want := range map[string]string{"1/2": "a8f283", "3/7": "bcb50b", "16/64": "be74b8"} {
		_, errs, err := splits(t, strings.Join(names, "\n"), "--times", file, part)
		if _, got, _ := strings.Cut(errs, " Split "); err != nil || got != want+".\n" {
			t.Errorf("part %s is marked %q, %v", part, got, err)
		}
	}
}

// What PowerShell sends is read as a person meant it, or not at all. It marks
// the first name with a sign that nobody sees, and takes a bare {} for a block
// of its own, after which it sends XML. As seen on Windows Server 2025.
func TestSplitReadsPowerShell(t *testing.T) {
	out, _, err := splits(t, "\ufeffb.go\r\na.go\r\n", "1/1")
	if out != "a.go\nb.go\n" || err != nil {
		t.Errorf("with a mark before the first name it printed %q, %v", out, err)
	}
	for _, sent := range []string{
		"<?xml version=\"1.0\" encoding=\"utf-8\"?><Objs Version=\"1.1.0.1\" xmlns=\"http://schemas.microsoft.com/powershell/2004/04\"><Obj RefId=\"0\"><S>a.go</S>\r\n</Obj></Objs>\r\n",
		"#< CLIXML\r\n<Objs Version=\"1.1.0.1\">\r\n",
	} {
		if out, _, err := splits(t, sent, "1/1"); out != "" || err == nil || !strings.Contains(err.Error(), "'{}' with its quotes") || status("split", err) != 125 {
			t.Errorf("with PowerShell's XML it printed %q, %v", out, err)
		}
	}
}

// The line of the help does on Windows what it says, in cmd, in PowerShell and
// in the older Windows PowerShell, where {} has quotes in the last two. A
// command that fails fails the step, and a bare {} runs nothing.
func TestSplitInWindowsShells(t *testing.T) {
	if runtime.GOOS != "windows" {
		t.Skip("these are shells of Windows")
	}
	dir := t.TempDir()
	write := func(name, text string) {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(text), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	// The names are more than a pipe holds, so that PowerShell is still sending
	// them when a line that is wrong is refused.
	write("names.txt", "b.go\r\na.go\r\nc d.go\r\n")
	write("many.txt", strings.Repeat("a test with a long name\r\n", 20000))
	write("say.go", "package main\nimport (\"fmt\"; \"os\")\nfunc main() { fmt.Printf(\"%q\\n\", os.Args[1:]); if os.Args[1] == \"fail\" { os.Exit(3) } }\n")
	for exe, from := range map[string]string{"testpilot.exe": ".", "say.exe": filepath.Join(dir, "say.go")} {
		if out, err := exec.Command("go", "build", "-o", filepath.Join(dir, exe), from).CombinedOutput(); err != nil {
			t.Fatalf("%v: %s", err, out)
		}
	}
	const all = `"a.go" "b.go" "c d.go"`
	for _, c := range []struct {
		command, says string
		exit          int
	}{
		{"say run", `["run" ` + all + `]`, 0},
		{"say run '{}' end", `["run" ` + all + ` "end"]`, 0},
		{"say fail", `["fail" ` + all + `]`, 3},
		{"say run {} end", "write '{}' with its quotes", 125},
	} {
		for shell, line := range map[string][]string{
			"cmd":        {"/c", "type names.txt | testpilot split 1/1 " + strings.ReplaceAll(c.command, "'", "")},
			"pwsh":       {"-NoProfile", "-Command", "Get-Content names.txt | testpilot split 1/1 " + c.command + "; exit $LASTEXITCODE"},
			"powershell": {"-NoProfile", "-Command", "Get-Content names.txt | testpilot split 1/1 " + c.command + "; exit $LASTEXITCODE"},
		} {
			if _, err := exec.LookPath(shell); err != nil || shell == "cmd" && c.exit == 125 {
				continue // cmd has no blocks
			}
			ctx, stop := context.WithTimeout(t.Context(), time.Minute)
			cmd := exec.CommandContext(ctx, shell, line...)
			cmd.WaitDelay = 5 * time.Second
			cmd.Dir, cmd.Env = dir, append(os.Environ(), "PATH="+dir+";"+os.Getenv("PATH"))
			out, err := cmd.CombinedOutput()
			stop()
			if exit := cmd.ProcessState.ExitCode(); exit != c.exit || !strings.Contains(string(out), c.says) {
				t.Errorf("%s with %s ended with %d, %v, and said %q", shell, c.command, exit, err, out)
			}
		}
	}
	for _, shell := range []string{"pwsh", "powershell"} {
		if _, err := exec.LookPath(shell); err != nil {
			continue
		}
		ctx, stop := context.WithTimeout(t.Context(), time.Minute)
		cmd := exec.CommandContext(ctx, shell, "-NoProfile", "-Command", "Get-Content many.txt | testpilot split 5/4 say run; exit $LASTEXITCODE")
		cmd.Dir, cmd.Env = dir, append(os.Environ(), "PATH="+dir+";"+os.Getenv("PATH"))
		out, err := cmd.CombinedOutput()
		stop()
		if cmd.ProcessState.ExitCode() != 125 || !strings.Contains(string(out), "is no part") {
			t.Errorf("%s, refused while it sent names, ended with %v and said %.400q", shell, err, out)
		}
	}
}
