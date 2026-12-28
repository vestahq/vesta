package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"text/tabwriter"
	"time"

	"github.com/vestahq/vesta/internal/config"
	"github.com/vestahq/vesta/internal/cookbook"
	"github.com/vestahq/vesta/internal/discover"
	"github.com/vestahq/vesta/internal/fit"
	"github.com/vestahq/vesta/internal/gpumem"
	"github.com/vestahq/vesta/internal/starter"
	"github.com/vestahq/vesta/internal/strictjson"
	"github.com/vestahq/vesta/internal/units"
	"github.com/vestahq/vesta/internal/weights"
)

func init() {
	commands["suggest"] = command{usage: "suggest [--n N] [--max-download SIZE] [--all]", json: true, run: runSuggest,
		flags: func(string) *flag.FlagSet { fs, _ := suggestFlags(); return fs }}
}

type suggestOptions struct {
	n           int
	maxDownload string
	all         bool
}

func suggestFlags() (*flag.FlagSet, *suggestOptions) {
	o := &suggestOptions{}
	fs := newFlagSet("suggest")
	fs.IntVar(&o.n, "n", 3, "list at most `N` recipes")
	fs.StringVar(&o.maxDownload, "max-download", "8GiB", "skip recipes that download more than `SIZE`")
	fs.BoolVar(&o.all, "all", false, "also list the recipes that did not qualify, with the reason")
	return fs, o
}

// starterFile is the Cookbook's list of model names a first run tries before the others.
const starterFile = "vesta/starter.json"

// suggestion is what `suggest --json` prints.
type suggestion struct {
	Card     string             `json:"card"`
	Picks    []starter.Pick     `json:"picks"`
	Rejected []starter.Rejected `json:"rejected,omitempty"`
	Why      string             `json:"why,omitempty"`
	Closest  *starter.Rejected  `json:"closest,omitempty"`
}

// runSuggest lists the recipes to try first on this Host. It reads host.json, the Cookbook and the Registry and the
// machine, not the daemon, so it works before anything is installed.
func runSuggest(args []string, out io.Writer) error {
	fs, o := suggestFlags()
	if err := fs.Parse(args); err != nil {
		return usageWhy("suggest", "", err.Error())
	}
	if fs.NArg() != 0 {
		return usageWhy("suggest", "", fmt.Sprintf("unexpected %q", fs.Arg(0)))
	}
	if o.n < 1 {
		return usageWhy("suggest", "", "--n must be at least 1")
	}
	budget, err := units.ParseSize(o.maxDownload)
	if err != nil {
		return usageWhy("suggest", "", "--max-download: "+err.Error())
	}
	res, card, err := suggestHere(starter.Options{N: o.n, MaxDownload: budget, All: o.all})
	if err != nil {
		return err
	}
	if jsonOut {
		if res.Picks == nil {
			res.Picks = []starter.Pick{}
		}
		return printJSON(out, suggestion{Card: card, Picks: res.Picks, Rejected: res.Rejected, Why: res.Why, Closest: res.Closest})
	}
	printSuggestion(out, res, o.all)
	return nil
}

// suggestHere is starter.Select over this Host's recipes. card is what the messages call the Host's card.
func suggestHere(o starter.Options) (starter.Result, string, error) {
	h, _, cat, err := mergedCatalog()
	if err != nil {
		return starter.Result{}, "", err
	}
	in, err := starterInput(h, cat)
	if err != nil {
		return starter.Result{}, "", err
	}
	return starter.Select(in, o), in.Card, nil
}

// starterMachine is the machine starterInput reads the room and memory of; tests replace it.
var starterMachine = fit.Real

// starterEnv says what this machine can install with; tests replace it.
var starterEnv = func() (docker, nix bool) {
	_, derr := exec.LookPath("docker")
	_, nerr := exec.LookPath("nix")
	return derr == nil, nerr == nil
}

// starterInput reads the snapshot Select works on: every recipe of the Host's cards that is not a Draft, with its
// fit verdict, its weights' size and whether this machine can install its launch.
func starterInput(h config.Host, cat *cookbook.Catalog) (starter.Input, error) {
	docker, nix := starterEnv()
	override, err := readStarter(h.Cookbook)
	if err != nil {
		return starter.Input{}, err
	}
	m := starterMachine
	room := m.Room(h)
	mem := m.Memory(h, gpumem.Unified(h, cat.Cards))
	var sized []sizing
	in := starter.Input{Override: override, DiskFree: room.DiskFree, Card: strings.Join(h.Cards, ", ")}
	for _, r := range cat.Recipes {
		if r.Draft || !slices.Contains(h.Cards, r.Card) {
			continue
		}
		v, err := fit.Of(h, m, cat, nil, r)
		if errors.Is(err, fit.ErrNoLaunch) {
			continue
		}
		if err != nil {
			return starter.Input{}, err
		}
		c := starter.Candidate{Recipe: r.ID, Model: r.Model, Card: r.Card, Proofs: r.Proof, Short: cmpOr(v.Room, v.Card),
			Own: r.Source == config.CookbookSource, ProvenOn: r.Kin}
		c.Index, _ = discover.IndexOf(cat, r.Model)
		c.Installable, c.Manual = installable(v.Launch, docker, nix)
		c.Memory = uint64(cat.Cards[r.Card].VRAMGB) * units.GiB
		if mem.Unified {
			c.Memory = mem.Limit
		}
		// The card memory it takes: its weights and its KV cache x 1.10 (Fit's estimate), the KV cache read from the
		// weights' header (on this Host, else from the hub along with their size).
		wanted := c.Installable && c.Short == ""
		switch disk := v.NeedGiB("disk_gb"); {
		case disk > 0:
			c.Need = uint64((disk*units.GiB + float64(v.KV.Bytes)) * 1.1)
			if len(v.Missing) > 0 {
				c.Download = uint64(disk * units.GiB)
				if wanted {
					sized = append(sized, sizing{at: len(in.Candidates), launch: v.Launch, kvOnly: true})
				}
			}
		case len(v.Missing) == 0 && v.OnDisk() > 0:
			c.Need = (v.OnDisk() + v.KV.Bytes) * 11 / 10
		case len(v.Missing) > 0 && wanted:
			sized = append(sized, sizing{at: len(in.Candidates), weights: v.Missing, launch: v.Launch})
		}
		in.Candidates = append(in.Candidates, c)
	}
	sizeFromHub(h, in.Candidates, sized)
	return in, nil
}

