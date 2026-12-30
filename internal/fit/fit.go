// Package fit answers whether a recipe can run on this Host and with what: whether it is installed here, the RAM and
// disk it needs, and how much card memory it takes, with how sure that answer is.
package fit

import (
	"encoding/json"
	"fmt"
	"slices"
	"time"

	"github.com/vestahq/vesta/internal/config"
	"github.com/vestahq/vesta/internal/cookbook"
	"github.com/vestahq/vesta/internal/duration"
	"github.com/vestahq/vesta/internal/gpumem"
	"github.com/vestahq/vesta/internal/telemetry"
	"github.com/vestahq/vesta/internal/units"
)

// Answer is the result of Fit. Fits is "yes", "no" or "unknown". Source is "measured", "registry" or "estimate".
type Answer struct {
	Recipe string `json:"recipe"`
	Card   string `json:"card"`
	Fits   string `json:"fits"`
	VRAM   uint64 `json:"vram"`
	RAM    uint64 `json:"ram"`
	Disk   uint64 `json:"disk"`
	Source string `json:"source"`
	// Registry is the name of the Registry whose proven recipe answered; set only when Source is "registry".
	Registry string `json:"registry,omitempty"`
	Detail   string `json:"detail"`
	// Memory is what the Host calls its card memory when that is not "VRAM" ("GPU memory" on a unified Host); the
	// field VRAM keeps its name.
	Memory string `json:"memory,omitempty"`
}

const ( // fitPercent is how much of the room an estimated VRAM use may take and still fit. A peak measured on this Host
	// takes the whole room: it already holds all the engine took on this card (see fitsIn).
	fitPercent = 98
	// sampleWindow is how recent a telemetry sample must be to say what other processes hold on the card now.
	sampleWindow = 5 * time.Minute
	// otherWindow is how far back from the latest sample other processes' VRAM is read, as the least the samples show:
	// a Deployment's own VRAM (its lease) trails the card's usage by a sample or two while it loads or frees, which
	// would read as other processes for that long.
	otherWindow = 10 * time.Second
	// steadySamples is the fewest samples Unsteady reads, however old within sampleWindow: a sample or two can both
	// be from while memory is being freed.
	steadySamples = 3
)

// now is Fit's clock; tests pin it.
var now = time.Now

// Fit resolves name against h's cards and answers from the best source available, in this order: measured on this
// Host (telemetry), proven on the same card by the Registry, estimated from the weights files on disk. A recipe h has
// not installed does not fit, whatever the answer says.
func Fit(h config.Host, m Machine, cat *cookbook.Catalog, st *telemetry.Store, name string) (Answer, error) {
	r, err := cat.Resolve(name, h.Cards)
	if err != nil {
		return Answer{}, err
	}
	v, err := Of(h, m, cat, st, r)
	if err != nil {
		return Answer{}, err
	}
	a, err := answer(h, cat, st, v)
	if err != nil {
		return Answer{}, err
	}
	if v.mem.Unified {
		a.Memory = v.mem.Label()
	}
	need, measured := v.estimate()
	if why := v.unifiedShortfall(max(a.VRAM, need), measured && a.Source == "measured"); why != "" {
		a.Fits = "no"
		a.Detail += "; " + why
	}
	if v.CardUnread && a.Fits != "no" {
		a.Fits = "unknown"
		a.Detail += "; " + NoGPUSample
	}
	if v.Installed() != nil {
		a.Fits = "no"
		a.Detail = v.notInstalled() + "; " + a.Detail
	}
	return a, nil
}

// NoGPUSample is what a start and Fit say when the card's memory cannot be read: the sampler has no sample of it and the
// card file knows no size, as on a machine without a GPU or whose driver does not answer. vesta doctor names the cause.
const NoGPUSample = "no readable GPU sample: run vesta doctor"

// cardUnread reports whether the card's memory cannot be read on h: a Host with a telemetry store whose latest sample
// within sampleWindow says the card has no memory, or has none and whose card file has no memory either. A unified Host
// takes its memory from the RAM, and a CPU card has no memory of its own (its recipes need RAM, which Room judges), so
// neither is ever unread.
func cardUnread(st *telemetry.Store, h config.Host, mem gpumem.Memory, card cookbook.Card) bool {
	if st == nil || mem.Unified || card.CPU() {
		return false
	}
	x, ok, err := st.LatestSample(h.Name, now().Add(-sampleWindow))
	switch {
	case err != nil:
		return false
	case ok:
		return x.VRAMTotal == 0
	}
	return card.VRAMGB == 0
}

