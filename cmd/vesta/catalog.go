package main

import (
	"bufio"
	"bytes"
	"context"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/vestahq/vesta/internal/config"
	"github.com/vestahq/vesta/internal/cookbook"
)

// catalogEvery is how often serve looks for a new Cookbook or Registry commit.
const catalogEvery = 10 * time.Second

// loadCatalog reads h's Cookbook and Registries, merges them and checks the result: what serve does at start and on
// every reload.
func loadCatalog(h config.Host) (*cookbook.Catalog, error) {
	return loadCatalogFrom(h.Cookbook, h.Registry, h.Cards)
}

// loadCatalogFrom is loadCatalog for the Cookbook at cookbookDir and the Registries regs.
func loadCatalogFrom(cookbookDir string, regs config.Registries, cards []string) (*cookbook.Catalog, error) {
	_, cat, err := loadMergedFrom(cookbookDir, regs, cards)
	if err != nil {
		return nil, err
	}
	if errs := cat.Check(); len(errs) > 0 {
		return nil, fmt.Errorf("cookbook check failed: %w", errors.Join(errs...))
	}
	return cat, nil
}

// headOf returns dir's HEAD commit. It reads git's files, so the watcher does not fork git every few seconds, and
// asks git itself (gitHead) when the files do not settle it.
func headOf(dir string) (string, error) {
	if head, ok := fileHead(dir); ok {
		return head, nil
	}
	return gitHead(dir)
}

// fileHead resolves dir's HEAD from .git/HEAD, the loose branch ref and packed-refs, with no fork. ok is false when
// anything is unusual (no .git above dir, a GIT_* override, reftable, a symbolic ref chain, an unborn branch), and
// the caller then asks git. dir may be a subdirectory of the repository, and its .git may be a file (a worktree).
func fileHead(dir string) (string, bool) {
	for _, k := range []string{"GIT_DIR", "GIT_COMMON_DIR", "GIT_WORK_TREE"} {
		if os.Getenv(k) != "" {
			return "", false
		}
	}
	gitDir, ok := findGitDir(dir)
	if !ok {
		return "", false
	}
	commonDir := gitDir
	if b, err := os.ReadFile(filepath.Join(gitDir, "commondir")); err == nil {
		commonDir = resolveFrom(gitDir, strings.TrimSpace(string(b)))
	}
	if _, err := os.Stat(filepath.Join(commonDir, "reftable")); err == nil {
		return "", false
	}
	b, err := os.ReadFile(filepath.Join(gitDir, "HEAD"))
	if err != nil {
		return "", false
	}
	line := strings.TrimSpace(string(b))
	ref, symbolic := strings.CutPrefix(line, "ref: ")
	if !symbolic {
		return line, isHash(line)
	}
	ref = strings.TrimSpace(ref)
	if !strings.HasPrefix(ref, "refs/") || strings.Contains(ref, "..") {
		return "", false
	}
	// A branch's own ref lives in the common directory; only HEAD and a few per-worktree refs live in gitDir.
	if b, err := os.ReadFile(filepath.Join(commonDir, filepath.FromSlash(ref))); err == nil {
		h := strings.TrimSpace(string(b))
		return h, isHash(h)
	}
	return packedRef(commonDir, ref)
}

// findGitDir returns the git directory of the repository that contains dir: the .git directory, or the one a .git
// file ("gitdir: path", a worktree) points to. dir's symlinks are resolved first, as git does: a Registry linked into
// a clone elsewhere finds the clone's .git, not the parents of the link.
func findGitDir(dir string) (string, bool) {
	dir, err := filepath.EvalSymlinks(dir)
	if err != nil {
		return "", false
	}
	dir, err = filepath.Abs(dir)
	if err != nil {
		return "", false
	}
	for {
		dotGit := filepath.Join(dir, ".git")
		fi, err := os.Stat(dotGit)
		if err == nil {
			if fi.IsDir() {
				return dotGit, true
			}
			b, err := os.ReadFile(dotGit)
			if err != nil {
				return "", false
			}
			target, ok := strings.CutPrefix(strings.TrimSpace(string(b)), "gitdir: ")
			if !ok {
				return "", false
			}
			return resolveFrom(dir, strings.TrimSpace(target)), true
		}
		if !errors.Is(err, os.ErrNotExist) {
			return "", false
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			return "", false
		}
		dir = parent
	}
}

// resolveFrom makes path absolute against base when it is relative.
func resolveFrom(base, path string) string {
	if filepath.IsAbs(path) {
		return path
	}
	return filepath.Join(base, path)
}

// packedRef finds ref in commonDir's packed-refs.
func packedRef(commonDir, ref string) (string, bool) {
	f, err := os.Open(filepath.Join(commonDir, "packed-refs"))
	if err != nil {
		return "", false
	}
	defer f.Close()
	sc := bufio.NewScanner(f)
	suffix := []byte(" " + ref)
	for sc.Scan() {
		line := sc.Bytes()
		if len(line) == 0 || line[0] == '#' || line[0] == '^' || !bytes.HasSuffix(line, suffix) {
			continue
		}
		if h := string(bytes.TrimSuffix(line, suffix)); isHash(h) {
			return h, true
		}
	}
	return "", false
}

