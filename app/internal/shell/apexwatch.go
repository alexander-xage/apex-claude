package shell

import (
	"fmt"
	"hash/fnv"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"sync"
	"time"

	"apex/internal/config"
	"apex/internal/layout"
)

// WatchRepo starts watching a repo's .apex/ state for changes made outside the app (the CLI, an agent) and returns
// its root. Watches are counted: each WatchRepo needs one UnwatchRepo. The watcher only stats files.
func (s *ApexService) WatchRepo(repoPath string) (string, error) {
	r, err := s.resolve(repoPath)
	if err != nil {
		return "", err
	}
	s.watch.add(r.root)
	return r.root, nil
}

// UnwatchRepo drops one watch of a repo.
func (s *ApexService) UnwatchRepo(repoPath string) error {
	r, err := s.resolve(repoPath)
	if err != nil {
		return err
	}
	s.watch.remove(r.root)
	return nil
}

// repoPrint fingerprints a repo's ledger files, worker manifests, and static config file by name, size and mtime.
type repoPrint struct{ ledger, workers, config uint64 }

func fingerprint(root string) repoPrint {
	var p repoPrint
	h := fnv.New64a()
	var ledgerDirs []string
	lay, _, cfgPath, cfgErr := layout.ForRepoChecked(root)
	if cfgErr == nil {
		ledgerDirs = append(ledgerDirs, filepath.Join(lay.StateDir(root), "ledger"))
	}
	for _, defLay := range []layout.Layout{layout.Apex, layout.Legacy} {
		d := filepath.Join(root, defLay.State, "ledger")
		if !slices.Contains(ledgerDirs, d) {
			ledgerDirs = append(ledgerDirs, d)
		}
	}
	for _, dir := range ledgerDirs {
		// agent/NNN.md, or agent/<ticket>/NNN.md on a per-ticket ledger; the markers count too.
		_ = filepath.WalkDir(dir, func(path string, d fs.DirEntry, err error) error {
			if err != nil {
				return nil
			}
			rel, _ := filepath.Rel(dir, path)
			if d.IsDir() {
				if rel != "." && depth(rel) > 2 {
					return filepath.SkipDir
				}
				return nil
			}
			if info, err := d.Info(); err == nil {
				fmt.Fprintf(h, "%s\x00%d\x00%d\x00", rel, info.Size(), info.ModTime().UnixNano())
			}
			return nil
		})
		fmt.Fprintf(h, "|")
	}
	p.ledger = h.Sum64()

	h.Reset()
	dir := layout.Workers(root)
	if fi, err := os.Stat(dir); err == nil && fi.IsDir() {
		fmt.Fprint(h, "enabled\x00")
		entries, _ := os.ReadDir(dir)
		names := make([]string, 0, len(entries))
		for _, e := range entries {
			if !e.IsDir() && filepath.Ext(e.Name()) == ".json" {
				names = append(names, e.Name())
			}
		}
		sort.Strings(names)
		for _, n := range names {
			if info, err := os.Stat(filepath.Join(dir, n)); err == nil {
				fmt.Fprintf(h, "%s\x00%d\x00%d\x00", n, info.Size(), info.ModTime().UnixNano())
			}
		}
	}
	p.workers = h.Sum64()

	h.Reset()
	if cfgPath == "" {
		cfgPath, _ = config.Find(root)
	}
	if cfgPath != "" {
		if info, err := os.Lstat(cfgPath); err == nil {
			fmt.Fprintf(h, "%s\x00%d\x00%d\x00", cfgPath, info.Size(), info.ModTime().UnixNano())
		}
	}
	p.config = h.Sum64()
	return p
}

func depth(rel string) int {
	n := 1
	for _, c := range rel {
		if c == filepath.Separator {
			n++
		}
	}
	return n
}

// apexWatcher polls the fingerprints of watched roots and reports changes through notify.
//
// Locking: mu guards refs, prints and the lifecycle fields; it is never held while fingerprinting or notifying.
type apexWatcher struct {
	interval time.Duration
	notify   func(root string, scope ApexScope)

	mu      sync.Mutex
	refs    map[string]int
	prints  map[string]repoPrint
	started bool
	closed  bool
	stop    chan struct{}
	done    chan struct{}
}

func newApexWatcher(interval time.Duration, notify func(string, ApexScope)) *apexWatcher {
	return &apexWatcher{interval: interval, notify: notify, refs: map[string]int{}, prints: map[string]repoPrint{},
		stop: make(chan struct{}), done: make(chan struct{})}
}

func (w *apexWatcher) add(root string) {
	p := fingerprint(root)
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.closed {
		return
	}
	w.refs[root]++
	if w.refs[root] == 1 {
		w.prints[root] = p
	}
	if !w.started {
		w.started = true
		go w.loop()
	}
}

func (w *apexWatcher) remove(root string) {
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.refs[root] <= 1 {
		delete(w.refs, root)
		delete(w.prints, root)
		return
	}
	w.refs[root]--
}

// refresh takes a watched root's fingerprint now, after the app changed it, so the change is not reported twice.
func (w *apexWatcher) refresh(root string) {
	w.mu.Lock()
	watched := w.refs[root] > 0
	w.mu.Unlock()
	if !watched {
		return
	}
	p := fingerprint(root)
	w.mu.Lock()
	if w.refs[root] > 0 {
		w.prints[root] = p
	}
	w.mu.Unlock()
}

func (w *apexWatcher) shutdown() {
	w.mu.Lock()
	if w.closed {
		w.mu.Unlock()
		return
	}
	w.closed = true
	started := w.started
	close(w.stop)
	w.mu.Unlock()
	if started {
		<-w.done
	}
}

func (w *apexWatcher) loop() {
	defer close(w.done)
	t := time.NewTicker(w.interval)
	defer t.Stop()
	for {
		select {
		case <-w.stop:
			return
		case <-t.C:
			w.poll()
		}
	}
}

func (w *apexWatcher) poll() {
	w.mu.Lock()
	roots := make([]string, 0, len(w.refs))
	for r := range w.refs {
		roots = append(roots, r)
	}
	w.mu.Unlock()
	sort.Strings(roots)
	for _, root := range roots {
		p := fingerprint(root)
		w.mu.Lock()
		old, watched := w.prints[root]
		if watched && !w.closed {
			w.prints[root] = p
		}
		closed := w.closed
		w.mu.Unlock()
		if !watched || closed || old == p {
			continue
		}
		scope := ScopeAll
		switch {
		case old.config != p.config:
			scope = ScopeAll
		case old.ledger == p.ledger:
			scope = ScopeWorkers
		case old.workers == p.workers:
			scope = ScopeLedger
		}
		w.notify(root, scope)
	}
}
