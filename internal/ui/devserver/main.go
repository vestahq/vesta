//go:build uidev

// Command vesta-devserver runs the Vesta web UI on 127.0.0.1:18300 (-addr) with fake engines, so the UI can be
// checked in a browser without a GPU. Config, state, data and the cookbook fixture live in a temporary directory that is
// removed on exit. It never touches the real config or state directory, the Berth socket, or ports 7700 and 18200.
//
// Each fake model is a child process of this binary: `vesta-devserver engine --name M --port P --ready-after D`. Its
// port is the -addr port plus a fixed offset (1 and 2 for the Host's models, 10 upward for the fleet fixtures), so
// two dev servers on different -addr ports do not collide as long as those ports are more than maxPortOffset apart.
// Claims are off by default (-claim-at 0), so a browser check can always start and stop models.
package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"log"
	"net"
	"net/http"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync/atomic"
	"syscall"
	"time"

	"github.com/vestahq/vesta/internal/clients"
	"github.com/vestahq/vesta/internal/config"
	"github.com/vestahq/vesta/internal/cookbook"
	"github.com/vestahq/vesta/internal/cookbook/draft"
	"github.com/vestahq/vesta/internal/deploy"
	"github.com/vestahq/vesta/internal/exam"
	"github.com/vestahq/vesta/internal/fit"
	"github.com/vestahq/vesta/internal/fleet"
	"github.com/vestahq/vesta/internal/gpumem"
	"github.com/vestahq/vesta/internal/install"
	"github.com/vestahq/vesta/internal/nvml"
	"github.com/vestahq/vesta/internal/pairing"
	"github.com/vestahq/vesta/internal/quota"
	"github.com/vestahq/vesta/internal/telemetry"
	"github.com/vestahq/vesta/internal/weights"
	"github.com/vestahq/vesta/internal/wire"
)

const (
	host       = "dev"
	cardID     = "dev"
	listenAddr = "127.0.0.1:18300"
	gib        = 1 << 30

	// The Fleet: dev-peer is a second Host in this process, dev-old an older vesta, and nothing listens for dev-down.
	peerHost  = "dev-peer"
	peerCard  = "rtx-3090-24gb"
	oldHost   = "dev-old"
	oldCard   = "rtx-2080-8gb"
	downHost  = "dev-down"
	downCard  = "rtx-4090-24gb"
	fakeToken = "dev-fake-token" // dev-old and dev-down never check it
)

var fakeWeights = "dev/fake@" + strings.Repeat("0", 40)

// writeStore makes fakeWeights installed in store: an empty directory whose manifest says the whole revision is
// verified, as weights.Fetch would leave it.
func writeStore(store string) error {
	repo, rev, _ := strings.Cut(fakeWeights, "@")
	dir := filepath.Join(store, fakeWeights)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	return weights.WriteManifest(dir, weights.Manifest{Repo: repo, Revision: rev, Files: []weights.File{},
		Complete: [][]string{nil}})
}

// fakeModel is one fixture model. stem is the recipe file stem, which is also the deployment name.
type fakeModel struct {
	alias string // alias in vesta/aliases.json
	model string // model id the engine reports
	stem  string // recipe file stem
	off   int    // engine port offset from the -addr port
	ready string // engine --ready-after
	vram  uint64 // card bytes held while it runs
	fail  bool   // Start fails with an out-of-memory error, so the UI shows a failed model
	ctx   int    // launch context, shown as a tag on the card
	vis   bool   // launch takes images
	tpl   bool   // a native engine profile (engines/) rather than a frozen launch, so the Profiles view can edit it
}

// The fleet fixtures' engines take ports from the -addr port plus fleetPortOff.
const fleetPortOff = 10

// maxPortOffset is the largest offset any fake engine takes from the -addr port.
var maxPortOffset = max(len(fakeModels), fleetPortOff+len(fleetRecipes)-1)

func (m fakeModel) launchID() string { return "dev-" + m.alias }
func (m fakeModel) recipeID() string { return cardID + "/" + m.stem }

