package starter

import (
	"slices"
	"strings"
	"testing"

	"github.com/vestahq/vesta/internal/cookbook"
	"github.com/vestahq/vesta/internal/units"
)

var good = []cookbook.Proof{{Gates: "load chat reasoning tools context speed", TPS: 50}}

func cand(id, model string, index float64, needGiB, dlGiB float64) Candidate {
	return Candidate{Recipe: "rtx/" + id, Model: model, Card: "rtx", Index: index, Proofs: good,
		Memory: 12 * units.GiB, Need: uint64(needGiB * units.GiB), Download: uint64(dlGiB * units.GiB), Installable: true}
}

func ids(r Result) []string {
	var out []string
	for _, p := range r.Picks {
		out = append(out, strings.TrimPrefix(p.Recipe, "rtx/"))
	}
	return out
}

func TestSelectOrdersByIndexThenSize(t *testing.T) {
	in := Input{DiskFree: 500 * units.GiB, Candidates: []Candidate{
		cand("unrated", "u", 0, 3, 3),
		cand("big", "b", 30, 8, 7),
		cand("small", "s", 30, 4, 3.5),
		cand("best", "x", 40, 9, 7.9),
		cand("best-ctx2", "x", 40, 9.5, 7.9), // same model: only the first stays
	}}
	r := Select(in, Options{})
	if got, want := ids(r), []string{"best", "small", "big", "unrated"}; !slices.Equal(got, want) {
		t.Fatalf("order %v, want %v", got, want)
	}
	if got := ids(Select(in, Options{N: 2})); len(got) != 2 {
		t.Fatalf("N=2 gave %v", got)
	}
}

func TestSelectGates(t *testing.T) {
	cases := []struct {
		name  string
		edit  func(*Candidate)
		stage Stage
		why   string
	}{
		{"manual install", func(c *Candidate) { c.Installable = false; c.Manual = "pip hint" }, StageInstall, "install it yourself"},
		{"ram short", func(c *Candidate) { c.Short = "needs 64 GiB RAM" }, StageFit, "64 GiB RAM"},
		{"reserve", func(c *Candidate) { c.Need = 11 * units.GiB }, StageFit, "15 %"}, // 11 > 85 % of 12
		{"unknown size", func(c *Candidate) { c.Need = 0 }, StageFit, "could not be read"},
		// An unknown size does not hide the reason a recipe fails anyway: "its size is unknown" stood in for the missing
		// proof of the only recipe a Mac had.
		{"unknown size, no proof", func(c *Candidate) { c.Need = 0; c.Proofs = []cookbook.Proof{{Gates: "", TPS: 7.1, Reported: true}} }, StageProof, "chat and tools"},
		{"slow", func(c *Candidate) { c.Proofs = []cookbook.Proof{{Gates: "chat tools", TPS: 19.9}} }, StageProof, "20 tok/s"},
		{"no tools", func(c *Candidate) { c.Proofs = []cookbook.Proof{{Gates: "load chat speed", TPS: 90}} }, StageProof, "chat and tools"},
		{"withdrawn", func(c *Candidate) { c.Proofs = []cookbook.Proof{{Gates: "chat tools", TPS: 90, Withdrawn: true}} }, StageProof, "no proof"},
		{"download", func(c *Candidate) { c.Download = 9 * units.GiB }, StageDownload, "8.0 GiB budget"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			c := cand("a", "m", 10, 5, 4)
			tc.edit(&c)
			r := Select(Input{DiskFree: 500 * units.GiB, Candidates: []Candidate{c}}, Options{All: true})
			if len(r.Picks) != 0 || len(r.Rejected) != 1 {
				t.Fatalf("picked %v, rejected %v", r.Picks, r.Rejected)
			}
			if rj := r.Rejected[0]; rj.Stage != tc.stage || !strings.Contains(rj.Reason, tc.why) {
				t.Fatalf("stage %d reason %q, want stage %d containing %q", rj.Stage, rj.Reason, tc.stage, tc.why)
			}
		})
	}
}