// answer is Fit of v before the install check.
func answer(h config.Host, cat *cookbook.Catalog, st *telemetry.Store, v Verdict) (Answer, error) {
	r, launch := v.Recipe, v.Launch
	card, ok := cat.Cards[r.Card]
	if !ok {
		return Answer{}, fmt.Errorf("fit: card %q of recipe %s is not in the catalog", r.Card, r.ID)
	}
	base := Answer{Recipe: r.ID, Card: r.Card, Disk: v.disk}

	if p := v.peak; v.ran && p.VRAM > 0 {
		room, how, err := headroom(st, h, v.mem, card)
		if err != nil {
			return Answer{}, err
		}
		base.Fits = yesNo(fitsIn(p.VRAM, room, true))
		base.VRAM = p.VRAM
		base.RAM = p.RAM
		base.Source = "measured"
		runs := fmt.Sprintf("%d runs", p.Runs)
		if p.Runs == 1 {
			runs = "1 run"
		}
		base.Detail = fmt.Sprintf("%s, last %s, median load %s; deployment %s peak %s",
			runs, p.Last.Format(time.DateOnly), duration.Short(time.Duration(p.LoadMS)*time.Millisecond), v.mem.Label(), units.Bytes(p.VRAM))
		if p.RAM > 0 {
			base.Detail += fmt.Sprintf("; host RAM peak %s while running (host-wide)", units.Bytes(p.RAM))
		}
		base.Detail += "; " + how
		return base, nil
	}

	if proof, pl, ok := provenOnCard(cat, r, launch); ok {
		ramGiB := needGiB(pl, "host_ram_gb")
		diskGiB := needGiB(pl, "disk_gb")
		base.Fits = "yes"
		base.RAM = uint64(ramGiB * units.GiB)
		base.Source, base.Registry = "registry", proof.Source
		base.Detail = fmt.Sprintf("proven on this card by %s; launch needs %s RAM, %s disk",
			proof.ID, needText(ramGiB), needText(diskGiB))
		if why := shortfall(h.Name, pl, v.room, v.here); why != "" {
			base.Fits = "no"
			base.Detail += "; " + why
		}
		return base, nil
	}

	base.Source = "estimate"
	if why := shortfall(h.Name, launch, v.room, v.here); why != "" {
		base.Fits, base.Detail = "no", why
		return base, nil
	}
	if !v.here {
		base.Fits = "unknown"
		base.Detail = "weights not on this Host"
		return base, nil
	}
	if v.disk == 0 {
		base.Fits = "unknown"
		base.Detail = "no weights listed"
		return base, nil
	}
	base.VRAM, _ = v.estimate()
	room, how, err := headroom(st, h, v.mem, card)
	if err != nil {
		return Answer{}, err
	}
	base.Fits = yesNo(fitsIn(base.VRAM, room, false))
	if v.KV.Tokens > 0 {
		base.Detail = fmt.Sprintf("weights files and a %s KV cache for %s tokens, x 1.10; %s", units.Bytes(v.KV.Bytes), tokensText(v.KV.Tokens), how)
	} else {
		base.Detail = "weights files only x 1.10 (no KV cache: Vesta sizes it from a GGUF model only); " + how
	}
	return base, nil
}

// provenOnCard returns a recipe of a Registry (any of them), proven, for the same model on the same card as r, whose launch runs the
// same engine on the same weights with a ctx at least as long as launch, the launch of r. It also returns that
// launch. A Registry recipe whose launch is not in the catalog, or does not render, does not count.
func provenOnCard(cat *cookbook.Catalog, r cookbook.Recipe, launch cookbook.Launch) (cookbook.Recipe, cookbook.Launch, bool) {
	for _, x := range cat.Recipes {
		if x.Source == "cookbook" || !x.Proven() || x.Model != r.Model || x.Card != r.Card {
			continue
		}
		pl, err := cat.Launch(x)
		if err != nil || !sameEngine(pl, launch) || !sameWeights(pl.Weights, launch.Weights) || pl.Ctx < launch.Ctx {
			continue
		}
		return x, pl, true
	}
	return cookbook.Recipe{}, cookbook.Launch{}, false
}

// sameEngine reports whether a and b run the same engine build: same kind, engine name, image, install and binary.
func sameEngine(a, b cookbook.Launch) bool {
	return a.Kind == b.Kind && a.Engine == b.Engine && a.Image == b.Image && a.Install == b.Install &&
		binary(a) == binary(b)
}