var fakeModels = []fakeModel{
	{alias: "inkling", model: "inkling-2-mini", stem: "inkling-2-mini.dev.256k", off: 1, ready: "4s", vram: 18 * gib, ctx: 262144, vis: true, tpl: true},
	{alias: "coder-3d", model: "coder-3d", stem: "coder-3d.dev.64k", off: 2, ready: "3s", vram: 9 * gib, fail: true, ctx: 65536},
}

// fleetRecipe is a fixture recipe the Models view lists but this Host does not run: one on a peer's card, one that
// needs more cards than this Host has, or one that needs more RAM than any machine has. Each runs a frozen launch of
// its own.
type fleetRecipe struct {
	card, stem, model string
	cards             int     // cards the launch needs; 0 means 1
	tps               float64 // its lab proof's decode speed
	reported          bool    // the proof was published by its author
	ramGB             float64 // the launch's needs.host_ram_gb; 0 says nothing
	weightsAt         string  // the launch's weights path, which names their quantization; "" lists no weights
	nix               bool    // a Nix launch this Host never installed (vesta install)
	image             bool    // serves the image Capability, so no chat Pool may list it
}

func (r fleetRecipe) launchID() string { return "dev-" + strings.ReplaceAll(r.stem, ".", "-") }

// noRAM is more host RAM than any dev machine has.
const noRAM = 4096

var fleetRecipes = []fleetRecipe{
	{card: peerCard, stem: "glimmer-9b.fake.128k", model: "glimmer-9b", tps: 120},
	{card: peerCard, stem: "inkling-2-mini.fake.64k", model: "inkling-2-mini", tps: 95, reported: true},
	{card: downCard, stem: "glimmer-9b.fake.32k", model: "glimmer-9b", tps: 40},
	{card: cardID, stem: "inkling-2-mini.fake.256k.2x", model: "inkling-2-mini", cards: 2, tps: 210},
	// atlas-120b runs on dev-peer at 2 bits only; dev lacks the RAM for its 4-bit recipe.
	{card: cardID, stem: "atlas-120b.fake.128k", model: "atlas-120b", tps: 55, ramGB: noRAM, weightsAt: "models/atlas-120b-Q4_K_M"},
	{card: peerCard, stem: "atlas-120b.fake.q2.128k", model: "atlas-120b", tps: 70, ramGB: 1, weightsAt: "models/atlas-120b-Q2_0"},
	// flux-dev makes images: a Pool of chat models cannot take it, which the Pool editor shows.
	{card: peerCard, stem: "flux-dev.fake.1k", model: "flux-dev", image: true},
	// colossus-400b runs nowhere: no Host has the RAM.
	{card: cardID, stem: "colossus-400b.fake.64k", model: "colossus-400b", tps: 12, ramGB: noRAM, weightsAt: "models/colossus-400b-IQ1_M"},
	// atlas-120b's Nix recipe would fit dev, but dev never installed it.
	{card: cardID, stem: "atlas-120b.fake.128k.nix", model: "atlas-120b", tps: 60, nix: true},
}

// fixtureModels is the Cookbook's models.json: what the Models view says about each model.
var fixtureModels = map[string]any{
	"inkling-2-mini": map[string]any{"name": "Inkling-2-Mini", "family": "Inkling", "released": "2026-07-01",
		"reasoning": true, "vision": true, "good_for": "Everyday assistant work with images",
		"about": "A small mixture-of-experts model that thinks before it answers."},
	"glimmer-9b": map[string]any{"name": "Glimmer 9B", "good_for": "Fast drafts",
		"aa": map[string]any{"index": 21.5, "name": "Glimmer 9B (High)", "at": "2026-10-05"}},
	"coder-3d": map[string]any{"name": "Coder 3D",
		"aa": map[string]any{"index": 12.4, "name": "Coder 3D", "at": "2026-10-05"}},
	"atlas-120b": map[string]any{"name": "Atlas 120B", "good_for": "The most capable model one 96 GB card runs",
		"aa": map[string]any{"index": 38.2, "name": "Atlas 120B", "at": "2026-10-05"}},
	"colossus-400b": map[string]any{"name": "Colossus 400B",
		"aa": map[string]any{"index": 44.0, "name": "Colossus 400B", "at": "2026-10-05"}},
}

