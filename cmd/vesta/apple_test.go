package main

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/vestahq/vesta/internal/config"
	"github.com/vestahq/vesta/internal/cookbook"
	"github.com/vestahq/vesta/internal/fit"
	"github.com/vestahq/vesta/internal/fit/fittest"
	"github.com/vestahq/vesta/internal/starter"
	"github.com/vestahq/vesta/internal/units"
)

// appleHost is a Mac of ram GiB on card, whose Registry is testdata/apple-registry: copies of the Registry's
// apple-m6-16gb recipe (Inkling 2 Mini at 2 x 64K, proven on a real M6 16 GB) and apple-m4-24gb recipe (Qwen3.8 27B at
// 200K, the one a tester's M6 24 GB was given and swapped with). The weights' sizes and KV caches are theirs (the
// hub's listing, and the KV cache their GGUF headers give for the launches' contexts); nothing is fetched.
func appleHost(t *testing.T, card string, ram uint64, cookbookFiles ...cookbook.SeedFile) config.Host {
	t.Helper()
	root := t.TempDir()
	cook := filepath.Join(root, "cookbook")
	writeFile(t, filepath.Join(cook, "vesta/aliases.json"), "{}")
	for _, f := range cookbookFiles {
		writeFile(t, filepath.Join(cook, f.Path), f.Body)
	}
	reg, err := filepath.Abs("testdata/apple-registry")
	if err != nil {
		t.Fatal(err)
	}
	h := config.Host{Name: "mac", Cards: []string{card}, Cookbook: cook, Registry: config.Registries{{Name: "registry", Path: reg}},
		Store: filepath.Join(root, "store"), Executor: config.ExecutorLocal}
	sizes := map[string]uint64{
		"oracomputing/Inkling-2-Mini-Ora-GGUF": 7764270688,
		"unsloth/Qwen3.8-27B-GGUF":             10934860704 + 931146432,
		"LiquidAI/LFM3-1.7B-GGUF":              1049615680,
	}
	kv := map[string]uint64{
		"llama.cpp-metal-inkling-2-mini-ora-24bpw-64k-x2-apple-m6-16gb": 3442 * units.MiB,
		"llama.cpp-metal-qwen3.8-27b-ud-iq3-xxs-mtp-200k":               3604 * units.MiB,
		"llama.cpp-metal-lfm3-1.7b-qad-q4-0-32k":                        205 * units.MiB,
	}
	prevM, prevEnv, prevLeft, prevKV := starterMachine, starterEnv, weightsLeft, launchKV
	t.Cleanup(func() { starterMachine, starterEnv, weightsLeft, launchKV = prevM, prevEnv, prevLeft, prevKV })
	starterMachine = fittest.Machine{RAM: ram * units.GiB, DiskFree: 500 * units.GiB}
	starterEnv = func() (bool, bool) { return false, false }
	weightsLeft = func(_ context.Context, _ config.Host, w cookbook.Weights) (uint64, error) { return sizes[w.Repo], nil }
	launchKV = func(_ context.Context, _ config.Host, l cookbook.Launch) (fit.KV, bool) {
		return fit.KV{Bytes: kv[l.ID], Tokens: uint64(l.Ctx * l.Seqs)}, kv[l.ID] > 0
	}
	return h
}

func appleSuggest(t *testing.T, h config.Host) (starter.Result, starter.Input) {
	t.Helper()
	_, cat, err := loadMerged(h)
	if err != nil {
		t.Fatal(err)
	}
	in, err := starterInput(h, cat)
	if err != nil {
		t.Fatal(err)
	}
	return starter.Select(in, starter.Options{All: true}), in
}

