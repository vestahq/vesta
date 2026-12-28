package main

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"

	"github.com/vestahq/vesta/internal/atomicfile"
	"github.com/vestahq/vesta/internal/config"
	"github.com/vestahq/vesta/internal/cookbook"
	"github.com/vestahq/vesta/internal/install"
	"github.com/vestahq/vesta/internal/preflight"
	"github.com/vestahq/vesta/internal/roles"
	"github.com/vestahq/vesta/internal/weights"
)

func init() {
	commands["cookbook"] = command{usage: "cookbook init [DIR]\ncookbook check\ncookbook render NAME\ncookbook pin ID\ncookbook lock [--all|MODEL]", json: true, run: runCookbook}
}

func runCookbook(args []string, out io.Writer) error {
	switch {
	case len(args) >= 1 && len(args) <= 2 && args[0] == "init":
		return cookbookInit(out, strings.Join(args[1:], ""))
	case len(args) == 1 && args[0] == "check":
		return cookbookCheck(out)
	case len(args) == 2 && args[0] == "render":
		return cookbookRender(out, args[1])
	case len(args) == 2 && args[0] == "pin":
		return cookbookPin(out, args[1])
	case len(args) >= 1 && args[0] == "lock":
		return cookbookLock(out, args[1:])
	}
	sub := ""
	if len(args) > 0 {
		sub = args[0]
	}
	return usageErr("cookbook", sub)
}

// mergedCatalog loads the Host's Cookbook and Registry and merges them, without checking. It also returns the Host and
// the Cookbook alone.
func mergedCatalog() (h config.Host, cook, merged *cookbook.Catalog, err error) {
	h, err = config.Load(config.DefaultPath())
	if err != nil {
		return h, nil, nil, err
	}
	cook, merged, err = loadMerged(h)
	return h, cook, merged, err
}

// loadMerged loads the Host's Cookbook and Registries and merges them, without checking. It also returns the Cookbook
// alone.
func loadMerged(h config.Host) (cook, merged *cookbook.Catalog, err error) {
	return loadMergedFrom(h.Cookbook, h.Registry, h.Cards)
}

// loadMergedFrom is loadMerged for the Cookbook at cookbookDir and the Registries regs, which it merges in order: the
// Cookbook first, then each Registry, whose recipes' Source is its name. The merged Catalog knows the Host's cards
// (cookbook.Catalog.AdoptHostCards): an Apple Silicon Mac of any chip, and the recipes of its chip with less memory.
func loadMergedFrom(cookbookDir string, regs config.Registries, cards []string) (cook, merged *cookbook.Catalog, err error) {
	cook, err = cookbook.Load(cookbookDir, config.CookbookSource)
	if err != nil {
		return nil, nil, err
	}
	loaded := make([]*cookbook.Catalog, len(regs))
	for i, r := range regs {
		if loaded[i], err = cookbook.Load(r.Path, r.Name); err != nil {
			if len(regs) > 1 {
				err = fmt.Errorf("registry %s: %w", r.Name, err)
			}
			return nil, nil, err
		}
	}
	merged = cookbook.Merge(cook, loaded...)
	merged.AdoptHostCards(cards)
	return cook, merged, nil
}

// catalogDirs are the directories the Catalog is read from, in the order they merge: the Cookbook, then each Registry.
func catalogDirs(h config.Host) []string {
	return append([]string{h.Cookbook}, h.Registry.Dirs()...)
}

// catalogNames name catalogDirs: "cookbook", then each Registry's name.
func catalogNames(h config.Host) []string {
	names := []string{config.CookbookSource}
	for _, r := range h.Registry {
		names = append(names, r.Name)
	}
	return names
}

// cookbookNix evaluates the Cookbook flake's packages for pin and check; tests replace it.
var cookbookNix install.Runner = install.NixRunner{}