// A fixture is the state the dev server starts in. full is the Fleet of three peers with models and a day of history;
// trio is the Fleet of two peers, one of them down (dev, dev-peer, dev-down), as a three-Host home Fleet looks;
// single is one Host that runs its models and knows no peer; empty is one Host with one recipe it never installed (the
// first model to try), no history and no peer: the first run of a Host. nogpu is that Host without a GPU.
const (
	fixtureFull   = "full"
	fixtureTrio   = "trio"
	fixtureSingle = "single"
	fixtureEmpty  = "empty"
	// fixtureNoGPU is empty on a Host with no GPU: host.json names no card, and the Cookbook has recipes for other cards.
	fixtureNoGPU = "nogpu"
	// fixtureMac is single on an Apple Silicon Mac: a unified-memory card, 32 GiB of RAM and a 21.3 GiB GPU memory limit.
	fixtureMac = "mac"
	// fixtureCPU is single on a CPU evaluation Host: the card is the machine's CPU (backend cpu, no memory of its own).
	fixtureCPU = "cpu"
)

// macFixture is whether the dev server plays a Mac; sampleFor and the card read it.
var macFixture bool

// macMachine is this machine with the memory of a 32 GiB Mac, so the status says the same wherever the dev server runs.
type macMachine struct{ fit.Machine }

func (macMachine) Memory(h config.Host, unified bool) gpumem.Memory {
	return gpumem.Of(h, unified, 32*gib, 0)
}

// fleeted reports whether a fixture is a Fleet with peers, Pools, Plans and Roles: full and trio.
func fleeted(fixture string) bool { return fixture == fixtureFull || fixture == fixtureTrio }

// recipesOf is the fleetRecipes a fixture writes: all of them in full, this Host's own in single, none in empty.
func recipesOf(fixture string) []fleetRecipe {
	switch fixture {
	case fixtureEmpty:
		return nil
	case fixtureSingle, fixtureMac, fixtureCPU, fixtureNoGPU:
		var own []fleetRecipe
		for _, r := range fleetRecipes {
			if r.card == cardID {
				own = append(own, r)
			}
		}
		return own
	}
	return fleetRecipes
}

var (
	listen   = flag.String("addr", listenAddr, "listen address")
	fixture  = flag.String("fixture", fixtureFull, "starting state: full, trio (this Host, one peer, one down), single (one Host, no peers), mac (single on an Apple Silicon Mac: unified memory), cpu (single on a CPU evaluation Host), empty (one Host, one model to install, no history) or nogpu (empty on a Host without a GPU)")
	claimAt  = flag.Duration("claim-at", 0, "start a fake claim this long after boot; 0 never starts one")
	peerPull = flag.Duration("peer-pull", 6*time.Second, "how often dev-peer pulls the Cookbook's remote: a Pool saved on dev shows dev-peer waiting, on the old commit, until then")
	claimFor = flag.Duration("claim-for", 20*time.Second, "how long a fake claim holds the cards")
	berth    = flag.String("berth", "ok", "state of berthd: ok or down (the Host-level \"Berth is stopped\" banner, until its Start button is pressed)")
	foreign  = flag.Bool("foreign", false, "another application holds card memory that grew over the day (a leaking desktop shell): the rail warns, naming the holders")
	week     = flag.Bool("week", false, "fill the week before the last hour too, on this Host and dev-peer, for the 24 h and 7 d charts")
	db       = flag.String("db", "", "a copy of a telemetry database to start from instead of the made-up history; its rows' host must be \"dev\"")
	gpu      = flag.String("gpu", gpuOK, "state of the cards: ok (no Sampler, as before) or unusable (a Sampler reads an nvidia-smi that fails with the driver/library version mismatch)")
)

// The values of -gpu.
const (
	gpuOK       = "ok"
	gpuUnusable = "unusable"
)

