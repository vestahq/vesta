// Package starter picks the model a Host should try first. It is a pure function over a snapshot of the Host's recipes:
// the caller reads the Registry, the machine and fit's verdicts, and Select applies the policy of the onboarding design
// (section 5): a recipe this Host can install and run, that fits its card with a reserve, that a proof for this card
// shows answering chat and tools at a usable speed, that downloads within a budget; best Artificial Analysis index first.
package starter

import (
	"cmp"
	"fmt"
	"slices"
	"strings"

	"github.com/vestahq/vesta/internal/cookbook"
	"github.com/vestahq/vesta/internal/units"
)

const (
	// ReservePercent of the card's memory is left free: a recipe needs at most 85 % of it.
	ReservePercent = 15
	// MinTPS is the slowest proven decode speed a first model may have.
	MinTPS = 20
	// DiskMargin is what the disk keeps free beyond the download.
	DiskMargin = 5 * units.GiB
	// DefaultMaxDownload is the download budget when the caller names none.
	DefaultMaxDownload = 8 * units.GiB
)

// Candidate is one recipe of the Host's cards with what the caller knows of it. Sizes are bytes; 0 is unknown.
type Candidate struct {
	Recipe string  `json:"recipe"`
	Model  string  `json:"model"`
	Card   string  `json:"card"`
	Index  float64 `json:"index,omitempty"` // Artificial Analysis index; 0 for an unrated model
	// Proofs are the recipe's proofs on its card.
	Proofs []cookbook.Proof `json:"-"`
	// Memory is the card memory the recipe may use: the card's, or a unified Host's GPU limit.
	Memory uint64 `json:"-"`
	// Need is the card memory the recipe takes: the weights' size and its KV cache plus 10 % when nothing better is
	// known.
	Need uint64 `json:"need,omitempty"`
	// Download is what still has to be fetched: the weights not in the store; 0 for an installed recipe.
	Download uint64 `json:"download,omitempty"`
	// Installable is false for a launch this Host cannot install itself; Manual says what the owner would do, or why.
	Installable bool   `json:"installable"`
	Manual      string `json:"manual,omitempty"`
	// Short is "" when the Host has the RAM and the card the launch needs, else why not (fit's Verdict.Room and Card).
	Short string `json:"short,omitempty"`
	// Own is true for a recipe of the Cookbook, which may be picked without a proof when no proven recipe qualifies.
	Own bool `json:"own,omitempty"`
	// ProvenOn is the smaller Mac of the same chip whose proofs a recipe carries (cookbook.Recipe.Kin); "" when they are
	// its own card's.
	ProvenOn string `json:"proven_on,omitempty"`
}

// Evidence is what a pick's speed is: "32 tok/s proven on this card", or on the smaller Mac it was proven on, or that
// nothing proves it.
func (p Pick) Evidence() string {
	switch {
	case p.Unproven:
		return "no proof on this card yet; the Cookbook's own recipe"
	case p.ProvenOn != "":
		return fmt.Sprintf("%.0f tok/s proven on %s, the same chip with less memory", p.TPS, p.ProvenOn)
	}
	return fmt.Sprintf("%.0f tok/s proven on this card", p.TPS)
}

// Input is the snapshot Select reads.
type Input struct {
	Candidates []Candidate
	// DiskFree is the free bytes of the weights store; 0 is unknown and never says no.
	DiskFree uint64
	// Override is the Cookbook's vesta/starter.json: model names that go first, in this order.
	Override []string
	// Card names the Host's card for messages.
	Card string
}

// Options are what the caller asks for.
type Options struct {
	N           int    // how many to return; 0 means all
	MaxDownload uint64 // the download budget; 0 means DefaultMaxDownload
	All         bool   // keep the rejected as well, with their reasons
}

// Stage numbers the gates a recipe passes in order; a rejection records the first it failed.
type Stage int

const (
	StageInstall  Stage = iota // this Host can install and run the launch
	StageFit                   // RAM, card memory with the reserve, disk
	StageProof                 // a proof for this card with chat and tools gates at MinTPS
	StageDownload              // the download is within the budget
	StagePassed
)

