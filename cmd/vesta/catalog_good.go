package main

import (
	"archive/tar"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/vestahq/vesta/internal/atomicfile"
	"github.com/vestahq/vesta/internal/config"
	"github.com/vestahq/vesta/internal/cookbook"
)

// lastGood remembers, in one file of the state directory, the commits of the Cookbook and the Registry that loaded
// and passed Check last, keyed by directory. A start that finds the Catalog refused loads those commits instead
// (restore), so a bad pull followed by a reboot or a deploy does not take the endpoint down.
type lastGood struct{ file string }

// save records heads, as read before the Catalog was loaded, for dirs. A directory with no HEAD (not a repository) is
// not recorded: restore reads it as it is. It is nil-safe, and a failure is logged, never fatal.
func (g *lastGood) save(dirs, heads []string) {
	if g == nil || g.file == "" {
		return
	}
	rec := map[string]string{}
	for i, d := range dirs {
		if heads[i] != "" {
			rec[d] = heads[i]
		}
	}
	b, err := json.Marshal(rec)
	if err == nil {
		err = atomicfile.Write(g.file, b, 0o644)
	}
	if err != nil {
		slog.Warn("catalog: could not record the last good commits", "file", g.file, "err", err)
	}
}

// restore loads the Catalog of the commits recorded for cookbookDir and the Registries regs. Each recorded commit is
// extracted from git into a temporary directory removed on return; a directory with none recorded is read in place.
// It returns the short commits it used (one per directory, "" for a directory read in place).
func (g *lastGood) restore(cookbookDir string, regs config.Registries, cards []string) (*cookbook.Catalog, []string, error) {
	if g == nil || g.file == "" {
		return nil, nil, errors.New("no last good Catalog is recorded")
	}
	b, err := os.ReadFile(g.file)
	if err != nil {
		return nil, nil, fmt.Errorf("no last good Catalog is recorded: %w", err)
	}
	var rec map[string]string
	if err := json.Unmarshal(b, &rec); err != nil {
		return nil, nil, fmt.Errorf("last good record %s: %w", g.file, err)
	}
	tmp, err := os.MkdirTemp("", "vesta-lastgood-")
	if err != nil {
		return nil, nil, err
	}
	defer os.RemoveAll(tmp)
	dirs := append([]string{cookbookDir}, regs.Dirs()...)
	used := make([]string, len(dirs))
	for i, d := range dirs {
		head := rec[d]
		if head == "" {
			continue
		}
		dest := filepath.Join(tmp, fmt.Sprint(i))
		if err := exportTree(d, head, dest); err != nil {
			return nil, nil, err
		}
		dirs[i], used[i] = dest, head
	}
	restored := slices.Clone(regs)
	for i := range restored {
		restored[i].Path = dirs[i+1]
	}
	cat, err := loadCatalogFrom(dirs[0], restored, cards)
	if err != nil {
		return nil, nil, fmt.Errorf("the last good commits no longer load: %w", err)
	}
	return cat, shortHeads(used), nil
}

// exportTree writes the files of commit, under the directory dir is in its repository, into dest. dir may be a
// subdirectory of the repository (a Registry clone's registry/); dest then holds that subdirectory's files.
func exportTree(dir, commit, dest string) error {
	// archive limits itself to the directory it runs in, so it runs at the top and names dir's path as a tree.
	loc, err := exec.Command("git", "-C", dir, "rev-parse", "--show-toplevel", "--show-prefix").Output()
	if err != nil {
		return fmt.Errorf("git -C %s rev-parse --show-prefix: %w", dir, err)
	}
	top, prefix, _ := strings.Cut(strings.TrimRight(string(loc), "\n"), "\n")
	cmd := exec.Command("git", "-C", top, "archive", "--format=tar", commit+":"+prefix)
	var stderr strings.Builder
	cmd.Stderr = &stderr
	out, err := cmd.StdoutPipe()
	if err != nil {
		return err
	}
	if err := cmd.Start(); err != nil {
		return fmt.Errorf("git archive: %w", err)
	}
	xerr := untar(out, dest)
	_, _ = io.Copy(io.Discard, out)
	if err := cmd.Wait(); err != nil {
		return fmt.Errorf("git archive %s in %s: %w: %s", commit, dir, err, strings.TrimSpace(stderr.String()))
	}
	return xerr
}