// fakeSMIMismatch is the nvidia-smi of -gpu unusable: it prints what the real one prints after a driver update whose
// kernel module and libraries disagree, and fails.
const fakeSMIMismatch = `#!/bin/sh
echo "Failed to initialize NVML: Driver/library version mismatch" >&2
echo "NVML library version: 620.85" >&2
exit 18
`

// fakeProcVersion is /proc/driver/nvidia/version of -gpu unusable: the kernel module is 620.70, the libraries 620.85.
const fakeProcVersion = "NVRM version: NVIDIA UNIX x86_64 Kernel Module  620.70  Tue Dec  2 18:44:03 UTC 2026\n"

// startSampler runs a Sampler over a fake nvidia-smi that fails with the version mismatch, so the Host reports its
// cards unusable: the banner of the rail, ps, and a start that fails fast. dir is a scratch directory.
func startSampler(ctx context.Context, dir string, st *telemetry.Store, mgr *deploy.Manager, ex *fakeExec) (*telemetry.Sampler, error) {
	bin := filepath.Join(dir, "bin")
	if err := os.MkdirAll(bin, 0o755); err != nil {
		return nil, err
	}
	if err := os.WriteFile(filepath.Join(bin, "nvidia-smi"), []byte(fakeSMIMismatch), 0o755); err != nil {
		return nil, err
	}
	// The loaded module is the other version, whatever driver this machine really runs.
	nvml.ProcVersion = filepath.Join(dir, "nvidia-version")
	if err := os.WriteFile(nvml.ProcVersion, []byte(fakeProcVersion), 0o644); err != nil {
		return nil, err
	}
	if err := os.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH")); err != nil {
		return nil, err
	}
	s := telemetry.NewSampler(st, host, ex.Usage, func() string {
		if a, ok := mgr.Active(); ok {
			return a.Name
		}
		return ""
	})
	mgr.SetGPUUnusable(s.Unusable)
	go s.Run(ctx, time.Second)
	return s, nil
}

func main() {
	if len(os.Args) > 1 && os.Args[1] == "engine" {
		if err := engine(os.Args[2:]); err != nil {
			log.Fatal(err)
		}
		return
	}
	flag.Parse()
	if !slices.Contains([]string{gpuOK, gpuUnusable}, *gpu) {
		log.Fatalf("-gpu %q: want %s or %s", *gpu, gpuOK, gpuUnusable)
	}
	if !slices.Contains([]string{fixtureFull, fixtureTrio, fixtureSingle, fixtureEmpty, fixtureMac, fixtureCPU, fixtureNoGPU}, *fixture) {
		log.Fatalf("-fixture %q: want %s, %s, %s, %s, %s, %s or %s", *fixture, fixtureFull, fixtureTrio, fixtureSingle, fixtureMac, fixtureCPU, fixtureEmpty, fixtureNoGPU)
	}
	if err := run(); err != nil {
		log.Fatal(err)
	}
}

// engine is the fake model server: it listens, answers /v1/models with 503 until ready, then 200.
func engine(args []string) error {
	fl := flag.NewFlagSet("engine", flag.ExitOnError)
	name := fl.String("name", "", "model id to report")
	port := fl.Int("port", 0, "port to listen on")
	readyAfter := fl.Duration("ready-after", 0, "how long to report loading")
	_ = fl.Int("ctx", 0, "context length; ignored, accepted so a template's ${ctx} reaches the command line")
	if err := fl.Parse(args); err != nil {
		return err
	}
	if *name == "" || *port == 0 {
		return errors.New("engine: --name and --port are required")
	}
	ready := &atomic.Bool{}
	time.AfterFunc(*readyAfter, func() { ready.Store(true) })
	ln, err := net.Listen("tcp", net.JoinHostPort("127.0.0.1", strconv.Itoa(*port)))
	if err != nil {
		return err
	}
	srv := &http.Server{Handler: engineHandler(*name, ready), ReadHeaderTimeout: 10 * time.Second}
	return srv.Serve(ln)
}

