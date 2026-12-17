package main

import (
	"bufio"
	"cmp"
	"crypto/sha256"
	"encoding/hex"
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"maps"
	"os"
	"os/exec"
	"os/signal"
	"path"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"time"
)

// timesFile is where testpilot split finds how long each test took, beside
// the tests in the repository. Every machine of a run has the same one, so
// all of them work out the same parts.
const timesFile = "testpilot.times"

// mostSecs is the longest that a test can take in a file of times, about
// three months. What reports say beyond it is not believed.
const mostSecs = 9999999

// mostReport is the largest report that is read, as reading one takes several
// times its size in memory.
const mostReport = 100 << 20

const splitUse = `testpilot split takes a part, a command and the names of all tests, one a line, such as
  go list ./... | testpilot split 2/4 go test
and learns how long they take from JUnit reports, such as
  go list ./... | testpilot split --learn reports/*.xml`

// splitCommand runs a command with the tests of one part, or prints them, or
// learns how long tests take.
//
// It runs the command itself, as a shell that puts the names in another's
// place goes on with none when they could not be had, and a test tool that is
// given no names runs every test or none, and says that all is well.
func splitCommand(args []string, in io.Reader, out, errs io.Writer) error {
	from, must := timesFile, false
	if len(args) > 2 && args[0] == "--times" {
		from, must, args = args[1], true, args[2:]
	}
	if len(args) > 1 && args[0] == "--learn" {
		names, err := testNames(in)
		if err != nil {
			return err
		}
		return learnTimes(names, args[1:], from, errs)
	}
	if len(args) == 0 {
		return errors.New(splitUse)
	}
	a, b, _ := strings.Cut(args[0], "/")
	part, err1 := strconv.Atoi(a)
	of, err2 := strconv.Atoi(b)
	if err1 != nil || err2 != nil || part < 1 || of < part || of > 1000 {
		return fmt.Errorf("%q is no part, as 2/4 is the second of four", args[0])
	}
	names, err := testNames(in)
	if err != nil {
		return err
	}
	// An empty part is never printed, as a test tool that is given no names
	// often runs every test.
	apart := len(slices.CompactFunc(slices.Clone(names), sameTest))
	if apart < of {
		return fmt.Errorf("there are %d tests for %d parts, so use %d parts at most", apart, of, apart)
	}
	known, err := readTimes(from)
	if err != nil && (must || !errors.Is(err, fs.ErrNotExist)) {
		return err
	}
	took := map[string]float64{}
	for _, name := range names {
		if t, ok := known[plain(name)]; ok {
			took[name] = t
		}
	}
	parts, sums := splitTests(names, took, of)
	mine, all, longest, unknown := 0.0, 0.0, "", 0
	for _, name := range names {
		all += took[name]
		if took[name] > took[longest] {
			longest = name
		}
	}
	command := args[1:]
	if len(command) == 0 {
		if _, err := fmt.Fprintln(out, strings.Join(parts[part-1], "\n")); err != nil {
			return err
		}
	}
	for _, name := range parts[part-1] {
		mine += took[name]
		if _, ok := took[name]; !ok {
			unknown++
		}
	}
	fmt.Fprintf(errs, "Part %d of %d has %d of %d tests", part, of, len(parts[part-1]), len(names))
	switch {
	case len(took) == 0:
		fmt.Fprint(errs, ". How long they take is not known yet, so each part has as many.")
	case unknown > 0:
		fmt.Fprintf(errs, ", about %s of %s seconds. How long %d of them take is not known yet.", secs(mine), secs(all), unknown)
	default:
		fmt.Fprintf(errs, ", about %s of %s seconds.", secs(mine), secs(all))
	}
	guess := 0.0 // with the tests counted as usual ones too
	for _, sum := range sums {
		guess += sum
	}
	if of > 1 && took[longest] > guess/float64(of) {
		fmt.Fprintf(errs, " %s alone takes %s, so more parts would not help.", longest, secs(took[longest]))
	}
	fmt.Fprintf(errs, " Split %s.\n", splitMark(parts))
	if len(command) == 0 {
		return nil
	}
	if i := slices.IndexFunc(parts[part-1], func(name string) bool { return strings.ContainsAny(name, "[](){}*?+^$|") }); i >= 0 {
		fmt.Fprintf(errs, "%s has a sign in its name that some test tools read as a pattern, so see that it is run.\n", parts[part-1][i])
	}
	return runWith(command, parts[part-1], out, errs)
}