// isHash reports whether s is a full object name (SHA-1 or SHA-256) in lower-case hex.
func isHash(s string) bool {
	if len(s) != 40 && len(s) != 64 {
		return false
	}
	for _, c := range s {
		if !strings.ContainsRune("0123456789abcdef", c) {
			return false
		}
	}
	return true
}

// gitHeadTimeout bounds one git run, as the watcher holds its lock meanwhile.
const gitHeadTimeout = 10 * time.Second

// gitHead returns dir's HEAD commit by running git.
var gitHead = func(dir string) (string, error) {
	ctx, cancel := context.WithTimeout(context.Background(), gitHeadTimeout)
	defer cancel()
	out, err := exec.CommandContext(ctx, "git", "-C", dir, "rev-parse", "HEAD").Output()
	if err != nil {
		return "", fmt.Errorf("git -C %s rev-parse HEAD: %w", dir, err)
	}
	return strings.TrimSpace(string(out)), nil
}

// catalogWatcher swaps the Live Catalog when the HEAD of one of its directories moves and the new Catalog passes
// check (spec "Catalog watcher"). reload swaps it at once, for a handler that has just committed to the Cookbook. One
// load runs at a time.
type catalogWatcher struct {
	mu     sync.Mutex
	dirs   []string
	heads  []string // last HEAD seen per directory; "" for a directory that is not watched
	load   func() (*cookbook.Catalog, error)
	live   *cookbook.Live
	onSwap func()
	good   *lastGood // records the commits of every good Catalog; nil records none
	names  []string  // what each of dirs is called in a Refusal (catalogNames); nil names none
}

// newCatalogWatcher watches dirs from heads, the HEADs read before the Catalog was loaded, so a commit that landed
// since is reloaded by the first check. A nil heads reads them now. A directory that is not a git repository, or a
// missing git, is logged once and not watched.
func newCatalogWatcher(dirs, heads []string, load func() (*cookbook.Catalog, error), live *cookbook.Live, onSwap func()) *catalogWatcher {
	if heads == nil {
		heads = readDirHeads(dirs)
	}
	return &catalogWatcher{dirs: dirs, heads: heads, load: load, live: live, onSwap: onSwap}
}

// readDirHeads returns each directory's HEAD, "" for one that has none (logged once).
func readDirHeads(dirs []string) []string {
	heads := make([]string, len(dirs))
	for i, d := range dirs {
		head, err := headOf(d)
		if err != nil {
			slog.Warn("catalog watch: not watching this directory", "dir", d, "err", err)
			continue
		}
		heads[i] = head
	}
	return heads
}

// check reads the HEADs once and, when one moved, loads and swaps in the new Catalog. It returns whether it swapped.
// A refused commit is not loaded again; the next commit is.
func (w *catalogWatcher) check() bool {
	w.mu.Lock()
	defer w.mu.Unlock()
	next, moved := w.readHeads()
	return moved && w.swap(next) == nil
}

// reload loads and swaps in the Catalog now, and records the HEADs it loaded, so check does not load the same
// commit again. It returns why the new Catalog was refused.
func (w *catalogWatcher) reload() error {
	w.mu.Lock()
	defer w.mu.Unlock()
	next, _ := w.readHeads()
	return w.swap(next)
}

// readHeads returns each watched directory's HEAD now, and whether any differs from the last one recorded.
func (w *catalogWatcher) readHeads() ([]string, bool) {
	next := slices.Clone(w.heads)
	moved := false
	for i, d := range w.dirs {
		if w.heads[i] == "" {
			continue
		}
		head, err := headOf(d)
		if err != nil {
			slog.Warn("catalog watch: read HEAD", "dir", d, "err", err)
			continue
		}
		if head != w.heads[i] {
			next[i], moved = head, true
		}
	}
	return next, moved
}

// swap records next as the HEADs seen, loads the Catalog and swaps it in. next was read before the load, so a commit
// that lands during it is seen as moved by the next check. A Catalog that is refused stays in live as the Refusal,
// with next as its commits, until a good one is swapped in.
func (w *catalogWatcher) swap(next []string) error {
	prev := w.heads
	w.heads = next
	cat, err := w.load()
	if err != nil {
		slog.Error("catalog reload refused", "heads", shortHeads(next), "err", err)
		w.live.Refuse(cookbook.Refusal{Heads: shortHeads(next), Names: w.names, Error: err.Error(), At: time.Now(), Serving: w.serving()})
		return err
	}
	w.good.save(w.dirs, next)
	w.live.Swap(cat)
	slog.Info("catalog reloaded", "from", shortHeads(prev), "to", shortHeads(next))
	if w.onSwap != nil {
		w.onSwap()
	}
	return nil
}

// serving says what serve uses while the Catalog just loaded is refused: what an earlier Refusal said (the last good
// Catalog, or none, after a refused start), else the Catalog that was swapped in before.
func (w *catalogWatcher) serving() string {
	if r := w.live.Refusal(); r != nil {
		return r.Serving
	}
	return "the previous Catalog"
}

// run calls check every interval until ctx ends.
func (w *catalogWatcher) run(ctx context.Context, every time.Duration) {
	t := time.NewTicker(every)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
			w.check()
		}
	}
}

// shortHeads abbreviates commits for logs.
func shortHeads(heads []string) []string {
	out := make([]string, len(heads))
	for i, h := range heads {
		out[i] = h[:min(7, len(h))]
	}
	return out
}