// untar extracts the directories and regular files of a tar stream under dest. Other entries (symlinks, the pax
// header git writes) are skipped; a name that would leave dest is refused.
func untar(r io.Reader, dest string) error {
	if err := os.MkdirAll(dest, 0o755); err != nil {
		return err
	}
	tr := tar.NewReader(r)
	for {
		h, err := tr.Next()
		if errors.Is(err, io.EOF) {
			return nil
		}
		if err != nil {
			return err
		}
		path := filepath.Join(dest, filepath.FromSlash(h.Name))
		if path != dest && !strings.HasPrefix(path, dest+string(filepath.Separator)) {
			return fmt.Errorf("archive entry %q leaves the directory", h.Name)
		}
		switch h.Typeflag {
		case tar.TypeDir:
			err = os.MkdirAll(path, 0o755)
		case tar.TypeReg:
			err = writeEntry(path, tr)
		}
		if err != nil {
			return err
		}
	}
}

func writeEntry(path string, r io.Reader) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	f, err := os.Create(path)
	if err != nil {
		return err
	}
	_, err = io.Copy(f, r)
	return errors.Join(err, f.Close())
}

// startCatalog is the Catalog serve starts with. It reads the HEADs first and returns them for the watcher, so a
// commit that lands during the start is loaded by its first check. A Catalog that loads and passes Check is recorded
// as the last good one. Otherwise serve still starts, and the returned Refusal says why: with the last good Catalog
// when one is recorded and still loads, else with an empty one (no recipes). The refusal is nil for a good Catalog.
func startCatalog(h config.Host, good *lastGood) (cat *cookbook.Catalog, heads []string, refusal *cookbook.Refusal) {
	dirs, names := catalogDirs(h), catalogNames(h)
	heads = readDirHeads(dirs)
	cat, err := loadCatalog(h)
	if err == nil {
		good.save(dirs, heads)
		return cat, heads, nil
	}
	refusal = &cookbook.Refusal{Heads: shortHeads(heads), Names: names, Error: err.Error(), At: time.Now()}
	prev, used, rerr := good.restore(h.Cookbook, h.Registry, h.Cards)
	if rerr == nil {
		slog.Error("catalog refused at start; serving the last good Catalog", "heads", refusal.Heads, "good", used, "err", err)
		refusal.Serving = "the last good Catalog (" + commitList(names, used) + ")"
		return prev, heads, refusal
	}
	slog.Error("catalog refused at start; serving no recipes", "heads", refusal.Heads, "err", err, "last_good", rerr)
	refusal.Serving = "an empty Catalog, no recipes (" + rerr.Error() + ")"
	return cookbook.Merge(&cookbook.Catalog{}, &cookbook.Catalog{}), heads, refusal
}

// commitList names the short commits that are not empty, Cookbook first, each with the name of its directory; names
// is the Cookbook and the Registries, as a Refusal has it. A Refusal of an older Host has none: its heads are the
// Cookbook's and the Registry's.
func commitList(names, heads []string) string {
	if names == nil {
		names = []string{config.CookbookSource, config.DefaultRegistryName}
	}
	var out []string
	for i, h := range heads {
		if h != "" && i < len(names) {
			out = append(out, names[i]+" "+h)
		}
	}
	return strings.Join(out, ", ")
}

// refusalSummary is the Refusal in one line: which commits, when, why (the first problem) and what is served instead.
func refusalSummary(r *cookbook.Refusal) string {
	why, rest, more := strings.Cut(r.Error, "\n")
	if more && strings.TrimSpace(rest) != "" {
		why += " (and more: vesta cookbook check)"
	}
	return fmt.Sprintf("refused %s at %s: %s; serving %s", commitList(r.Names, r.Heads), fmtTime(r.At), why, r.Serving)
}

// printRefusal tells vesta ps and vesta metrics that the Catalog in use is not the one on disk.
func printRefusal(out io.Writer, r *cookbook.Refusal) {
	printWrapped(out, "catalog: ", "  ", refusalSummary(r))
	fmt.Fprintln(out, "  fix the Cookbook or Registry and commit; vesta cookbook check lists every problem")
}
