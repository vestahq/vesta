// Package cookbook loads the cookbook and the Registry (same layout), merges them, resolves names
// to recipes, pins launches the way the Registry does, and checks the cookbook's own recipes.
package cookbook

import (
	"encoding/json"
	"fmt"
	"path"
	"path/filepath"
	"regexp"
	"strings"
)

// OneOrMany is a JSON string or array of strings. The Registry writes both forms: 35 launches use an
// array entrypoint; 80 weights entries use a string files value, where "" means none.
type OneOrMany []string

// UnmarshalJSON accepts a string (empty means none) or an array of strings.
func (o *OneOrMany) UnmarshalJSON(b []byte) error {
	var s string
	if err := json.Unmarshal(b, &s); err == nil {
		*o = nil
		if s != "" {
			*o = OneOrMany{s}
		}
		return nil
	}
	var list []string
	if err := json.Unmarshal(b, &list); err != nil {
		return err
	}
	*o = list
	return nil
}

type Card struct {
	ID      string    `json:"id"`
	Name    string    `json:"name"`
	Vendor  string    `json:"vendor"`
	Backend string    `json:"backend"`
	VRAMGB  int       `json:"vram_gb"`
	Match   CardMatch `json:"match"`
}

// BackendCPU is the backend of a card that is the machine's CPU: it has no memory of its own to read or to fit into.
const BackendCPU = "cpu"

// CPU reports whether the card is the machine's CPU.
func (c Card) CPU() bool { return c.Backend == BackendCPU }

// Evaluation reports whether a Host with the cards ids is a CPU evaluation Host: it has cards, and each one the Catalog's
// cards know is a CPU. Such a Host is for trying Vesta, not for daily use (`vesta init --cpu`).
func Evaluation(ids []string, cards map[string]Card) bool {
	known := 0
	for _, id := range ids {
		c, ok := cards[id]
		if !ok {
			continue
		}
		if !c.CPU() {
			return false
		}
		known++
	}
	return known > 0
}

// CardMatch is how a program recognises the card. Vesta reads whether the card shares its memory with the CPU, which
// changes how vLLM must load weights, and the short names `vesta doctor` matches against the machine's GPU name.
type CardMatch struct {
	UnifiedMemory bool     `json:"unifiedMemory"`
	Names         []string `json:"names,omitempty"`
}

type Weights struct {
	Repo     string    `json:"repo"`
	Revision string    `json:"revision"`
	At       string    `json:"at"`
	Layout   string    `json:"layout"`
	Files    OneOrMany `json:"files"`
}

type Launch struct {
	ID         string            `json:"id"`
	Kind       string            `json:"kind"`   // "host" or "" (container)
	Engine     string            `json:"engine"` // "basalt", "llama.cpp", ...
	Image      string            `json:"image"`  // container: "repo:tag@sha256:<hex>" or "repo@sha256:<hex>"
	Entrypoint OneOrMany         `json:"entrypoint"`
	Args       []string          `json:"args"`
	Command    []string          `json:"command"` // host
	Install    string            `json:"install"` // host: "file:///abs/path#sha256=<hex>" or URL#sha256=<hex>
	Env        map[string]string `json:"env"`
	Port       int               `json:"port"`
	Shm        string            `json:"shm"`
	Cache      string            `json:"cache"` // container: path mounted read-write from a per-launch dir kept across starts
	Weights    []Weights         `json:"weights"`
	Ctx        int               `json:"ctx"`
	Seqs       int               `json:"seqs"`
	Vision     bool              `json:"vision"`
	Backend    string            `json:"backend"`
	Capability string            `json:"capability"` // Vesta's own: "image" or "transcribe"; "" for the models Vesta tells apart by their Dialect
	Config     *LaunchConfig     `json:"config"`     // a file a container launch has mounted at config.at; a host launch with one is refused
	Nix        *NixInstall       `json:"nix"`        // Vesta's own: the engine is a package of the Cookbook's flake
	Archive    *ArchiveInstall   `json:"archive"`    // Vesta's own: the engine is a release archive pinned by sha256 in Install
	Python     *PythonInstall    `json:"python"`     // Vesta's own: the engine is a Python environment built from a hash-locked requirements list
	Ready      *ReadyProbe       `json:"ready"`      // Vesta's own: how Vesta tells the engine serves its model, when GET /v1/models does not say
	APIKey     *APIKey           `json:"api_key"`    // Vesta's own: how the engine is told to require a key; nil starts it open
	Resources  map[string]any    `json:"resources"`  // the Registry's container limits (memory, memlock); Vesta applies none, so Catalog.Launch refuses one
	Companion  map[string]any    `json:"companion"`  // the Registry's second container; Vesta starts none, so Catalog.Launch refuses one
	Prepare    map[string]any    `json:"prepare"`    // the Registry's one-off preparation of a mount (a packed store); Vesta runs none, so Catalog.Launch refuses one
	Raw        map[string]any    `json:"-"`          // the file as decoded with UseNumber, for Pin
}