// An M6 with 24 GB, which no card file names, is offered the recipe proven on an M6 with 16 GB: it fits with the
// reserve once its KV cache is counted. The M4's 200K recipe is another chip's and is not offered. The tester's M6 24 GB
// was written down as an M4 and offered nothing that fit.
func TestTryOffersTheM6RecipeOnALargerM6(t *testing.T) {
	res, in := appleSuggest(t, appleHost(t, "apple-m6-24gb", 24))
	if len(res.Picks) == 0 {
		t.Fatalf("no pick: %s; rejected %+v", res.Why, res.Rejected)
	}
	p := res.Picks[0]
	if p.Recipe != "apple-m6-24gb/inkling-2-mini.llama.cpp.64k.ora24" || p.ProvenOn != "apple-m6-16gb" || p.Unproven {
		t.Fatalf("pick %+v; want the M6 16 GB recipe, proven on apple-m6-16gb", p)
	}
	if want := "32 tok/s proven on apple-m6-16gb, the same chip with less memory"; p.Evidence() != want {
		t.Errorf("evidence %q, want %q", p.Evidence(), want)
	}
	for _, c := range in.Candidates {
		if strings.Contains(c.Recipe, "qwen3.8-27b") {
			t.Errorf("the M4's recipe is a candidate on an M6: %+v", c)
		}
	}
}

// The 200K Qwen3.8 27B of the M4 24 GB does not fit its own card once its KV cache is counted against the GPU memory
// limit (two thirds of 24 GiB) with the reserve: before, the card counted as 24 GiB of VRAM (its file does not say
// unifiedMemory) and the cache was not counted, and it started and swapped.
func TestTryRefusesThe200KRecipeOnA24GBMac(t *testing.T) {
	res, _ := appleSuggest(t, appleHost(t, "apple-m4-24gb", 24))
	if len(res.Picks) != 0 {
		t.Fatalf("picks %+v; want none", res.Picks)
	}
	if len(res.Rejected) != 1 || res.Rejected[0].Stage != starter.StageFit || !strings.Contains(res.Rejected[0].Reason, "KV cache") {
		t.Fatalf("rejected %+v; want the 200K recipe refused for its size with its KV cache", res.Rejected)
	}
}

// A Mac of a chip no recipe is proven on gets the Apple starter vesta init writes into its Cookbook: unproven, picked
// only because nothing proven qualifies, and small enough for 16 GB.
func TestTryFallsBackToTheAppleStarter(t *testing.T) {
	seeds, err := cookbook.AppleStarter("apple-m3-16gb")
	if err != nil {
		t.Fatal(err)
	}
	res, _ := appleSuggest(t, appleHost(t, "apple-m3-16gb", 16, seeds...))
	if len(res.Picks) != 1 || !res.Picks[0].Unproven || res.Picks[0].Recipe != "apple-m3-16gb/lfm3-1.7b.llama.cpp.32k" {
		t.Fatalf("picks %+v (%s); want the Apple starter, unproven", res.Picks, res.Why)
	}
	// On the M6, the proven recipe goes first and the starter is not offered.
	seeds, err = cookbook.AppleStarter("apple-m6-24gb")
	if err != nil {
		t.Fatal(err)
	}
	res, _ = appleSuggest(t, appleHost(t, "apple-m6-24gb", 24, seeds...))
	if len(res.Picks) != 1 || res.Picks[0].Unproven {
		t.Fatalf("picks %+v; want the proven M6 recipe alone", res.Picks)
	}
}

// The Apple starter's recipe passes the Cookbook's check on any Mac, a card no file names included.
func TestAppleStarterPassesTheCheck(t *testing.T) {
	seeds, err := cookbook.AppleStarter("apple-m6-24gb")
	if err != nil {
		t.Fatal(err)
	}
	h := appleHost(t, "apple-m6-24gb", 24, seeds...)
	cat, err := loadCatalogFrom(h.Cookbook, h.Registry, h.Cards)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(h.Cookbook, "recipes/apple/apple-m6-24gb/lfm3-1.7b.llama.cpp.32k.json")); err != nil {
		t.Fatal(err)
	}
	if c := cat.Cards["apple-m6-24gb"]; c.Name != "Apple M6" || c.VRAMGB != 24 || c.Vendor != "apple" {
		t.Errorf("card %+v; want an Apple M6 of 24 GB", c)
	}
}