// engineHandler serves GET /v1/models: 503 "loading model" until ready, then 200 listing the model as loaded.
func engineHandler(name string, ready *atomic.Bool) http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("/v1/models", func(w http.ResponseWriter, r *http.Request) {
		if !ready.Load() {
			http.Error(w, "loading model", http.StatusServiceUnavailable)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		fmt.Fprintf(w, `{"data":[{"id":%q,"status":{"value":"loaded"}}]}`, name)
	})
	return mux
}

// writeFixtures writes a registry-shaped cookbook under root: this Host's card and the peers', one host launch per
// fake model whose command runs this binary's engine subcommand (a native engine profile with ctx and ready settings
// for a tpl model), one recipe per model and per fleetRecipe, models.json, and the alias and dialect files.
// cookbook.Load reads it and launch.Render renders it, so the Manager takes the same path it takes in production.
// fixture says how much of that to write: the empty fixture has the card and nothing to run on it, the single one
// leaves out the peers' cards, recipes and alias.
func writeFixtures(root, exe string, portBase int, fixture string) error {
	if fixture == fixtureNoGPU {
		fixture = fixtureSingle // the Cookbook of a Host with no card is the Registry's: recipes for the cards it knows
	}
	aliases, dialects := map[string]string{}, map[string]string{}
	known := fixtureModels
	if fixture == fixtureEmpty {
		known = map[string]any{starterModel.model: starterMeta}
	}
	files := map[string]any{
		filepath.Join("cards", cardID+".json"): map[string]any{
			"id": cardID, "name": "Fake 32 GB card", "vendor": "nvidia", "backend": "none", "vram_gb": 32,
		},
		"models.json": map[string]any{"models": known},
	}
	if fixture == fixtureMac {
		files[filepath.Join("cards", cardID+".json")] = map[string]any{
			"id": cardID, "name": "Fake Mac, 32 GB", "vendor": "apple", "backend": "metal", "vram_gb": 32,
			"match": map[string]any{"unifiedMemory": true},
		}
	}
	if fixture == fixtureCPU {
		files[filepath.Join("cards", cardID+".json")] = map[string]any{
			"id": cardID, "name": "Fake CPU", "vendor": "cpu", "backend": "cpu", "vram_gb": 0,
		}
	}
	if fleeted(fixture) {
		for _, card := range []string{peerCard, downCard} {
			files[filepath.Join("cards", card+".json")] = map[string]any{
				"id": card, "name": card, "vendor": "nvidia", "backend": "none", "vram_gb": 24,
			}
		}
	}
	for _, r := range recipesOf(fixture) {
		i := slices.Index(fleetRecipes, r)
		port := portBase + fleetPortOff + i
		launch := map[string]any{
			"id":      r.launchID(),
			"kind":    "host",
			"engine":  "fake",
			"port":    port,
			"ctx":     131072,
			"cards":   max(r.cards, 1),
			"command": []string{exe, "engine", "--name", r.model, "--port", strconv.Itoa(port), "--ready-after", "1s"},
		}
		if r.image {
			launch["capability"] = "image"
		}
		if r.ramGB > 0 {
			launch["needs"] = map[string]any{"host_ram_gb": r.ramGB}
		}
		if r.weightsAt != "" {
			repo, rev, _ := strings.Cut(fakeWeights, "@")
			launch["weights"] = []map[string]any{{"repo": repo, "revision": rev, "at": r.weightsAt, "layout": "dir", "files": []string{}}}
		}
		if r.nix {
			launch["install"] = "nix:/nix/store/00000000000000000000000000000000-fake-engine"
			launch["nix"] = map[string]any{"package": "fake-engine"}
		}
		files[filepath.Join("launches", r.launchID()+".json")] = launch
		files[filepath.Join("recipes", r.card, r.stem+".json")] = map[string]any{
			"model":   r.model,
			"weights": fakeWeights,
			"engine":  r.launchID() + "@dev",
			"set":     map[string]any{},
			"card":    r.card,
			"proof":   []map[string]any{{"at": "2026-11-20", "tps": r.tps, "prefill": r.tps * 12, "reported": r.reported}},
		}
		dialects[r.launchID()] = "basalt"
	}
	if fixture == fixtureEmpty {
		writeStarter(files, exe, portBase)
		dialects[starterModel.launchID()] = "basalt"
	}
	for _, m := range fakeModels {
		if fixture == fixtureEmpty {
			break
		}
		if m.tpl {
			repo, rev, _ := strings.Cut(fakeWeights, "@")
			files[filepath.Join("engines", m.launchID()+".json")] = map[string]any{
				"id":     m.launchID(),
				"kind":   "host",
				"engine": "fake",
				"port":   portBase + m.off,
				"command": []string{exe, "engine", "--name", m.model, "--port", strconv.Itoa(portBase + m.off),
					"--ready-after", "${ready}", "--ctx", "${ctx}"},
				"weights":  []map[string]any{{"repo": repo, "revision": rev, "at": "models", "layout": "dir", "files": []string{}}},
				"defaults": map[string]any{"ctx": m.ctx, "seqs": 1, "vision": m.vis, "ready": m.ready},
			}
		} else {
			files[filepath.Join("launches", m.launchID()+".json")] = map[string]any{
				"id":      m.launchID(),
				"kind":    "host",
				"engine":  "fake",
				"port":    portBase + m.off,
				"ctx":     m.ctx,
				"vision":  m.vis,
				"command": []string{exe, "engine", "--name", m.model, "--port", strconv.Itoa(portBase + m.off), "--ready-after", m.ready},
			}
		}
		files[filepath.Join("recipes", cardID, m.stem+".json")] = map[string]any{
			"model":   m.model,
			"weights": fakeWeights,
			"engine":  m.launchID() + "@dev",
			"set":     map[string]any{},
			"card":    cardID,
		}
		aliases[m.alias] = m.recipeID()
		dialects[m.launchID()] = "basalt" // the fake engine ignores reasoning effort; any known dialect will do
	}
	// atlas-120b needs more RAM than this Host has, so its Start answers with a no-room failure the UI offers
	// "Start anyway" for; a forced start runs the fake engine.
	if fixture != fixtureEmpty {
		aliases["atlas"] = cardID + "/atlas-120b.fake.128k"
	}
	if fleeted(fixture) {
		aliases["glimmer"] = peerCard + "/glimmer-9b.fake.128k" // dev-peer's model in its rail
		aliases["flux-dev"] = peerCard + "/flux-dev.fake.1k"
	}
	if fleeted(fixture) {
		files[filepath.Join("vesta", "plans.json")] = fixturePlans
		files[filepath.Join("vesta", "pools.json")] = json.RawMessage(fixturePools)
		files[filepath.Join("vesta", "roles.json")] = fixtureRoles
	}
	files[filepath.Join("vesta", "aliases.json")] = aliases
	files[filepath.Join("vesta", "dialects.json")] = dialects
	for rel, v := range files {
		b, ok := v.(json.RawMessage) // a file written by hand stays as it is, whitespace and all
		if !ok {
			var err error
			if b, err = json.Marshal(v); err != nil {
				return err
			}
		}
		p := filepath.Join(root, rel)
		if err := os.MkdirAll(filepath.Dir(p), 0o700); err != nil {
			return err
		}
		if err := os.WriteFile(p, b, 0o600); err != nil {
			return err
		}
	}
	return nil
}