// NixInstall is a launch whose engine is a package of the Cookbook's Nix flake (nix/flake.nix), pinned by its store
// path in Install ("nix:/nix/store/..."). Prepare, when set, runs once in the launch's run directory after the build
// (vesta install); "${nix}" in it, and in Command, is the store path.
type NixInstall struct {
	Package string   `json:"package"`
	Prepare []string `json:"prepare"`
}

// NixOut is the store path a Nix launch pins in Install, and whether l is a Nix launch that pins one.
func (l Launch) NixOut() (string, bool) {
	if l.Nix == nil {
		return "", false
	}
	out, ok := strings.CutPrefix(l.Install, "nix:")
	return out, ok && strings.HasPrefix(out, "/nix/store/") && len(out) > len("/nix/store/")
}

// ArchiveInstall is a launch whose engine is a release archive (a .tar.gz), pinned in Install as
// "archive:<url>#sha256=<hex>". vesta install downloads it, checks the hash, unpacks it under the engines directory
// and runs Prepare, when set, in the launch's run directory; "${engine}" in it, and in Command, is the unpacked directory.
type ArchiveInstall struct {
	Prepare []string `json:"prepare"`
}

// ArchivePin is the URL and the lowercase hex sha256 a launch pins in Install ("archive:<url>#sha256=<hex>"), and
// whether l is an archive launch that pins one.
func (l Launch) ArchivePin() (url, sha string, ok bool) {
	if l.Archive == nil {
		return "", "", false
	}
	rest, ok := strings.CutPrefix(l.Install, "archive:")
	if !ok {
		return "", "", false
	}
	url, frag, ok := strings.Cut(rest, "#")
	sha, found := strings.CutPrefix(frag, "sha256=")
	if !ok || !found || !strings.HasPrefix(url, "https://") && !strings.HasPrefix(url, "http://") || !sha256RE.MatchString(sha) {
		return "", "", false
	}
	return url, sha, true
}

// adoptRegistryArchive makes a Registry Metal launch's plain `install: https://....tar.gz#sha256=<hex>` the archive kind,
// as if it said `archive:` (the Registry is shared and read-only, ADR 0016, so Vesta adapts). Raw keeps the file as it
// is, so the launch's pin does not change.
func (l *Launch) adoptRegistryArchive() {
	if l.Archive != nil || l.Nix != nil || l.Backend != "metal" || l.Kind != "host" {
		return
	}
	url, frag, ok := strings.Cut(l.Install, "#")
	if !ok || !strings.HasPrefix(url, "https://") && !strings.HasPrefix(url, "http://") || !strings.HasSuffix(url, ".tar.gz") ||
		!sha256RE.MatchString(strings.TrimPrefix(frag, "sha256=")) || !strings.HasPrefix(frag, "sha256=") {
		return
	}
	l.Install, l.Archive = "archive:"+l.Install, &ArchiveInstall{}
}

// ManualInstall is the command or note a host launch's install gives that Vesta does not run (a pip or shell hint), and
// whether l is such a launch. vesta install refuses it and says to run the hint.
func (l Launch) ManualInstall() (string, bool) {
	if l.Kind != "host" || l.Nix != nil || l.Archive != nil || strings.TrimSpace(l.Install) == "" {
		return "", false
	}
	for _, p := range []string{"file://", "http://", "https://", "nix:", "archive:"} {
		if strings.HasPrefix(l.Install, p) {
			return "", false
		}
	}
	return strings.TrimSpace(l.Install), true
}

var sha256RE = regexp.MustCompile(`^[0-9a-f]{64}$`)

// PrepareArgs is the preparation vesta install runs after the engine is in place: the Nix, archive or Python launch's,
// nil for none.
func (l Launch) PrepareArgs() []string {
	switch {
	case l.Nix != nil:
		return l.Nix.Prepare
	case l.Archive != nil:
		return l.Archive.Prepare
	case l.Python != nil:
		return l.Python.Prepare
	}
	return nil
}

// ImageRef is the image a container launch runs, as docker run is given it: Image with any ":tag" removed before
// "@sha256:", keeping the digest. vesta install pulls the same reference, so a pulled image is the one a start finds.
func (l Launch) ImageRef() string {
	repo, digest, ok := strings.Cut(l.Image, "@")
	if !ok {
		return l.Image
	}
	if i := strings.LastIndex(repo, ":"); i >= 0 && !strings.Contains(repo[i:], "/") {
		repo = repo[:i]
	}
	return repo + "@" + digest
}