// Rejected is a recipe that is not a pick and why.
type Rejected struct {
	Candidate
	Stage  Stage  `json:"stage"`
	Reason string `json:"reason"`
}

// Pick is a recipe to try first.
type Pick struct {
	Candidate
	TPS float64 `json:"tps"` // the best qualifying proof
	// Installed is true when nothing has to be downloaded.
	Installed bool `json:"installed"`
	// Pinned is true when the Cookbook's starter.json named the model.
	Pinned bool `json:"pinned,omitempty"`
	// Unproven is true for a recipe of the Cookbook with no proof, picked because no proven recipe qualifies (the
	// Apple starter vesta init writes on a Mac).
	Unproven bool `json:"unproven,omitempty"`
}

// Result is what Select found. With no Picks, Why says why and Closest the nearest recipe that failed.
type Result struct {
	Picks    []Pick     `json:"picks"`
	Rejected []Rejected `json:"rejected,omitempty"`
	Why      string     `json:"why,omitempty"`
	Closest  *Rejected  `json:"closest,omitempty"`
}

// Select applies the policy to in. One recipe per model is kept: the first in order. When no recipe qualifies, the
// Cookbook's own recipes that have no proof at all, and pass every other gate, are picked instead, marked Unproven.
func Select(in Input, o Options) Result {
	budget := o.MaxDownload
	if budget == 0 {
		budget = DefaultMaxDownload
	}
	var picks []Pick
	var rejected []Rejected
	for _, c := range in.Candidates {
		tps, stage, why := judge(c, in.DiskFree, budget, false)
		if stage != StagePassed {
			rejected = append(rejected, Rejected{Candidate: c, Stage: stage, Reason: why})
			continue
		}
		picks = append(picks, Pick{Candidate: c, TPS: tps, Installed: c.Download == 0, Pinned: slices.Contains(in.Override, c.Model)})
	}
	if len(picks) == 0 {
		for _, r := range rejected {
			if r.Own && r.Stage == StageProof && !slices.ContainsFunc(r.Proofs, func(p cookbook.Proof) bool { return !p.Withdrawn }) {
				if _, stage, _ := judge(r.Candidate, in.DiskFree, budget, true); stage == StagePassed {
					picks = append(picks, Pick{Candidate: r.Candidate, Installed: r.Download == 0, Pinned: slices.Contains(in.Override, r.Model), Unproven: true})
				}
			}
		}
	}
	slices.SortFunc(picks, func(a, b Pick) int {
		return cmp.Or(
			cmp.Compare(overrideRank(in.Override, a.Model), overrideRank(in.Override, b.Model)),
			-cmp.Compare(a.Index, b.Index), // unrated is 0, so last
			cmp.Compare(a.Need, b.Need),
			-cmp.Compare(a.TPS, b.TPS),
			cmp.Compare(a.Recipe, b.Recipe))
	})
	seen := map[string]bool{}
	picks = slices.DeleteFunc(picks, func(p Pick) bool {
		dup := seen[p.Model]
		seen[p.Model] = true
		return dup
	})
	if o.N > 0 && len(picks) > o.N {
		picks = picks[:o.N]
	}
	res := Result{Picks: picks}
	if o.All {
		res.Rejected = rejected
	}
	if len(picks) == 0 {
		res.Why, res.Closest = explain(in, rejected)
	}
	return res
}

// overrideRank is the position of model in the override list, or past its end.
func overrideRank(override []string, model string) int {
	if i := slices.Index(override, model); i >= 0 {
		return i
	}
	return len(override)
}

