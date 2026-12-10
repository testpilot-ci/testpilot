package main

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"text/tabwriter"
	"time"
)

// A pool keeps its slots filled with runners. While it runs it listens on
// LOG_DIR/<pool>.sock, where testpilot status and testpilot drain reach it.
type pool struct {
	cfg config
	svc service

	// A pool that is draining takes no new jobs, and stops once the ones it
	// has are done.
	draining context.Context
	drain    context.CancelFunc

	mu    sync.Mutex
	slots []slot

	tidying sync.WaitGroup // after runners that are gone
}

// A slot is what one runner is doing, as testpilot status shows it.
type slot struct {
	Pool   string    `json:"pool"`
	Slot   int       `json:"slot"`
	State  string    `json:"state"`
	Since  time.Time `json:"since"`
	Runner string    `json:"runner"`
	Job    string    `json:"job"`
}

func newPool(cfg config, svc service) *pool {
	p := &pool{cfg: cfg, svc: svc, slots: make([]slot, cfg.Size)}
	p.draining, p.drain = context.WithCancel(context.Background())
	return p
}

func (p *pool) set(n int, s slot) {
	s.Pool, s.Slot = p.cfg.Pool, n
	p.mu.Lock()
	p.slots[n] = s
	p.mu.Unlock()
}

func (p *pool) get() []slot {
	p.mu.Lock()
	defer p.mu.Unlock()
	return slices.Clone(p.slots)
}

// run keeps every slot filled until ctx is cancelled or the pool drains.
func (p *pool) run(ctx context.Context) {
	if l, err := p.listen(); err != nil {
		slog.Warn("testpilot status and drain cannot reach this pool", "err", err)
	} else if l != nil {
		defer l.Close()
		go p.serve(l)
	}
	var wg sync.WaitGroup
	for n := range p.cfg.Size {
		wg.Go(func() { p.keepAlive(ctx, n) })
	}
	wg.Wait()
	p.tidying.Wait()
}

func (p *pool) listen() (net.Listener, error) {
	if p.cfg.LogDir == "" {
		return nil, nil
	}
	path := socket(p.cfg.LogDir, p.cfg.Pool)
	if c, err := net.Dial("unix", path); err == nil {
		c.Close()
		return nil, fmt.Errorf("a pool named %s is already running", p.cfg.Pool)
	}
	// One that was killed leaves its socket behind.
	os.Remove(path)
	l, err := net.Listen("unix", path)
	if err != nil {
		return nil, err
	}
	return l, os.Chmod(path, 0o600)
}

// serve answers each connection with the pool's slots, in JSON. One that
// asks the pool to drain stays open until the pool is gone.
func (p *pool) serve(l net.Listener) {
	for {
		c, err := l.Accept()
		if err != nil {
			return
		}
		go func() {
			word, _ := bufio.NewReader(c).ReadString('\n')
			if word == "drain\n" {
				slog.Info("draining", "pool", p.cfg.Pool)
				p.drain()
			}
			json.NewEncoder(c).Encode(p.get())
			if word != "drain\n" {
				c.Close()
			}
		}()
	}
}

func socket(dir, pool string) string { return filepath.Join(dir, pool+".sock") }

// ask sends one word to a running pool. The connection is the caller's to
// close.
func ask(path, word string) (net.Conn, []slot, error) {
	c, err := net.Dial("unix", path)
	if err != nil {
		return nil, nil, err
	}
	var slots []slot
	fmt.Fprintln(c, word)
	if err := json.NewDecoder(c).Decode(&slots); err != nil {
		c.Close()
		return nil, nil, err
	}
	return c, slots, nil
}

func showStatus(files []string) error {
	asJSON := len(files) > 0 && files[0] == "--json"
	if asJSON {
		files = files[1:]
	}
	vars, err := readFiles(files)
	if err != nil {
		return err
	}
	dir := logDir(vars)
	entries, err := os.ReadDir(dir)
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	w := tabwriter.NewWriter(os.Stdout, 0, 4, 2, ' ', 0)
	found := false
	for _, e := range entries {
		name, ok := strings.CutSuffix(e.Name(), ".sock")
		if !ok {
			continue
		}
		c, slots, err := ask(socket(dir, name), "status")
		if errors.Is(err, os.ErrPermission) {
			return err
		} else if err != nil {
			continue // it is no longer running
		}
		c.Close()
		if asJSON {
			for _, s := range slots {
				json.NewEncoder(os.Stdout).Encode(s)
			}
			continue
		}
		if !found {
			fmt.Fprintln(w, "POOL\tSLOT\tSTATE\tFOR\tRUNNER\tJOB")
			found = true
		}
		for _, s := range slots {
			fmt.Fprintf(w, "%s\t%d\t%s\t%s\t%s\t%s\n", s.Pool, s.Slot, s.State, time.Since(s.Since).Round(time.Second), s.Runner, s.Job)
		}
	}
	if !found && !asJSON {
		fmt.Printf("No pools are running with their logs in %s.\n", dir)
	}
	return w.Flush()
}

func drainPool(files []string) error {
	if len(files) == 0 {
		return errors.New("testpilot drain takes the pool's settings files, such as\n  testpilot drain host.env pools/linux.env")
	}
	vars, err := readFiles(files)
	if err != nil {
		return err
	}
	name, dir := vars["POOL"], logDir(vars)
	c, slots, err := ask(socket(dir, name), "drain")
	if errors.Is(err, os.ErrPermission) {
		return err
	} else if err != nil {
		return fmt.Errorf("no pool named %q is running with its logs in %s", name, dir)
	}
	defer c.Close()
	busy := 0
	for _, s := range slots {
		if s.State == "busy" {
			busy++
		}
	}
	fmt.Printf("Pool %s takes no more jobs, and has %d left to finish.\n", name, busy)
	io.Copy(io.Discard, c)
	fmt.Printf("Pool %s has drained.\n", name)
	return nil
}