// splitMark is a short mark of how all tests were dealt out, which is the
// same for each part of a run whose machines had the same names and times.
func splitMark(parts [][]string) string {
	all := sha256.New()
	for i, part := range parts {
		for _, name := range part {
			fmt.Fprintf(all, "%d %s\n", i, plain(name))
		}
	}
	return hex.EncodeToString(all.Sum(nil)[:3])
}

// runWith runs a command with names after it, or in place of {} where it has
// one, and passes on how it ended.
func runWith(command, names []string, out, errs io.Writer) error {
	line := append(slices.Clone(command), names...)
	if i := slices.Index(command, "{}"); i >= 0 {
		line = slices.Concat(command[:i], names, command[i+1:])
	}
	cmd := exec.Command(line[0], line[1:]...)
	cmd.Stdout, cmd.Stderr = out, errs
	// What ends testpilot ends the tests first, which say how they went.
	signals := make(chan os.Signal, 1)
	signal.Notify(signals, os.Interrupt, syscall.SIGTERM)
	defer signal.Stop(signals)
	if err := cmd.Start(); err != nil {
		return err
	}
	done := make(chan struct{})
	defer close(done)
	go func() {
		for {
			select {
			case s := <-signals:
				if cmd.Process.Signal(s) != nil {
					cmd.Process.Kill()
				}
			case <-done:
				return
			}
		}
	}()
	return cmd.Wait()
}

// readOut reads what is still being sent, for 5 seconds at most. PowerShell
// passes on no status of a program that ended while it was sending to it, so
// a step would pass where nothing ran.
func readOut(in *os.File) {
	if fi, err := in.Stat(); err != nil || fi.Mode()&os.ModeCharDevice != 0 {
		return // a person would have to type it
	}
	done := make(chan struct{})
	go func() {
		io.Copy(io.Discard, in)
		close(done)
	}()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
	}
}

// testNames reads the names of all tests, each once, in an order that does
// not depend on how they came.
func testNames(in io.Reader) ([]string, error) {
	var names []string
	lines := bufio.NewScanner(in)
	lines.Buffer(nil, 1<<20)
	for lines.Scan() {
		// Windows PowerShell puts a mark of its encoding before the first name,
		// which nobody sees and no test is called.
		name := strings.TrimSpace(strings.TrimPrefix(strings.TrimSpace(lines.Text()), "\ufeff"))
		// PowerShell takes a bare {} for a block of its own, and then sends what
		// it has as XML for another PowerShell.
		if len(names) == 0 && (strings.HasPrefix(name, "#< CLIXML") || strings.HasPrefix(name, "<?xml ") && strings.Contains(name, "<Objs ")) {
			return nil, errors.New("PowerShell took {} for a block of its own and sent no names, so write '{}' with its quotes")
		}
		if name != "" {
			names = append(names, name)
		}
	}
	if err := lines.Err(); err != nil {
		return nil, err
	}
	if len(names) == 0 {
		return nil, errors.New("no test was named, and " + splitUse)
	}
	slices.SortFunc(names, byPlain)
	return slices.Compact(names), nil
}

// byPlain orders names by the test they mean and not by how they are
// written, so that a machine that writes a\b deals as one that writes a/b.
func byPlain(a, b string) int { return cmp.Or(cmp.Compare(plain(a), plain(b)), cmp.Compare(a, b)) }

func sameTest(a, b string) bool { return plain(a) == plain(b) }

// splitTests deals the tests out, the longest first, each to the part with
// the least so far. One with no known time counts as the middle one of those
// that have one. Two ways to write one test, as a and ./a, go to one part, so
// that it does not run on two machines. No part is empty while there are as
// many tests as parts. The sums are what each part takes.
func splitTests(names []string, took map[string]float64, of int) (parts [][]string, sums []float64) {
	var known []float64
	for _, name := range names {
		if t, ok := took[name]; ok {
			known = append(known, t)
		}
	}
	usual := 1.0
	if len(known) > 0 {
		slices.Sort(known)
		usual = known[len(known)/2]
	}
	takes := func(name string) float64 {
		if t, ok := took[name]; ok {
			return t
		}
		return usual
	}
	names = slices.Clone(names)
	slices.SortFunc(names, func(a, b string) int { return cmp.Or(cmp.Compare(takes(b), takes(a)), byPlain(a, b)) })
	parts, sums = make([][]string, of), make([]float64, of)
	least := 0
	for n, name := range names {
		if n > 0 && sameTest(name, names[n-1]) {
			parts[least], sums[least] = append(parts[least], name), sums[least]+takes(name)
			continue
		}
		least = 0
		for i := range parts {
			if cmp.Or(cmp.Compare(sums[i], sums[least]), cmp.Compare(len(parts[i]), len(parts[least]))) < 0 {
				least = i
			}
		}
		parts[least], sums[least] = append(parts[least], name), sums[least]+takes(name)
	}
	return parts, sums
}