// cookbookCheck loads the Host's cookbook and Registry, merges them, and reports every problem with the
// cookbook's own recipes, and every Nix launch whose package no longer builds the store path it pins, as findings
// like host check's: one line each, "ok|warn|error check: message", ending with the summary every check command
// prints; --json prints {ok, recipes, findings}. A launch with no Dialect (cookbook.Catalog.Warnings) is a warning. Without Nix on this Host, a warning says so and the Nix launches stay
// unchecked. What omp on this Host cannot resolve or has no approval for is a warning too, not a problem. It returns
// an error when any finding is an error.
func cookbookCheck(out io.Writer) error {
	h, cook, cat, err := mergedCatalog()
	if err != nil {
		return err
	}
	problems := cat.Check()
	nixProblems, nixErr := checkNixPins(h, cook)
	problems = append(problems, nixProblems...)
	findings := make([]preflight.Finding, 0, len(problems)+1)
	for i, p := range problems {
		check := "cookbook"
		if i >= len(problems)-len(nixProblems) {
			check = "nix"
		}
		findings = append(findings, preflight.Finding{Level: preflight.Error, Check: check, Message: p.Error()})
	}
	if len(problems) == 0 {
		findings = append(findings, preflight.Finding{Level: preflight.OK, Check: "cookbook", Message: plural(len(cook.Recipes), "recipe")})
	}
	if nixErr != nil {
		findings = append(findings, preflight.Finding{Level: preflight.Warn, Check: "nix", Message: fmt.Sprintf("Nix launches not checked: %v", nixErr)})
	}
	if f, ok := lockFinding(h, cook); ok {
		findings = append(findings, f)
	}
	for _, w := range cat.Warnings() {
		findings = append(findings, preflight.Finding{Level: preflight.Warn, Check: "dialect", Message: w})
	}
	for _, w := range cookbookWarnings(h, cat) {
		findings = append(findings, preflight.Finding{Level: preflight.Warn, Check: "omp", Message: w})
	}
	report := func(ok bool) any {
		return struct {
			OK       bool                `json:"ok"`
			Recipes  int                 `json:"recipes"`
			Findings []preflight.Finding `json:"findings"`
		}{ok, len(cook.Recipes), findings}
	}
	return finishCheck(out, "cookbook check", findings, func(f preflight.Finding) string { return f.Level }, report, nil)
}

// lockFinding reports the weights lock when the Host fetches from a source other than Hugging Face: a lock that does
// not read is an error, and pins of the Cookbook's own recipes that it lacks a warning, as only a locked revision can be
// fetched from another source.
func lockFinding(h config.Host, cook *cookbook.Catalog) (preflight.Finding, bool) {
	if !slices.ContainsFunc(h.Sources, func(s string) bool { return s != config.SourceHF }) {
		return preflight.Finding{}, false
	}
	lock, err := weights.ReadLock(h.Cookbook)
	if err != nil {
		return preflight.Finding{Level: preflight.Error, Check: "weights lock", Message: err.Error()}, true
	}
	var missing []string
	for _, r := range cook.Recipes {
		for _, pin := range recipePins(r) {
			if _, ok := lock[pin]; !ok && !slices.Contains(missing, pin) {
				missing = append(missing, pin)
			}
		}
	}
	if len(missing) > 0 {
		return preflight.Finding{Level: preflight.Warn, Check: "weights lock", Message: fmt.Sprintf("%s of the Cookbook's recipes are not in it, the first %s",
			plural(len(missing), "pin"), missing[0]), Fix: "run vesta cookbook lock --all"}, true
	}
	return preflight.Finding{Level: preflight.OK, Check: "weights lock", Message: plural(len(lock), "revision")}, true
}

// cookbookWarnings is what omp on this Host cannot resolve or has no approval for in the Cookbook's Plans and Pools
// (roles.Warnings); never nil, empty on a Host without omp. It never fails the check.
func cookbookWarnings(h config.Host, cat *cookbook.Catalog) []string {
	var current map[string]map[string]string
	if homes, err := roles.ResolveHomes(); err == nil {
		current, _ = roles.Current(homes)
	}
	w := roles.Warn(context.Background(), cat, h.Cookbook, current)
	if w == nil {
		w = []string{}
	}
	return w
}

