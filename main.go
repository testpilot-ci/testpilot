// The testpilot command keeps a pool of self-hosted CI runners on machines
// you own or rent. Every runner lives for exactly one job. A slot asks
// GitHub, or another service, for a single-use runner, hands it to a
// backend script that boots a fresh container or virtual machine, waits for
// the job to finish, and then starts over with a new one.
//
// Run testpilot help to learn the rest.
package main

import (
	"bytes"
	"cmp"
	"context"
	"crypto/sha256"
	"embed"
	"encoding/hex"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"os/exec"
	"os/signal"
	"path"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync/atomic"
	"syscall"
	"text/tabwriter"
	"time"
)

// version is set from the release tag at build time, with
// go build -ldflags "-X main.version=0.1.0".
var version = "dev"

//go:embed help
var helpFiles embed.FS

func main() {
	slog.SetDefault(slog.New(slog.NewTextHandler(os.Stderr, nil)))
	cmd, args := "help", os.Args[1:]
	if len(args) > 0 {
		cmd, args = args[0], args[1:]
	}

	known, err := dispatch(cmd, args)
	if !known {
		fmt.Fprintf(os.Stderr, "testpilot has no command %q.\n\n", cmd)
		help(nil)
		os.Exit(2)
	}
	// A command the user ran has said for itself what went wrong.
	if _, ok := err.(*exec.ExitError); err != nil && !ok {
		for line := range strings.Lines(err.Error()) {
			fmt.Fprint(os.Stderr, "testpilot: ", line)
		}
		fmt.Fprintln(os.Stderr)
	}
	os.Exit(status(cmd, err))
}

// dispatch runs one of testpilot's commands, and says whether there is one of
// that name. A command renamed before 1.0.0 says its new name and runs
// nothing.
func dispatch(cmd string, args []string) (known bool, err error) {
	switch cmd {
	case "setup":
		err = setup(args)
	case "run":
		err = runPool(args)
	case "check":
		err = check(args)
	case "config":
		err = showConfig(args)
	case "history":
		err = showHistory(args)
	case "runs":
		err = errors.New("it is testpilot history now")
	case "why":
		err = showWhy(args)
	case "open":
		err = openKept(args)
	case "status":
		err = showStatus(args)
	case "try":
		err = tryCommand(args)
	case "split":
		err = splitCommand(args, os.Stdin, os.Stdout, os.Stderr)
		// PowerShell passes on no status of a program that ended while it was
		// still being sent names, so a step would pass where nothing ran. What
		// is left is read first, unless a person would have to type it.
		if fi, e := os.Stdin.Stat(); err != nil && e == nil && fi.Mode()&os.ModeCharDevice == 0 {
			io.Copy(io.Discard, os.Stdin)
		}
	case "drain":
		err = drainPool(args)
	case "remove":
		err = remove(args, os.Stdin, os.Stdout)
	case "cloud":
		err = cloud(args)
	case "help", "-h", "--help":
		err = help(args)
	case "version", "--version":
		fmt.Println("testpilot", version)
	default:
		return false, nil
	}
	return true, err
}

// status is what testpilot exits with. try, open and split pass on the
// status of what they ran. A failure of their own gets 125, as with timeout
// and docker run, so that nobody takes it for a failed test.
func status(cmd string, err error) int {
	exit, ok := err.(*exec.ExitError)
	switch {
	case err == nil:
		return 0
	case ok:
		return exit.ExitCode()
	case cmd == "try" || cmd == "open" || cmd == "split":
		return 125
	}
	return 1
}

// settingsFor reads the settings files a command was given.
func settingsFor(cmd string, files []string) (config, service, error) {
	if len(files) == 0 {
		return config{}, nil, fmt.Errorf("testpilot %s takes the pool's settings files, such as\n  testpilot %s host.env pools/linux.env", cmd, cmd)
	}
	vars, err := readFiles(files)
	if err != nil {
		return config{}, nil, err
	}
	return load(vars)
}