// readTimes reads a file of times, with the seconds and then the test on
// each line.
func readTimes(file string) (map[string]float64, error) {
	b, err := os.ReadFile(file)
	if err != nil {
		return nil, err
	}
	took, n := map[string]float64{}, 0
	for line := range strings.Lines(string(b)) {
		n++
		if line = strings.TrimSpace(line); line == "" || line[0] == '#' {
			continue
		}
		secs, name, _ := strings.Cut(line, " ")
		t, err := strconv.ParseFloat(secs, 64)
		if name = strings.TrimSpace(name); err != nil || name == "" || !(t >= 0 && t <= mostSecs) {
			return nil, fmt.Errorf("%s:%d is not the seconds and then the test, as 1.5 TestName", file, n)
		}
		took[plain(name)] = t
	}
	return took, nil
}

// learnTimes writes to a file of times how long each test took, by the JUnit
// reports that test tools write. A test that is in no report keeps the time
// it had, also one that is not named now, as another suite may have the same
// file.
func learnTimes(names, reports []string, file string, errs io.Writer) error {
	took := map[string]float64{}
	var files []string
	for _, pattern := range reports {
		// A shell has often put names in place of the pattern already.
		found := []string{pattern}
		if _, err := os.Stat(pattern); err != nil {
			if found, _ = filepath.Glob(pattern); len(found) == 0 {
				return fmt.Errorf("there is no report %s", pattern)
			}
		}
		files = append(files, found...)
	}
	slices.Sort(files)
	files = slices.Compact(files)
	given := calledBy(names)
	for _, report := range files {
		if err := learnFrom(report, given, took); err != nil {
			return fmt.Errorf("%s: %w", report, err)
		}
	}
	if len(took) == 0 {
		return errors.New("the reports name none of these tests")
	}
	before, err := readTimes(file)
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	if before == nil {
		before = map[string]float64{}
	}
	for name, t := range took {
		before[plain(name)] = min(t, mostSecs)
	}
	var all strings.Builder
	fmt.Fprintln(&all, "# How long each test took, in seconds, for testpilot split")
	for _, name := range slices.Sorted(maps.Keys(before)) {
		fmt.Fprintf(&all, "%.3f %s\n", before[name], name)
	}
	if err := os.WriteFile(file, []byte(all.String()), 0o644); err != nil {
		return err
	}
	fmt.Fprintf(errs, "Learned how long %d of %d tests take, and wrote it to %s.\n", len(took), len(names), file)
	return nil
}