// binary is the first word of a launch's argv: its command for a host launch, its entrypoint for a container.
func binary(l cookbook.Launch) string {
	if len(l.Command) > 0 {
		return l.Command[0]
	}
	if len(l.Entrypoint) > 0 {
		return l.Entrypoint[0]
	}
	return ""
}

// sameWeights reports whether a and b load the same files of the same revisions, from the same repos, in the same
// layout.
func sameWeights(a, b []cookbook.Weights) bool {
	return slices.EqualFunc(a, b, func(x, y cookbook.Weights) bool {
		return x.Repo == y.Repo && x.Revision == y.Revision && x.Layout == y.Layout && slices.Equal(x.Files, y.Files)
	})
}

// needGiB reads launch.needs.<key>, a number of GiB. It is 0 when the launch does not say.
func needGiB(l cookbook.Launch, key string) float64 {
	needs, _ := l.Raw["needs"].(map[string]any)
	n, _ := needs[key].(json.Number)
	f, _ := n.Float64()
	return f
}

// needText is a need the Cookbook states in GiB, "unknown" when it states none (never 0.0 GiB).
func needText(g float64) string {
	if g <= 0 {
		return "unknown"
	}
	return units.GiBs(g)
}

func yesNo(b bool) string {
	if b {
		return "yes"
	}
	return "no"
}

// fitsIn reports whether a use of need fits in free: a measured peak in all of it, an estimate in fitPercent of it.
func fitsIn(need, free uint64, measured bool) bool {
	if measured {
		return need <= free
	}
	return need*100 <= free*fitPercent
}

// cardVRAM is the VRAM a use of card on h may take, and what other processes hold on it. While a sample of h from
// within sampleWindow exists, it is the sample's card total less the VRAM other processes hold on the card (see
// latestOther). Without one, it is the card's total from the catalog and other is 0. how says which, so a Fit can
// name what it measured.
//
// On a unified Host the total is the GPU memory limit, and the catalog's is the limit rule applied to the card's memory
// (host.json's gpu.memory_limit when set), not vram_gb itself.
func cardVRAM(st *telemetry.Store, h config.Host, mem gpumem.Memory, card cookbook.Card) (free, other uint64, how string, err error) {
	at := now()
	what := mem.TotalName()
	x, other, ok, err := latestOther(st, h)
	if err != nil {
		return 0, 0, "", err
	}
	if !ok {
		total := uint64(card.VRAMGB) * units.GiB
		if mem.Unified {
			// The machine's own limit when it is known, else the rule on the card's memory.
			total = mem.Limit
			if mem.RAM == 0 {
				total = gpumem.Of(h, true, total, 0).Limit
			}
		}
		return total, 0, fmt.Sprintf("against %s (no recent sample; %s)", units.Bytes(total), what+totalSuffix(mem)), nil
	}
	free = x.VRAMTotal - min(other, x.VRAMTotal)
	return free, other, fmt.Sprintf("against %s free (%s %s, other processes %s, sample %s old)",
		units.Bytes(free), what, units.Num(x.VRAMTotal), units.Num(other), duration.Short(at.Sub(x.At))), nil
}

// latestOther returns the latest sample of h within sampleWindow and the VRAM other processes hold on the card: each
// sample's usage less its deployment's, the least of the samples within otherWindow of the latest. ok is false when
// there is no sample within sampleWindow.
func latestOther(st *telemetry.Store, h config.Host) (x telemetry.Sample, other uint64, ok bool, err error) {
	x, ok, err = st.LatestSample(h.Name, now().Add(-sampleWindow))
	if err != nil || !ok {
		return x, 0, false, err
	}
	other, err = st.LeastOther(h.Name, x.At.Add(-otherWindow))
	return x, other, err == nil, err
}

// OtherHolds is the VRAM other processes hold on h's cards now (see latestOther). ok is false when there is no sample
// within sampleWindow, so nothing is known.
func OtherHolds(st *telemetry.Store, h config.Host) (other uint64, ok bool) {
	_, other, ok, err := latestOther(st, h)
	return other, ok && err == nil
}

// headroom is what a use of card on h may take, and what that is measured against.
func headroom(st *telemetry.Store, h config.Host, mem gpumem.Memory, card cookbook.Card) (uint64, string, error) {
	free, _, how, err := cardVRAM(st, h, mem, card)
	return free, how, err
}

// totalSuffix is " total" for a dedicated card ("card total"), nothing for the GPU memory limit.
func totalSuffix(mem gpumem.Memory) string {
	if mem.Unified {
		return ""
	}
	return " total"
}