func runPool(files []string) error {
	cfg, svc, err := settingsFor("run", files)
	if err != nil {
		return err
	}
	if err := checkRoom(cfg); err != nil {
		return err
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	slog.Info("starting", "pool", cfg.Pool, "size", cfg.Size, "labels", cfg.Labels, "run", cfg.Run, "logs", cfg.LogDir)

	go pruneLoop(ctx, cfg)
	if err := newPool(cfg, svc).run(ctx); err != nil {
		return err
	}
	slog.Info("stopped")
	return nil
}

func check(args []string) error {
	boot := len(args) > 0 && args[0] == "--boot"
	if boot {
		args = args[1:]
	}
	cfg, svc, err := settingsFor("check", args)
	if err != nil {
		return err
	}
	if err := checkRoom(cfg); err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	found, err := svc.Check(ctx)
	if err != nil {
		return err
	}
	fmt.Println(found)
	fmt.Printf("Pool %s will keep %d runners labelled %s, started by %s.\n",
		cfg.Pool, cfg.Size, strings.Join(cfg.Labels, ","), cfg.Run)
	if d, ok := svc.(dropper); ok && d.Drops(ctx) {
		if cfg.Size < 2 {
			return errLone
		}
		fmt.Println("The service fails a job when no runner is online, so the last machine online stays until another is.")
	}
	if dir, err := filepath.Abs(cfg.LogDir); err == nil && cfg.LogDir != "" {
		fmt.Printf("Run logs go to %s.\n", dir)
	}
	if boot {
		return bootOne(cfg, svc)
	}
	return nil
}

// bootOne boots one machine and waits for its runner to connect.
// The runner carries only a label no workflow asks for, so it never takes a
// job, and it uses the slot after the pool's last, so it can run beside the
// pool. A service whose runners get jobs whatever their labels are names
// another to make this one.
func bootOne(cfg config, svc service) error {
	if i, ok := svc.(idler); ok {
		svc = i.Idle()
	}
	fmt.Println("\nBooting one machine to see its runner connect. This can take a few minutes.")
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	ctx, cancel := context.WithTimeout(ctx, cmp.Or(cfg.Boot, cfg.Timeout))
	defer cancel()
	name := runnerName(cfg, cfg.Size)
	reg, err := svc.Start(ctx, name, []string{"self-hosted", "testpilot-check"})
	if err != nil {
		return err
	}
	defer svc.Stop(context.WithoutCancel(ctx), reg)

	var ready atomic.Bool
	err = backend(ctx, cfg, name, reg.key, cfg.Size, nil, func(s string) {
		fmt.Printf("[%s] %s\n", name, s)
		if strings.Contains(s, "Listening for Jobs") {
			ready.Store(true)
			cancel()
		}
	})
	if !ready.Load() {
		return fmt.Errorf("the runner never connected. Its output is above.\n%v", err)
	}
	fmt.Println("A machine booted, its runner connected, and both are gone again.")
	return nil
}

func showConfig(files []string) error {
	vars, err := readFiles(files)
	if err != nil {
		return err
	}
	e := env{vars: vars}
	e.renames()
	w := tabwriter.NewWriter(os.Stdout, 0, 4, 3, ' ', 0)
	for _, s := range settings {
		if durations[s.key] != "" {
			e.unit(s.key)
		}
		v := vars[s.key]
		switch {
		case v == "" && s.def == "":
			v = "not set"
		case v == "":
			v = s.def + " (default)"
		}
		fmt.Fprintf(w, "%s\t%s\t%s\n", s.key, v, s.about)
	}
	if e.errs != nil {
		return errors.Join(e.errs...)
	}
	w.Flush()
	fmt.Print(`
Durations take Go syntax such as 90s or 1h30m, or days written as 30d. One
with no unit is refused, unless it is 0. Sizes are bytes, or have KB, MB,
GB or TB after them. Variables that start with SERVICE_ are for the service
alone, and any other, such as IMAGE or CPUS, is passed to the backend. See
testpilot help services and testpilot help backends.
`)
	return nil
}

func showHistory(args []string) error {
	n := 20
	if len(args) > 0 {
		if v, err := strconv.Atoi(args[0]); err == nil {
			if v < 1 {
				return fmt.Errorf("testpilot history takes a number of runs to show, not %d", v)
			}
			n, args = v, args[1:]
		}
	}
	vars, err := readFiles(args)
	if err != nil {
		return err
	}
	dir := logDir(vars)
	runs, err := recentRuns(dir, n)
	if err != nil || len(runs) == 0 {
		fmt.Printf("No runs are recorded in %s yet.\n", dir)
		return nil
	}

	w := tabwriter.NewWriter(os.Stdout, 0, 4, 2, ' ', 0)
	fmt.Fprintln(w, "WHEN\tRUNNER\tPOOL\tRESULT\tREPOSITORY\tJOB\tWAITED\tTOOK")
	for _, r := range runs {
		when, _ := time.Parse(stamp, r.Time)
		result := r.Result
		switch {
		case r.Error != "":
			result = "error"
		case r.Expired:
			result = "expired"
		}
		waited := "-"
		if r.QueueMS != nil {
			waited = (time.Duration(*r.QueueMS) * time.Millisecond).String()
		}
		took := (time.Duration(r.TotalMS) * time.Millisecond).Round(100 * time.Millisecond)
		fmt.Fprintf(w, "%s\t%s\t%s\t%s\t%s\t%s\t%s\t%s\n", when.Local().Format("Jan _2 15:04"),
			r.Runner, r.Pool, cmp.Or(result, "-"), cmp.Or(r.Repository, "-"), cmp.Or(r.Job, "-"), waited, took)
	}
	return w.Flush()
}

func help(args []string) error {
	topic := "testpilot"
	if len(args) > 0 {
		topic = args[0]
	}
	if topic == "config" {
		return showConfig(nil)
	}
	b, err := helpFiles.ReadFile(path.Join("help", topic+".txt"))
	if err != nil || strings.ContainsAny(topic, "/.") || slices.Contains(helpLanguages, topic) {
		return fmt.Errorf("there is no help on %q. Run testpilot help to see the topics.", topic)
	}
	// The file help/es.txt holds the help in Spanish, and so on.
	lang, _, _ := strings.Cut(cmp.Or(os.Getenv("LC_ALL"), os.Getenv("LC_MESSAGES"), os.Getenv("LANG")), ".")
	lang = strings.ReplaceAll(lang, "_", "-")
	short, _, _ := strings.Cut(lang, "-")
	for _, code := range []string{lang, short} {
		if theirs, ok := helpSections(code)[topic]; ok && theirs.mark == helpMark(b) {
			b = []byte(theirs.text)
			break
		}
	}
	os.Stdout.Write(b)
	return nil
}

// helpLanguages are the languages the help is in besides English, in the
// order of the sites' menus. Each is one file, help/CODE.txt.
var helpLanguages = []string{"pt-BR", "es", "ja", "ko", "fr", "de"}

type helpSection struct{ mark, text string }

// helpSections reads a language's file. A section starts with a line of ==,
// the mark of the English it translates, and the topic.
func helpSections(code string) map[string]helpSection {
	found := map[string]helpSection{}
	b, err := helpFiles.ReadFile("help/" + code + ".txt")
	if err != nil || !slices.Contains(helpLanguages, code) {
		return found
	}
	return readSections(b)
}

// readSections reads the sections of a language's file, whose lines may end
// in CR LF, as a checkout on Windows may make them.
func readSections(b []byte) map[string]helpSection {
	found := map[string]helpSection{}
	_, rest, _ := strings.Cut("\n"+string(bytes.ReplaceAll(b, []byte("\r\n"), []byte("\n"))), "\n== ")
	for part := range strings.SplitSeq(rest, "\n== ") {
		head, text, _ := strings.Cut(part, "\n")
		mark, topic, _ := strings.Cut(head, " ")
		found[topic] = helpSection{mark, strings.TrimSuffix(text, "\n") + "\n"}
	}
	return found
}

// helpMark is the first 8 hex digits of the sha256 of a topic's English, so
// a translation of words since changed is known and not shown. Lines that end
// in CR LF are read as ending in LF, so the mark is the same on every system.
func helpMark(english []byte) string {
	sum := sha256.Sum256(bytes.ReplaceAll(english, []byte("\r\n"), []byte("\n")))
	return hex.EncodeToString(sum[:4])
}

// cloud hands the rest of the line to Testpilot Cloud, a program of its own,
// as git does with a command it does not have itself.
func cloud(args []string) error {
	path, err := exec.LookPath("testpilot-cloud")
	if err != nil {
		return fmt.Errorf("testpilot cloud needs Testpilot Cloud, which is not on this computer. Get it at cloud.testpilot.ci")
	}
	cmd := exec.Command(path, args...)
	cmd.Stdin, cmd.Stdout, cmd.Stderr = os.Stdin, os.Stdout, os.Stderr
	return cmd.Run()
}