// gitInit commits the fixture cookbook in dir and pushes it to a bare origin, so Drafts saved from the UI commit and
// push as they do on a Host.
func gitInit(dir, origin string) error {
	for _, args := range [][]string{
		{"-C", dir, "init", "-q"},
		{"-C", dir, "config", "user.name", "vesta-devserver"},
		{"-C", dir, "config", "user.email", "vesta-devserver@localhost"},
		{"-C", dir, "config", "commit.gpgsign", "false"},
		{"-C", dir, "add", "-A"},
		{"-C", dir, "commit", "-q", "-m", "dev server fixture"},
		{"init", "-q", "--bare", origin},
		{"-C", dir, "remote", "add", "origin", origin},
		{"-C", dir, "push", "-q", "-u", "origin", "HEAD"},
	} {
		if out, err := exec.Command("git", args...).CombinedOutput(); err != nil {
			return fmt.Errorf("git %v: %w: %s", args, err, out)
		}
	}
	return nil
}

// portBaseOf is the port the fake engines' ports count from: the port of the listen address.
func portBaseOf(addr string) (int, error) {
	_, p, err := net.SplitHostPort(addr)
	if err != nil {
		return 0, fmt.Errorf("-addr %q: %w", addr, err)
	}
	base, err := strconv.Atoi(p)
	if err != nil || base < 1 || base+maxPortOffset > 65535 {
		return 0, fmt.Errorf("-addr %q: the fake engines take ports from the listen port up to +%d, so it must be a number from 1 to %d",
			addr, maxPortOffset, 65535-maxPortOffset)
	}
	return base, nil
}

