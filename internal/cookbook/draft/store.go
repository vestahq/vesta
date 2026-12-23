package draft

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io/fs"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/vestahq/vesta/internal/atomicfile"
	"github.com/vestahq/vesta/internal/cookbook"
)

// pushTimeout bounds each git network call (push, pull), which waits on the remote.
const pushTimeout = 20 * time.Second

// Store writes Drafts into one Cookbook checkout, commits them and pushes. Saves and deletes commit one at a time,
// and finish even when the request that asked for them goes away. A push waits on the network, so it runs outside
// the commit lock; pushes run one at a time.
type Store struct {
	Dir string

	mu     sync.Mutex // commits, and a rebase of the checkout
	pushMu sync.Mutex // one push at a time; taken before mu, never after
}

// Save writes p's file, commits that one path and pushes. A Plan that already exists, or whose file already holds
// the same bytes, commits nothing but still pushes a commit the branch is ahead by (a save whose push failed); a
// conflicting Plan, or a file on disk with other content, is ErrConflict. A failed commit unstages and removes the
// file again. pushErr is the push's failure; the commit stays.
func (s *Store) Save(ctx context.Context, p Plan) (pushErr, err error) {
	if p.Conflict != "" {
		return nil, fmt.Errorf("%w: %s", ErrConflict, p.Conflict)
	}
	ctx = context.WithoutCancel(ctx)
	if !p.Exists {
		if err := s.commitDraft(ctx, p); err != nil {
			return nil, err
		}
	}
	_, pushErr = s.push(ctx)
	return pushErr, nil
}

// commitDraft writes and commits p's file under the commit lock.
func (s *Store) commitDraft(ctx context.Context, p Plan) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	abs := filepath.Join(s.Dir, filepath.FromSlash(p.Path))
	have, err := os.ReadFile(abs)
	existed := err == nil
	switch {
	case existed && !bytes.Equal(have, p.File):
		return fmt.Errorf("%w: %s is already in the Cookbook", ErrConflict, p.Path)
	case err != nil && !errors.Is(err, fs.ErrNotExist):
		return err
	}
	if existed {
		// The same bytes: nothing to commit when git already has them.
		if out, err := s.gitOut(ctx, "status", "--porcelain", "--", p.Path); err == nil && out == "" {
			return nil
		}
	} else {
		if err := os.MkdirAll(filepath.Dir(abs), 0o755); err != nil {
			return err
		}
		if err := atomicfile.Write(abs, p.File, 0o644); err != nil {
			return err
		}
	}
	msg := "Draft " + p.ID + ": " + describeDraft(p)
	err = s.git(ctx, "add", "--", p.Path)
	if err == nil {
		err = s.git(ctx, "commit", "-q", "-m", msg, "--", p.Path)
	}
	if err != nil {
		_ = s.git(ctx, "reset", "-q", "--", p.Path)
		if !existed {
			_ = os.Remove(abs)
		}
		return err
	}
	return nil
}

// Delete removes the Cookbook Draft id, commits the removal and pushes. A recipe that is not a Draft in the Cookbook
// is ErrNotFound; a Draft an alias points at is ErrConflict, because the Catalog would then fail its check.
func (s *Store) Delete(ctx context.Context, c *cookbook.Catalog, id string) (pushErr, err error) {
	i := slices.IndexFunc(c.Recipes, func(r cookbook.Recipe) bool {
		return r.ID == id && r.Source == "cookbook" && r.Draft
	})
	if i < 0 {
		return nil, fmt.Errorf("%w: %s is not a Draft in the Cookbook", ErrNotFound, id)
	}
	if alias := c.AliasFor(id); alias != "" {
		return nil, fmt.Errorf("%w: alias %s points at %s; point it elsewhere first", ErrConflict, alias, id)
	}
	rel := c.Recipes[i].Path
	ctx = context.WithoutCancel(ctx)
	if err := s.removeDraft(ctx, id, rel); err != nil {
		return nil, err
	}
	_, pushErr = s.push(ctx)
	return pushErr, nil
}

// removeDraft removes and commits the file rel under the commit lock.
func (s *Store) removeDraft(ctx context.Context, id, rel string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := s.git(ctx, "rm", "-q", "--", rel); err != nil {
		return err
	}
	if err := s.git(ctx, "commit", "-q", "-m", "Remove Draft "+id, "--", rel); err != nil {
		_ = s.git(ctx, "reset", "-q", "--", rel)
		_ = s.git(ctx, "checkout", "-q", "--", rel)
		return err
	}
	return nil
}