// judge runs c through the gates. It returns the best qualifying speed when c passes, else the gate it failed and why.
// unproven lets c past the proof gate. A size that is unknown fails the fit gate only once the proof gate is passed, so
// it never hides why a recipe would not qualify anyway.
func judge(c Candidate, diskFree, budget uint64, unproven bool) (float64, Stage, string) {
	if !c.Installable {
		return 0, StageInstall, cmp.Or(c.Manual, "this Host cannot install it") + ": install it yourself"
	}
	if c.Short != "" {
		return 0, StageFit, c.Short
	}
	if c.Need > 0 && c.Memory > 0 && c.Need > c.Memory*(100-ReservePercent)/100 {
		return 0, StageFit, fmt.Sprintf("needs about %s of the card's %s (weights and KV cache); %d %% stays free", units.Bytes(c.Need), units.Bytes(c.Memory), ReservePercent)
	}
	if diskFree > 0 && c.Download > 0 && c.Download+DiskMargin > diskFree {
		return 0, StageFit, fmt.Sprintf("needs %s of disk (download and %s to spare); %s is free", units.Bytes(c.Download+DiskMargin), units.Bytes(DiskMargin), units.Bytes(diskFree))
	}
	tps, why := proof(c.Proofs)
	if why != "" && !unproven {
		return 0, StageProof, why
	}
	if c.Need == 0 {
		return 0, StageFit, "the size of its weights could not be read from Hugging Face, so it is not known to fit: check the network (and HF_TOKEN for a gated repo), then run it again"
	}
	if c.Download > budget {
		return 0, StageDownload, fmt.Sprintf("downloads %s, over the %s budget", units.Bytes(c.Download), units.Bytes(budget))
	}
	return tps, StagePassed, ""
}

// Qualifies reports whether some proof in ps shows chat and tools at MinTPS.
func Qualifies(ps []cookbook.Proof) bool {
	_, why := proof(ps)
	return why == ""
}

// proof is the best speed among the proofs that show chat and tools and reach MinTPS; else why none does.
func proof(ps []cookbook.Proof) (float64, string) {
	var best float64
	live, gated, slow := 0, 0, 0
	for _, p := range ps {
		if p.Withdrawn {
			continue
		}
		live++
		g := strings.Fields(p.Gates)
		if !slices.Contains(g, "chat") || !slices.Contains(g, "tools") {
			continue
		}
		gated++
		if p.TPS < MinTPS {
			slow++
			continue
		}
		best = max(best, p.TPS)
	}
	switch {
	case best > 0:
		return best, ""
	case live == 0:
		return 0, "no proof for this card"
	case gated == 0:
		return 0, "no proof for this card passed the chat and tools gates"
	default:
		return 0, fmt.Sprintf("proven under %d tok/s on this card", MinTPS)
	}
}

// explain says why nothing is picked, and names the recipe that came nearest.
func explain(in Input, rejected []Rejected) (string, *Rejected) {
	card := cmp.Or(in.Card, "this card")
	if len(rejected) == 0 {
		return "the Registry and the Cookbook have no recipe for " + card, nil
	}
	counts := map[Stage]int{}
	for _, r := range rejected {
		counts[r.Stage]++
	}
	var parts []string
	for _, s := range []struct {
		st   Stage
		what string
	}{
		{StageInstall, "cannot be installed by Vesta here"},
		{StageFit, "do not fit with a %d %% reserve"},
		{StageProof, "lack a proof on this card with chat and tools at %d tok/s"},
		{StageDownload, "are over the download budget"},
	} {
		if n := counts[s.st]; n > 0 {
			what := s.what
			switch s.st {
			case StageFit:
				what = fmt.Sprintf(what, ReservePercent)
			case StageProof:
				what = fmt.Sprintf(what, MinTPS)
			}
			parts = append(parts, fmt.Sprintf("%d %s", n, what))
		}
	}
	why := fmt.Sprintf("none of the %d recipes for %s qualifies: %s", len(rejected), card, strings.Join(parts, "; "))
	best := slices.MaxFunc(rejected, func(a, b Rejected) int {
		return cmp.Or(
			cmp.Compare(a.Stage, b.Stage),
			-cmp.Compare(a.Download, b.Download),
			cmp.Compare(a.Index, b.Index),
			-strings.Compare(a.Recipe, b.Recipe))
	})
	return why, &best
}