func run() error {
	portBase, err := portBaseOf(*listen)
	if err != nil {
		return err
	}
	dir, err := os.MkdirTemp("", "vesta-devserver-")
	if err != nil {
		return err
	}
	defer os.RemoveAll(dir)
	for env, sub := range map[string]string{"XDG_CONFIG_HOME": "config", "XDG_STATE_HOME": "state", "XDG_DATA_HOME": "data"} {
		if err := os.Setenv(env, filepath.Join(dir, sub)); err != nil {
			return err
		}
	}
	for _, d := range []string{config.ConfigDir(), config.StateDir(), config.DataDir()} {
		if err := os.MkdirAll(d, 0o700); err != nil {
			return err
		}
	}
	exe, err := os.Executable()
	if err != nil {
		return err
	}
	macFixture = *fixture == fixtureMac // before seed, which takes the Mac's limit and RAM
	cookbookDir := filepath.Join(dir, "cookbook")
	if err := writeFixtures(cookbookDir, exe, portBase, *fixture); err != nil {
		return err
	}
	if !firstRun(*fixture) {
		if _, err := seedExams(dir, cookbookDir); err != nil {
			return err
		}
		if fleeted(*fixture) {
			seeded, err := cookbook.Load(cookbookDir, "cookbook")
			if err != nil {
				return err
			}
			if err := seedExamReports(cookbookDir, seeded); err != nil {
				return err
			}
			if err := seedRunReports(cookbookDir); err != nil {
				return err
			}
		}
	}
	if err := gitInit(cookbookDir, filepath.Join(dir, "cookbook-origin.git")); err != nil {
		return err
	}
	cat, err := cookbook.Load(cookbookDir, "cookbook")
	if err != nil {
		return err
	}
	liveCat := cookbook.NewLive(cat)
	reload := func() error {
		c, err := cookbook.Load(cookbookDir, "cookbook")
		if err != nil {
			return err
		}
		liveCat.Swap(c)
		return nil
	}
	dbPath := filepath.Join(config.StateDir(), "telemetry.db")
	if *db != "" { // read once: the dev server writes to its own copy
		b, err := os.ReadFile(*db)
		if err != nil {
			return err
		}
		if err := os.WriteFile(dbPath, b, 0o600); err != nil {
			return err
		}
	}
	st, err := telemetry.Open(dbPath)
	if err != nil {
		return err
	}
	defer st.Close()
	keys, err := clients.OpenKeys(config.ConfigDir())
	if err != nil {
		return err
	}
	if !firstRun(*fixture) && *db == "" {
		if *week {
			if err := seedWeek(st, time.Now(), weekHost{name: host, total: 32 * gib, games: true, clients: []string{"omp", "claude-code", "peer-" + peerHost + "/omp", "exam"},
				models: []weekModel{{fakeModels[0].stem, fakeModels[0].recipeID(), fakeModels[0].vram, 72}, {fakeModels[1].stem, fakeModels[1].recipeID(), fakeModels[1].vram, 118}}}); err != nil {
				return err
			}
		}
		if err := seed(st, time.Now()); err != nil {
			return err
		}
		if *foreign {
			if err := seedForeign(st, time.Now()); err != nil {
				return err
			}
		}
		if fleeted(*fixture) {
			if err := seedBusy(st, time.Now(), host, fakeModels[0], "peer-"+peerHost+"/omp"); err != nil {
				return err
			}
		}
	}

	cards := []string{cardID}
	if *fixture == fixtureNoGPU {
		cards = nil
	}
	h := config.Host{Name: host, Cookbook: cookbookDir, Cards: cards, Listen: []string{*listen}, Store: filepath.Join(dir, "store"), Yield: []string{"idol-demo.service"}}
	if err := writeStore(h.Store); err != nil {
		return err
	}
	var machine fit.Machine = fakeNixMachine{fit.Real}
	if macFixture {
		machine = macMachine{machine}
	}
	ex := newFakeExec(*claimAt, *claimFor)
	ex.berthDown.Store(*berth == "down")
	mgr := deploy.New(h, liveCat, ex, st)
	mgr.SetMachine(machine)
	mgr.SetYielder(newFakeYielder(*fixture))
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	var sampler *telemetry.Sampler
	if *gpu == gpuUnusable {
		if sampler, err = startSampler(ctx, dir, st, mgr, ex); err != nil {
			return err
		}
	}
	go func() {
		if err := mgr.Watch(ctx); err != nil && ctx.Err() == nil {
			log.Printf("watch: %v", err)
		}
	}()
	go live(ctx, st, mgr)
	if *foreign {
		go liveForeign(ctx, st)
	}

	codes := pairing.New(time.Now)
	stopping := make(chan struct{})
	ln, err := net.Listen("tcp", *listen)
	if err != nil {
		return err
	}
	var fl *fleet.Fleet
	if fleeted(*fixture) {
		fl, err = devFleet(ctx, dir, liveCat, "http://"+ln.Addr().String(), keys, stopping, *fixture == fixtureFull,
			filepath.Join(dir, "cookbook-origin.git"), *peerPull)
	} else {
		fl, err = fleet.Open(config.ConfigDir(), host) // no peers: a Fleet of this Host alone
	}
	if err != nil {
		return err
	}
	// wire wires the control API, the web UI and the endpoint — the graph production serves — over the fake engines;
	// the dev-peer's own endpoint, built in devFleet, stays minimal.
	usage := func(context.Context) ([]quota.Reading, error) { return nil, nil }
	if fleeted(*fixture) {
		usage = func(context.Context) ([]quota.Reading, error) { return fixtureReadings(time.Now()), nil }
	}
	w, err := wire.Build(wire.Adapters{Host: h, Catalog: liveCat, Manager: mgr, Keys: keys, Store: st, Fleet: fl,
		Pairing: codes, Stopping: stopping, Version: "dev", Drafts: &draft.Store{Dir: cookbookDir}, Reload: reload,
		Usage: usage, Sampler: sampler, Foreign: fakeForeign(), Machine: machine, Daemon: ex, Installer: install.New(ctx, h, liveCat, fakeNix{}),
		Start:    startFake(h, liveCat, machine, st, keys, *fixture),
		ExamRuns: exam.NewRunner(ctx, cookbookDir, fakeExamEnv{delay: 120 * time.Millisecond, cat: liveCat.Current})})
	if err != nil {
		return err
	}
	mux := w.Mux
	auditionRoutes(mux, keys, *fixture, liveCat, cookbookDir)
	poolsByHandRoute(mux, cookbookDir, reload)

	srv := &http.Server{Handler: mux, ReadHeaderTimeout: 10 * time.Second}
	code, _ := codes.Create("dev-browser")
	fmt.Printf("pair: http://%s/ui/pair#code=%s\n", ln.Addr(), code)

	serveErr := make(chan error, 1)
	go func() { serveErr <- srv.Serve(ln) }()
	select {
	case err := <-serveErr:
		return err
	case <-ctx.Done():
	}
	close(stopping)
	shutCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if err := srv.Shutdown(shutCtx); err != nil {
		log.Printf("shutdown: %v", err)
	}
	for _, s := range mgr.List() {
		if _, err := mgr.Down(shutCtx, s.Name); err != nil {
			log.Printf("down %s: %v", s.Name, err)
		}
	}
	return nil
}