// checkNixPins evaluates the package of every Nix launch of the Cookbook and reports those whose store path is not
// the one pinned. The error is a Host without Nix.
func checkNixPins(h config.Host, cook *cookbook.Catalog) ([]error, error) {
	var ids []string
	for id, l := range cook.Launches {
		if l.Nix != nil && l.Nix.Package != "" {
			ids = append(ids, id)
		}
	}
	if len(ids) == 0 {
		return nil, nil
	}
	ctx := context.Background()
	if err := cookbookNix.Available(ctx); err != nil {
		return nil, err
	}
	slices.Sort(ids)
	var problems []error
	for _, id := range ids {
		l := cook.Launches[id]
		got, err := cookbookNix.Eval(ctx, install.Flake(h.Cookbook), l.Nix.Package)
		if err != nil {
			problems = append(problems, fmt.Errorf("launch %s: %w", id, err))
			continue
		}
		if pinned, _ := l.NixOut(); pinned != got {
			problems = append(problems, fmt.Errorf("launch %s: package %s is %s, the launch pins %q: run vesta cookbook pin %s",
				id, l.Nix.Package, got, l.Install, id))
		}
	}
	return problems, nil
}

// cookbookRender prints, as indented JSON, the launch the recipe called name runs: its profile rendered with its
// settings, or its frozen launch. name resolves on any card in the Catalog, not only this Host's.
func cookbookRender(out io.Writer, name string) error {
	_, _, cat, err := mergedCatalog()
	if err != nil {
		return err
	}
	r, err := cat.Resolve(name, slices.Collect(maps.Keys(cat.Cards)))
	if err != nil {
		return err
	}
	l, err := cat.Launch(r)
	if err != nil {
		return fmt.Errorf("%s: %w", r.ID, err)
	}
	enc := json.NewEncoder(out)
	enc.SetIndent("", "  ")
	enc.SetEscapeHTML(false)
	return enc.Encode(l)
}

// cookbookPin prints the full pin of the profile or launch id, the hex a recipe's engine names after "@". For a Nix
// launch of the Cookbook it first evaluates its package and, when the store path changed, writes the new one into
// the launch's install.
func cookbookPin(out io.Writer, id string) error {
	h, cook, cat, err := mergedCatalog()
	if err != nil {
		return err
	}
	if l, ok := cook.Launches[id]; ok && l.Nix != nil {
		changed, err := repinNix(h, l)
		if err != nil {
			return err
		}
		if changed {
			if _, _, cat, err = mergedCatalog(); err != nil {
				return err
			}
		}
	}
	pin, err := cat.PinOf(id)
	if err != nil {
		return err
	}
	if jsonOut {
		return printJSON(out, map[string]string{"id": id, "pin": pin})
	}
	fmt.Fprintln(out, pin)
	return nil
}

// installField is a launch file's "install" member, the one string repinNix rewrites.
var installField = regexp.MustCompile(`"install"\s*:\s*"(?:[^"\\]|\\.)*"`)

// repinNix evaluates l's package and writes its store path into l's launch file as install "nix:<path>", leaving the
// rest of the file as it is. It reports whether the file changed.
func repinNix(h config.Host, l cookbook.Launch) (bool, error) {
	got, err := cookbookNix.Eval(context.Background(), install.Flake(h.Cookbook), l.Nix.Package)
	if err != nil {
		return false, err
	}
	want := "nix:" + got
	if l.Install == want {
		return false, nil
	}
	file, err := launchFile(h.Cookbook, l.ID)
	if err != nil {
		return false, err
	}
	b, err := os.ReadFile(file)
	if err != nil {
		return false, err
	}
	field, err := json.Marshal(want)
	if err != nil {
		return false, err
	}
	loc := installField.FindIndex(b)
	if loc == nil {
		return false, fmt.Errorf("%s: no \"install\" to pin", file)
	}
	b = slices.Concat(b[:loc[0]], []byte(`"install": `), field, b[loc[1]:])
	if err := atomicfile.Write(file, b, 0o644); err != nil {
		return false, err
	}
	return true, nil
}

// launchFile is the file under dir/launches that holds launch id.
func launchFile(dir, id string) (string, error) {
	var found string
	err := filepath.WalkDir(filepath.Join(dir, "launches"), func(p string, e fs.DirEntry, err error) error {
		if err != nil || e.IsDir() || filepath.Ext(p) != ".json" || found != "" {
			return err
		}
		b, err := os.ReadFile(p)
		if err != nil {
			return err
		}
		var l struct {
			ID string `json:"id"`
		}
		if json.Unmarshal(b, &l) == nil && l.ID == id {
			found = p
		}
		return nil
	})
	if err == nil && found == "" {
		err = fmt.Errorf("launch %s: no file under %s", id, filepath.Join(dir, "launches"))
	}
	return found, err
}
