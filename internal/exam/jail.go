package exam

import (
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/vestahq/vesta/internal/config"
)

// A jail is what the processes of an Attempt (the Harness, the Exercise's setup) and of the check that grades it see of
// the Host: the Attempt's own directory, read-write; the toolchains they run, read-only; and none of the owner's files,
// so a candidate cannot read the Exercise's fix in the real repo, another clone of it, the Cookbook or Vesta's state
// (ADR 0024). On Linux bubblewrap builds it (jail_linux.go); elsewhere there is none yet (jail_other.go).
type jail struct {
	hide []string // each replaced by an empty directory
	ro   []string // shown again read-only, inside a hidden one
	rw   []string // shown again read-write: the Attempt's directory and the Go build cache
}

// newJail is the jail of the processes that run program (an absolute path, or "" for sh) with env in the directory
// root, at an Exercise whose code is in the repos named by secrets (its path, its url when that is a path, the clone
// the Attempt was made from).
func newJail(root, program string, env []string, secrets []string) jail {
	home, _ := os.UserHomeDir()
	secrets = append(slices.Clone(secrets), config.ConfigDir(), config.StateDir(), config.DataDir())
	hide := []string{home, os.TempDir(), "/tmp", "/var/tmp", "/run"}
	for _, k := range []string{"XDG_RUNTIME_DIR", "XDG_CONFIG_HOME", "XDG_STATE_HOME", "XDG_DATA_HOME", "XDG_CACHE_HOME"} {
		hide = append(hide, os.Getenv(k))
	}
	var cand []string
	for _, p := range append(hide, secrets...) {
		if p = clean(p); p != "" && p != "/" && isDir(p) {
			cand = append(cand, p)
		}
	}
	var j jail
	for _, p := range cand {
		// One inside another is hidden already, and has no place to be mounted on.
		if !slices.ContainsFunc(cand, func(h string) bool { return h != p && inside(p, h) }) {
			j.hide = append(j.hide, p)
		}
	}
	j.hide = sortedSet(j.hide)

	var cleanSecrets []string
	for _, s := range secrets {
		if s = clean(s); s != "" {
			cleanSecrets = append(cleanSecrets, s)
		}
	}
	home = clean(home)
	// forbidden is a path that would show a secret again: the home directory or a directory holding it, a secret, a
	// directory holding one, or a path inside one.
	forbidden := func(p string) bool {
		return p == "/" || home != "" && inside(home, p) ||
			slices.ContainsFunc(cleanSecrets, func(s string) bool { return inside(s, p) || inside(p, s) })
	}
	hidden := func(p string) bool {
		return slices.ContainsFunc(j.hide, func(h string) bool { return inside(p, h) })
	}
	show := func(p string) {
		if p = clean(p); p != "" && hidden(p) && !forbidden(p) && present(p) {
			j.ro = append(j.ro, p)
		}
	}
	// installRoot is where the program in dir is installed: the parent of a bin directory (a prefix with its lib, a
	// node or Go SDK, ~/.bun, ~/.cargo) unless that would show a secret, else dir itself.
	installRoot := func(dir string) string {
		if filepath.Base(dir) == "bin" && !forbidden(filepath.Dir(dir)) {
			return filepath.Dir(dir)
		}
		return dir
	}
	for _, d := range filepath.SplitList(envValue(env, "PATH")) {
		if !filepath.IsAbs(d) {
			continue
		}
		show(installRoot(clean(d)))
		ents, _ := os.ReadDir(d)
		for _, e := range ents {
			if e.Type()&os.ModeSymlink == 0 {
				continue
			}
			if t, err := filepath.EvalSymlinks(filepath.Join(d, e.Name())); err == nil {
				show(installRoot(filepath.Dir(t)))
			}
		}
	}
	if program != "" {
		show(installRoot(filepath.Dir(program)))
		if t, err := filepath.EvalSymlinks(program); err == nil {
			show(installRoot(filepath.Dir(t)))
		}
	}
	for _, k := range []string{"GOROOT", "GOMODCACHE"} {
		show(envValue(env, k))
	}
	for _, p := range filepath.SplitList(envValue(env, "GOPATH")) {
		show(p)
	}
	// /etc/resolv.conf is often a link into /run, which is hidden: the endpoint may be named by a host name.
	if t, err := filepath.EvalSymlinks("/etc/resolv.conf"); err == nil {
		show(filepath.Dir(t))
	}
	j.ro = sortedSet(j.ro)

	j.rw = []string{clean(root)}
	if c := clean(envValue(env, "GOCACHE")); c != "" && hidden(c) && !forbidden(c) && os.MkdirAll(c, 0o755) == nil {
		j.rw = append(j.rw, c)
	}
	return j
}

// secretsOf are the paths that hold the code of x: its repo's path, its url when that is a local path, and source.
func secretsOf(x Exercise, source string) []string {
	s := []string{x.Repo.Path, source}
	if filepath.IsAbs(x.Repo.URL) {
		s = append(s, x.Repo.URL)
	}
	return s
}

// clean is p made absolute with its links resolved where it exists, or "" for no path.
func clean(p string) string {
	if p == "" || !filepath.IsAbs(p) {
		return ""
	}
	p = filepath.Clean(p)
	if r, err := filepath.EvalSymlinks(p); err == nil {
		return r
	}
	return p
}

// inside reports whether p is dir or inside it.
func inside(p, dir string) bool {
	return p == dir || dir == "/" || strings.HasPrefix(p, strings.TrimSuffix(dir, "/")+"/")
}

func isDir(p string) bool {
	st, err := os.Stat(p)
	return err == nil && st.IsDir()
}

func present(p string) bool {
	_, err := os.Stat(p)
	return err == nil
}

// envValue is the last value of k in env, "" when it has none.
func envValue(env []string, k string) string {
	for i := len(env) - 1; i >= 0; i-- {
		if v, ok := strings.CutPrefix(env[i], k+"="); ok {
			return v
		}
	}
	return ""
}

// sortedSet is ps once each, outer paths before the paths inside them.
func sortedSet(ps []string) []string {
	slices.Sort(ps)
	return slices.Compact(ps)
}