// push pushes the checkout's branch to its upstream, without prompting for credentials. It does nothing when the
// branch is not ahead. A push the remote rejects because it has newer commits is retried once after `git pull
// --rebase --autostash`; a rebase that conflicts is aborted and is the failure, and so is uncommitted work that does
// not come back onto the rebased branch (it stays in a stash). rebased says the commits were rewritten, so a sha
// taken before the push is gone. The error is one short line.
func (s *Store) push(ctx context.Context) (rebased bool, err error) {
	s.pushMu.Lock()
	defer s.pushMu.Unlock()
	if n, err := s.gitOut(ctx, "rev-list", "--count", "@{u}..HEAD"); err == nil && n == "0" {
		return false, nil
	}
	err = s.gitTimed(ctx, "push", "-q")
	if err == nil || !rejected(err) {
		return false, shortGit(err)
	}
	if err := s.rebase(ctx); err != nil {
		return false, err
	}
	return true, shortGit(s.gitTimed(ctx, "push", "-q"))
}

// rebase puts the checkout's commits on top of the remote's, keeping uncommitted work aside meanwhile. On a conflict
// it aborts, so the checkout is as it was. `git pull --autostash` exits 0 when putting the stash back conflicts,
// leaving markers in tracked files; then the checkout is reset to the rebased branch (the commits stay, the work is
// in the stash) and the error names the stash and the files.
func (s *Store) rebase(ctx context.Context) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	err := s.gitTimed(ctx, "pull", "-q", "--rebase", "--autostash")
	if err == nil {
		out, uerr := s.gitOut(ctx, "ls-files", "-u")
		if uerr != nil || out == "" {
			return uerr
		}
		var files []string
		for _, l := range strings.Split(out, "\n") {
			if _, name, ok := strings.Cut(l, "\t"); ok && !slices.Contains(files, name) {
				files = append(files, name)
			}
		}
		stash, _ := s.gitOut(ctx, "rev-parse", "--short", "refs/stash")
		if rerr := s.git(ctx, "reset", "-q", "--hard", "HEAD"); rerr != nil {
			return shortGit(rerr)
		}
		return fmt.Errorf("your uncommitted changes to %s conflict with the remote's; they are kept in stash %s (git stash pop in the Cookbook), the commit is local",
			strings.Join(files, ", "), stash)
	}
	if s.git(ctx, "rebase", "--abort") == nil {
		return errors.New("the remote has newer commits and rebasing onto them conflicts; pull and resolve in the Cookbook")
	}
	return shortGit(err)
}

// gitTimed runs git with the network deadline.
func (s *Store) gitTimed(ctx context.Context, args ...string) error {
	ctx, cancel := context.WithTimeout(ctx, pushTimeout)
	defer cancel()
	return s.git(ctx, args...)
}

// gitError is a failed git command with its output.
type gitError struct {
	args string
	err  error
	out  string
}

func (e *gitError) Error() string { return fmt.Sprintf("git %s: %v: %s", e.args, e.err, e.out) }
func (e *gitError) Unwrap() error { return e.err }

// rejected reports whether git refused a push because the remote has commits the checkout lacks.
func rejected(err error) bool {
	var g *gitError
	if !errors.As(err, &g) {
		return false
	}
	return strings.Contains(g.out, "non-fast-forward") || strings.Contains(g.out, "fetch first") ||
		strings.Contains(g.out, "[rejected]")
}

// shortGit is err as one line a person can read: git's "fatal:" or "error:" line, else its last line.
func shortGit(err error) error {
	var g *gitError
	if err == nil || !errors.As(err, &g) {
		return err
	}
	lines := strings.Split(g.out, "\n")
	for _, l := range lines {
		if l = strings.TrimSpace(l); strings.HasPrefix(l, "fatal:") || strings.HasPrefix(l, "error:") {
			return errors.New(l)
		}
	}
	if l := strings.TrimSpace(lines[len(lines)-1]); l != "" {
		return errors.New(l)
	}
	return fmt.Errorf("git %s: %v", g.args, g.err)
}