// learnFrom adds up what each test took in one report. A test is whatever was
// named, a single test, a file or a package, so a case counts for the first
// of these that bears a name that was given. A suite that bears one by itself,
// as a Go package or a file of Vitest does, says how long it took by the
// clock. That is less than the sum of its tests where they run at once, and
// nothing for a package without tests.
func learnFrom(file string, given map[string]string, took map[string]float64) error {
	f, err := os.Open(file)
	if err != nil {
		return err
	}
	defer f.Close()
	if at, err := f.Stat(); err == nil && at.Size() > mostReport {
		return fmt.Errorf("it is larger than %d MB", mostReport>>20)
	}
	type testCase struct {
		class, name string
		called      []string
		secs        float64
	}
	var cases []testCase
	seen := map[[2]string]bool{}
	suite, sum := map[string]float64{}, map[string]float64{}
	in := xml.NewDecoder(f)
	var suites [][]string // what the suites around a case are called, the innermost last
	for {
		t, err := in.Token()
		if err == io.EOF {
			break
		}
		if err != nil {
			return err
		}
		switch t := t.(type) {
		case xml.EndElement:
			if t.Name.Local == "testsuite" && len(suites) > 0 {
				suites = suites[:len(suites)-1]
			}
		case xml.StartElement:
			at := map[string]string{}
			for _, a := range t.Attr {
				at[a.Name.Local] = strings.ReplaceAll(a.Value, `\`, "/")
			}
			switch t.Name.Local {
			case "testsuite":
				if len(suites) == 100 {
					return errors.New("it has suites within suites more than 100 deep")
				}
				suites = append(suites, []string{at["file"], at["filepath"], at["name"]})
				secs, ok := seconds(at["time"])
				if name := given[at["name"]]; ok && name != "" && plain(name) == at["name"] {
					suite[name] += secs
				}
			case "testcase":
				// The name of a test is no path, so test_login in another file
				// is not test_login.py.
				name := at["name"]
				if plain(given[name]) != name {
					name = ""
				}
				called := []string{name, at["file"], at["classname"]}
				for _, s := range slices.Backward(suites) {
					called = append(called, s...)
				}
				secs, ok := seconds(at["time"])
				if !ok {
					continue
				}
				cases = append(cases, testCase{at["classname"], at["name"], called, secs})
				seen[[2]string{at["classname"], at["name"]}] = true
			}
		}
	}
	for _, c := range cases {
		// A test that is part of another, as Go's are, is in its time already.
		outer, _, part := strings.Cut(c.name, "/")
		if part && seen[[2]string{c.class, outer}] {
			continue
		}
		if name := namedBy(c.called, given); name != "" {
			sum[name] += c.secs
		}
	}
	for name, secs := range suite {
		// Go says 0 for a package whose results it had kept.
		if _, ok := sum[name]; secs > 0 || !ok {
			sum[name] = secs
		}
	}
	for name, secs := range sum {
		took[name] += secs
	}
	return nil
}

// seconds is a time as a report has it, such as 1,234.5, or 0,5 where a comma
// stands before the tenths.
func seconds(s string) (float64, bool) {
	comma := ""
	if !strings.Contains(s, ".") {
		comma = "."
	}
	t, err := strconv.ParseFloat(strings.ReplaceAll(s, ",", comma), 64)
	return t, err == nil && t >= 0 && t <= mostSecs
}

// plain is a name as the file of times has it, as ./a/b and a\b are a/b. A
// full path, as jest --listTests has it, is taken from the folder testpilot
// runs in, as that is another one on another machine.
func plain(name string) string {
	if filepath.IsAbs(name) {
		if here, err := os.Getwd(); err == nil {
			if in, err := filepath.Rel(here, name); err == nil && filepath.IsLocal(in) {
				name = in
			}
		}
	}
	return path.Clean(strings.ReplaceAll(name, `\`, "/"))
}

// calledBy is which test a report means by each name that it may use. That is
// the name as given and, for a file, its path with dots and no ending, as
// pytest has it. Playwright and Java leave out the first folders, so the end
// of a path counts too, for the test with the fewest folders before it. Where
// two have as few, it is not known which is meant, and it counts for neither.
func calledBy(names []string) map[string]string {
	given, before := map[string]string{}, map[string]int{}
	for _, name := range names {
		clean := plain(name)
		forms := []string{clean}
		if strings.Contains(clean, "/") || path.Ext(clean) != "" {
			forms = append(forms, strings.ReplaceAll(strings.TrimSuffix(clean, path.Ext(clean)), "/", "."))
		}
		for i, form := range forms {
			for left := 0; form != ""; left++ {
				if n, ok := before[form]; !ok || left < n {
					given[form], before[form] = name, left
				} else if left == n && given[form] != name {
					given[form] = ""
				}
				_, form, _ = strings.Cut(form, []string{"/", "."}[i])
			}
		}
	}
	// A name as it was given is always its own.
	for _, name := range names {
		given[name] = name
	}
	return given
}

// namedBy is the test that one of what a case is called names, as it is, or
// for a class in a file with the class taken off.
func namedBy(called []string, given map[string]string) string {
	for _, c := range called {
		for c != "" {
			if name := given[c]; name != "" {
				return name
			}
			i := strings.LastIndex(c, ".")
			if i < 0 || strings.Contains(c, "/") {
				break
			}
			c = c[:i]
		}
	}
	return ""
}

// secs is a time as people read it, with tenths only where they matter.
func secs(t float64) string {
	if t < 10 {
		return strconv.FormatFloat(t, 'f', 1, 64)
	}
	return strconv.FormatFloat(t, 'f', 0, 64)
}