func TestSelectBoundariesPass(t *testing.T) {
	c := cand("edge", "m", 1, 10.2, 8)                          // 10.2 = 85 % of 12 GiB
	c.Proofs = []cookbook.Proof{{Gates: "chat tools", TPS: 20}} // exactly the floor
	if r := Select(Input{DiskFree: 13*units.GiB + 1, Candidates: []Candidate{c}}, Options{}); len(r.Picks) != 1 {
		t.Fatalf("edge case rejected: %+v", r)
	}
	// 5 GiB of margin on the disk.
	if r := Select(Input{DiskFree: 12 * units.GiB, Candidates: []Candidate{c}}, Options{}); len(r.Picks) != 0 {
		t.Fatalf("disk margin ignored: %+v", r.Picks)
	}
}

func TestSelectInstalledNeedsNoDownload(t *testing.T) {
	c := cand("here", "m", 5, 4, 0)
	r := Select(Input{DiskFree: 1 * units.GiB, Candidates: []Candidate{c}}, Options{})
	if len(r.Picks) != 1 || !r.Picks[0].Installed {
		t.Fatalf("installed recipe not picked: %+v", r)
	}
}

func TestSelectOverrideWins(t *testing.T) {
	in := Input{Override: []string{"s", "missing"}, Candidates: []Candidate{cand("best", "x", 40, 5, 4), cand("small", "s", 1, 2, 1)}}
	r := Select(in, Options{})
	if got := ids(r); !slices.Equal(got, []string{"small", "best"}) || !r.Picks[0].Pinned {
		t.Fatalf("override ignored: %v", got)
	}
}

func TestSelectNothingNamesClosest(t *testing.T) {
	over := cand("over", "o", 20, 5, 9)    // fails only the budget
	nofit := cand("nofit", "n", 50, 20, 9) // fails the fit
	r := Select(Input{Card: "apple-m1-8gb", Candidates: []Candidate{nofit, over}}, Options{})
	if len(r.Picks) != 0 || r.Closest == nil || r.Closest.Recipe != "rtx/over" {
		t.Fatalf("closest %+v", r.Closest)
	}
	if !strings.Contains(r.Why, "apple-m1-8gb") || !strings.Contains(r.Why, "download budget") {
		t.Fatalf("why %q", r.Why)
	}
	if e := Select(Input{Card: "x"}, Options{}); e.Why == "" || e.Closest != nil {
		t.Fatalf("empty snapshot: %+v", e)
	}
}

// A recipe of the Cookbook with no proof at all is picked, marked unproven, only when nothing proven qualifies; one with
// a proof that fails the gates never is.
func TestSelectFallsBackToAnUnprovenOwnRecipe(t *testing.T) {
	proven := cand("proven", "p", 10, 5, 4)
	own := cand("own", "o", 0, 2, 1)
	own.Own, own.Proofs = true, nil
	if r := Select(Input{DiskFree: 500 * units.GiB, Candidates: []Candidate{proven, own}}, Options{}); !slices.Equal(ids(r), []string{"proven"}) {
		t.Fatalf("with a proven pick: %v", ids(r))
	}
	r := Select(Input{DiskFree: 500 * units.GiB, Candidates: []Candidate{own}}, Options{})
	if !slices.Equal(ids(r), []string{"own"}) || !r.Picks[0].Unproven || r.Picks[0].Evidence() != "no proof on this card yet; the Cookbook's own recipe" {
		t.Fatalf("alone: %+v", r)
	}
	slow := own
	slow.Proofs = []cookbook.Proof{{Gates: "chat tools", TPS: 5}}
	if r := Select(Input{DiskFree: 500 * units.GiB, Candidates: []Candidate{slow}}, Options{}); len(r.Picks) != 0 {
		t.Fatalf("a slow own recipe was picked: %+v", r.Picks)
	}
	big := own
	big.Need = 11 * units.GiB
	if r := Select(Input{DiskFree: 500 * units.GiB, Candidates: []Candidate{big}}, Options{}); len(r.Picks) != 0 {
		t.Fatalf("an own recipe that does not fit was picked: %+v", r.Picks)
	}
}