// Commit writes data to the Cookbook file rel (a slash path inside the checkout), commits that one path with msg and
// pushes. A file that already holds data commits nothing (commit is "") but still pushes what the branch is ahead
// by. A failed commit unstages the path and puts its
// previous content back. pushErr is the push's failure; the commit stays.
func (s *Store) Commit(ctx context.Context, rel string, data []byte, msg string) (commit string, pushErr, err error) {
	if !filepath.IsLocal(filepath.FromSlash(rel)) {
		return "", nil, fmt.Errorf("%w: %s is outside the Cookbook", ErrInvalid, rel)
	}
	ctx = context.WithoutCancel(ctx)
	commit, err = s.commitFile(ctx, rel, data, msg)
	if err != nil {
		return "", nil, err
	}
	rebased, pushErr := s.push(ctx)
	if rebased && commit != "" {
		// The rebase rewrote the commit: name the one now on the branch.
		subject, _, _ := strings.Cut(msg, "\n")
		if now, err := s.gitOut(ctx, "log", "-1", "--format=%H", "--fixed-strings", "--grep="+subject, "--", rel); err == nil && now != "" {
			commit = now
		}
	}
	return commit, pushErr, nil
}

// Uncommitted reports whether the Cookbook file rel (a slash path inside the checkout) differs from HEAD, staged or
// not, or is untracked, and gives git's diff of it against HEAD (empty for an untracked file).
func (s *Store) Uncommitted(ctx context.Context, rel string) (dirty bool, diff string, err error) {
	if !filepath.IsLocal(filepath.FromSlash(rel)) {
		return false, "", fmt.Errorf("%w: %s is outside the Cookbook", ErrInvalid, rel)
	}
	status, err := s.gitOut(ctx, "status", "--porcelain", "--", rel)
	if err != nil || status == "" {
		return false, "", shortGit(err)
	}
	diff, _ = s.gitOut(ctx, "diff", "HEAD", "--", rel)
	return true, diff, nil
}

// Head is the commit the Cookbook's checkout is on, in full.
func (s *Store) Head(ctx context.Context) (string, error) {
	return s.gitOut(ctx, "rev-parse", "HEAD")
}

// commitFile is Commit without the push: it returns "" when the file already holds data.
func (s *Store) commitFile(ctx context.Context, rel string, data []byte, msg string) (string, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	abs := filepath.Join(s.Dir, filepath.FromSlash(rel))
	before, err := os.ReadFile(abs)
	existed := err == nil
	switch {
	case existed && bytes.Equal(before, data):
		return "", nil
	case err != nil && !errors.Is(err, fs.ErrNotExist):
		return "", err
	}
	if err := os.MkdirAll(filepath.Dir(abs), 0o755); err != nil {
		return "", err
	}
	if err := atomicfile.Write(abs, data, 0o644); err != nil {
		return "", err
	}
	_, err = s.gitOut(ctx, "add", "--", rel)
	if err == nil {
		_, err = s.gitOut(ctx, "commit", "-q", "-m", msg, "--", rel)
	}
	if err != nil {
		_ = s.git(ctx, "reset", "-q", "--", rel)
		if existed {
			_ = atomicfile.Write(abs, before, 0o644)
		} else {
			_ = os.Remove(abs)
		}
		return "", err
	}
	return s.gitOut(ctx, "rev-parse", "HEAD")
}

// git runs git in the checkout. Its error carries git's output.
func (s *Store) git(ctx context.Context, args ...string) error {
	_, err := s.gitOut(ctx, args...)
	return err
}

// gitOut runs git in the checkout and returns its trimmed output. Its error carries git's output.
func (s *Store) gitOut(ctx context.Context, args ...string) (string, error) {
	cmd := exec.CommandContext(ctx, "git", append([]string{"-C", s.Dir}, args...)...)
	cmd.Env = append(os.Environ(), "GIT_TERMINAL_PROMPT=0")
	out, err := cmd.CombinedOutput()
	if err != nil {
		return "", &gitError{args: strings.Join(args, " "), err: err, out: strings.TrimSpace(string(out))}
	}
	return strings.TrimSpace(string(out)), nil
}

// describeDraft is a commit message's summary of a Draft's settings and adapter: "ctx=131072, kv=q8_0", "profile
// defaults", or either followed by "; LoRA org/repo/path".
func describeDraft(p Plan) string {
	text := "profile defaults"
	if len(p.Set) > 0 {
		parts := make([]string, 0, len(p.Set))
		for _, k := range slices.Sorted(maps.Keys(p.Set)) {
			parts = append(parts, fmt.Sprintf("%s=%v", k, p.Set[k]))
		}
		text = strings.Join(parts, ", ")
	}
	if a := p.Recipe.Adapter; a != nil {
		repo, _, _ := strings.Cut(a.Weights, "@")
		text += "; LoRA " + repo + "/" + a.Path
	}
	return text
}