func cmpOr(a, b string) string {
	if a != "" {
		return a
	}
	return b
}

// sizing is a candidate whose weights are not on this Host: its index in the snapshot, the weights to list when the
// Registry does not say their size, and its launch, whose KV cache the weights' header sizes. kvOnly is set when the
// size is known and only the KV cache is to be added.
type sizing struct {
	at      int
	weights []cookbook.Weights
	launch  cookbook.Launch
	kvOnly  bool
}

// weightsLeft is the bytes still to download for w (weights.Remaining); tests replace it.
var weightsLeft = weights.Remaining

// sizeFromHub fills Need and Download of the candidates in sized from the weights' listing (the Cookbook's weights
// lock, else the hub), and adds the KV cache their header gives. They run together, each for at most sizeWait; one
// whose listing cannot be read stays of unknown size, and is not suggested. A KV cache that cannot be read adds
// nothing: the fit of the weights alone is still worth saying.
func sizeFromHub(h config.Host, cs []starter.Candidate, sized []sizing) {
	var wg sync.WaitGroup
	for _, s := range sized {
		wg.Add(1)
		go func() {
			defer wg.Done()
			ctx, cancel := context.WithTimeout(context.Background(), sizeWait)
			defer cancel()
			kv, _ := launchKV(ctx, h, s.launch)
			if s.kvOnly {
				cs[s.at].Need += kv.Bytes * 11 / 10
				return
			}
			var total uint64
			for _, w := range s.weights {
				n, err := weightsLeft(ctx, h, w)
				if err != nil {
					return
				}
				total += n
			}
			cs[s.at].Download, cs[s.at].Need = total, (total+kv.Bytes)*11/10
		}()
	}
	wg.Wait()
}

// launchKV is a launch's KV cache (fit.KVCache); tests replace it.
var launchKV = fit.KVCache

// sizeWait bounds the listing of one recipe's weights.
const sizeWait = 8 * time.Second

// installable says whether vesta install can make l run on this machine, else what its owner would do.
func installable(l cookbook.Launch, docker, nix bool) (bool, string) {
	switch {
	case l.Nix != nil:
		if !nix {
			return false, "needs Nix, which is not installed"
		}
		return true, ""
	case l.Archive != nil:
		return true, ""
	case l.Kind != "host" && l.Image != "":
		if !docker {
			return false, "needs Docker, which is not installed"
		}
		return true, ""
	case l.Install != "":
		return false, "vesta install does not install its engine"
	}
	return false, "no installer for this launch"
}

// readStarter reads the Cookbook's vesta/starter.json, a list of model names; a Cookbook without one gives none.
func readStarter(cookbookDir string) ([]string, error) {
	if cookbookDir == "" {
		return nil, nil
	}
	b, err := os.ReadFile(filepath.Join(cookbookDir, filepath.FromSlash(starterFile)))
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var names []string
	if err := strictjson.Decode(b, &names); err != nil {
		return nil, fmt.Errorf("%s: want a list of model names: %w", starterFile, err)
	}
	return names, nil
}

func printSuggestion(out io.Writer, res starter.Result, all bool) {
	if len(res.Picks) == 0 {
		printWrapped(out, "", "", "No recipe qualifies as a first model: "+res.Why+".")
		if c := res.Closest; c != nil {
			printWrapped(out, "closest: ", "  ", fmt.Sprintf("%s (%s)", c.Recipe, c.Reason))
		}
	} else {
		tw := tabwriter.NewWriter(out, 0, 0, 2, ' ', 0)
		fmt.Fprintln(tw, "RECIPE\tINDEX\tTOK/S\tDOWNLOAD")
		for _, p := range res.Picks {
			index, dl := "-", "installed"
			if p.Index > 0 {
				index = fmt.Sprintf("%.0f", p.Index)
			}
			if !p.Installed {
				dl = units.Bytes(p.Download)
			}
			tps := fmt.Sprintf("%.0f", p.TPS)
			switch {
			case p.Unproven:
				tps = "unproven"
			case p.ProvenOn != "":
				tps += " (" + p.ProvenOn + ")"
			}
			fmt.Fprintf(tw, "%s\t%s\t%s\t%s\n", p.Recipe, index, tps, dl)
		}
		_ = tw.Flush()
		fmt.Fprintf(out, "try the first: vesta try  (or vesta try RECIPE)\n")
	}
	if all && len(res.Rejected) > 0 {
		fmt.Fprintln(out, "\nnot suggested:")
		for _, r := range res.Rejected {
			printWrapped(out, "  "+r.Recipe+": ", "    ", r.Reason)
		}
	}
}