// LaunchConfig is a config file a launch needs: inline Text written at At, or a File kept next to the profile.
type LaunchConfig struct {
	At   string `json:"at"`
	Text string `json:"text"`
	File string `json:"file"`
}

type Proof struct {
	At           string  `json:"at"`
	On           string  `json:"on"`
	GPU          string  `json:"gpu"`
	LaunchSHA256 string  `json:"launch_sha256"`
	Gates        string  `json:"gates"`
	TPS          float64 `json:"tps"`
	Prefill      float64 `json:"prefill"`
	Served       string  `json:"served"`
	Log          string  `json:"log"`
	Withdrawn    bool    `json:"withdrawn"`
	Reported     bool    `json:"reported"` // published by its author, not run by the Registry's lab
}

type Recipe struct {
	ID      string         `json:"-"` // "<card>/<file stem>", e.g. "rtx-5090-32gb/inkling-2-mini.basalt.256k"
	Model   string         `json:"model"`
	Weights string         `json:"weights"`           // "org/repo@<40 hex>"
	Adapter *Adapter       `json:"adapter,omitempty"` // Vesta's own: a LoRA adapter over Weights; nil for none
	Engine  string         `json:"engine"`            // "<launch id>@<pin[:12]>"
	Set     map[string]any `json:"set"`               // numbers as json.Number
	Card    string         `json:"card"`
	Proof   []Proof        `json:"proof"`
	Draft   bool           `json:"-"` // read from drafts/
	Source  string         `json:"-"` // "cookbook", or the name of the Registry it was read from
	Path    string         `json:"-"` // file path relative to its source directory, "drafts/nvidia/<card>/<stem>.json"
	// Kin is the card the recipe was written for when it is offered on a larger Mac of the same chip (AdoptHostCards);
	// "" for a recipe of its own card. Its proofs are that card's.
	Kin string `json:"-"`
}

// Adapter is a LoRA adapter a recipe applies over its weights: a file or directory at Path inside the pinned Weights
// repo. It is Vesta's own extension of the Registry's recipe; only a container template profile with adapter_args
// runs one.
type Adapter struct {
	Weights string `json:"weights"` // "org/repo@<40 hex>"
	Path    string `json:"path"`    // inside that repo, e.g. "lora-F16.gguf", or "vllm" for a directory
}

// check reports adapter weights that are not pinned, and a path that is empty or leaves the repo.
func (a Adapter) check() error {
	if !weightsRE.MatchString(a.Weights) {
		return fmt.Errorf("adapter weights %q is not org/repo@<40 hex>", a.Weights)
	}
	if !filepath.IsLocal(a.Path) {
		return fmt.Errorf("adapter path %q: want a file or directory inside the adapter's weights", a.Path)
	}
	return nil
}

// noAdapter ends the error for a recipe with an adapter whose launch cannot apply one.
const noAdapter = "takes no LoRA adapter: only a container template profile with adapter_args applies one"

// Short is the recipe's file stem, e.g. "inkling-2-mini.basalt.256k".
func (r Recipe) Short() string { return path.Base(r.ID) }

// LaunchID is Engine before "@".
func (r Recipe) LaunchID() string {
	id, _, _ := strings.Cut(r.Engine, "@")
	return id
}

// PinPrefix is Engine after "@".
func (r Recipe) PinPrefix() string {
	_, pin, _ := strings.Cut(r.Engine, "@")
	return pin
}

// Proven reports whether the recipe is not a draft and has at least one proof that is not withdrawn.
func (r Recipe) Proven() bool {
	if r.Draft {
		return false
	}
	for _, p := range r.Proof {
		if !p.Withdrawn {
			return true
		}
	}
	return false
}

type Catalog struct {
	Cards       map[string]Card
	Launches    map[string]Launch  // frozen launches
	Profiles    map[string]Profile // template profiles
	Recipes     []Recipe
	Aliases     map[string]string            // alias -> recipe ID
	Default     string                       // the alias clients ask for by default (vesta/default.json); "" for none
	Groups      map[string]Group             // Group name -> the Deployments that may share a card (vesta/groups.json); nil for none
	Pools       map[string]Pool              // Pool name -> its members in order (vesta/pools.json); nil for none
	Roles       map[string]map[string]string // Harness -> Role -> the Pool it points at (vesta/roles.json); nil for none
	Plans       map[string]Plan              // Plan name -> how it pays a Provider (vesta/plans.json); nil for none
	Pace        Pace                         // the thresholds Pace is judged by (vesta/pace.json); zero for the defaults
	PaceRefused []error                      // why Load refused vesta/pace.json, leaving Pace zero; Check reports them
	Dialects    map[string]string            // launch or profile ID -> dialect name
	Models      map[string]map[string]any
}
