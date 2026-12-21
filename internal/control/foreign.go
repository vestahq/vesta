package control

import (
	"context"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/vestahq/vesta/internal/fit"
	"github.com/vestahq/vesta/internal/telemetry"
	"github.com/vestahq/vesta/internal/units"
)

// foreignGrowth is how much the card memory that other applications hold must have grown over foreignWindow to be
// worth a warning: a desktop shell that leaks does it slowly, and nobody sees it until a model no longer fits.
const (
	foreignGrowth = 2 * units.GiB
	foreignWindow = 24 * time.Hour
	foreignTop    = 3 // holders named
	// holdersTTL is how long nvidia-smi's process table is remembered: /status is polled, and each read is a process.
	holdersTTL = 15 * time.Second
)

// ForeignVRAM is the warning that card memory held by processes outside Vesta keeps growing, or keeps a Recipe that
// ran here from starting. GET /status, the stream and GET /metrics carry it as "foreign", null while there is none.
type ForeignVRAM struct {
	Held   uint64 `json:"held"`   // card memory other processes hold now
	Was    uint64 `json:"was"`    // what they held at the start of Window; 0 when nothing was sampled then
	Grew   uint64 `json:"grew"`   // Held less Was, 0 when it did not grow
	Window string `json:"window"` // "24h"
	// Blocked is the Recipes that ran on this Host and were refused for a contested card within Window.
	Blocked []string `json:"blocked"`
	// Holders is the largest holders now that are not Vesta's engines, as nvidia-smi reports them.
	Holders []telemetry.Holder `json:"holders"`
}

// Foreign reads ForeignVRAM from the telemetry and the machine's processes.
type Foreign struct {
	// Holders lists the processes that hold card memory (telemetry.NvidiaHolders on a Host with NVIDIA cards).
	Holders func(ctx context.Context) ([]telemetry.Holder, error)

	mu    sync.Mutex
	at    time.Time
	cache []telemetry.Holder
}

// View returns the warning for d's Host, nil when there is none or the Host keeps no such figures. A failure to read
// the store is no warning.
func (f *Foreign) View(ctx context.Context, d Deps) *ForeignVRAM {
	if f == nil || d.Store == nil {
		return nil
	}
	now := time.Now()
	held, ok := fit.OtherHolds(d.Store, d.Host)
	if !ok {
		return nil
	}
	v := ForeignVRAM{Held: held, Window: "24h", Blocked: []string{}, Holders: []telemetry.Holder{}}
	if was, ok, err := d.Store.OtherBetween(d.Host.Name, now.Add(-foreignWindow-30*time.Minute), now.Add(-foreignWindow+30*time.Minute)); err == nil && ok {
		v.Was = was
		v.Grew = held - min(held, was)
	}
	if held > 0 {
		v.Blocked = f.blocked(d, now)
	}
	if v.Grew < foreignGrowth && len(v.Blocked) == 0 {
		return nil
	}
	if u := f.Users(ctx, d); u != nil && len(u.Others) > 0 {
		v.Holders = u.Others[:min(len(u.Others), foreignTop)]
	}
	return &v
}

// usersTop is how many of the processes outside Vesta VRAMUsers names; the rest are summed.
const usersTop = 8

// VRAMUsers is who holds a Host's card memory now, from nvidia-smi's process table, graphics clients included. GET
// /status, GET /metrics and GET /fit carry it ("vram_users"); null on a Host that cannot say (no NVIDIA card, a Mac).
type VRAMUsers struct {
	// Others are the processes outside Vesta's engines, largest first, at most usersTop of them.
	Others []telemetry.Holder `json:"others"`
	// Rest is the card memory held by the other processes beyond Others, and RestCount how many they are.
	Rest      uint64 `json:"rest"`
	RestCount int    `json:"rest_count"`
	// Vesta is the card memory the engines of Vesta's Deployments hold.
	Vesta uint64 `json:"vesta"`
}

// Users returns who holds d's card memory now, nil when the process table cannot be read or lists nothing.
func (f *Foreign) Users(ctx context.Context, d Deps) *VRAMUsers {
	if f == nil {
		return nil
	}
	hs := f.holders(ctx)
	if len(hs) == 0 {
		return nil
	}
	var roots []int
	if d.Manager != nil {
		for _, st := range d.Manager.List() {
			if st.PID > 0 {
				roots = append(roots, st.PID)
			}
		}
	}
	telemetry.MarkVesta(hs, roots, telemetry.ProcParent)
	u := VRAMUsers{Others: []telemetry.Holder{}}
	for _, h := range hs { // largest first
		switch {
		case h.Vesta:
			u.Vesta += h.Bytes
		case len(u.Others) < usersTop:
			u.Others = append(u.Others, h)
		default:
			u.Rest += h.Bytes
			u.RestCount++
		}
	}
	return &u
}

// Sentence is the largest of Others in a few words for a line of text: "gnome-shell 7.4 GiB, firefox 256 MiB"; "" when
// there are none.
func (u *VRAMUsers) Sentence(n int) string {
	if u == nil || len(u.Others) == 0 {
		return ""
	}
	var hs []string
	for _, h := range u.Others[:min(n, len(u.Others))] {
		hs = append(hs, h.Name+" "+units.Size(h.Bytes))
	}
	return strings.Join(hs, ", ")
}

// blocked is the Recipes whose start was refused for a contested card within foreignWindow and that had run on this
// Host before: a Recipe that never ran is not one that "used to fit".
func (f *Foreign) blocked(d Deps, now time.Time) []string {
	evs, err := d.Store.EventsBetween(d.Host.Name, now.Add(-90*24*time.Hour), now)
	if err != nil {
		return []string{}
	}
	ran := map[string]bool{}
	out := []string{}
	for _, e := range evs {
		switch {
		case e.Kind == telemetry.KindReady:
			ran[e.Recipe] = true
		case e.Kind == telemetry.KindFailed && e.Cause == "card" && e.At.After(now.Add(-foreignWindow)) && ran[e.Recipe] &&
			!slices.Contains(out, e.Recipe):
			out = append(out, e.Recipe)
		}
	}
	return out
}

// holders is the process table, remembered for holdersTTL; a failed read is no holders.
func (f *Foreign) holders(ctx context.Context) []telemetry.Holder {
	if f.Holders == nil {
		return nil
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	if time.Since(f.at) < holdersTTL {
		return slices.Clone(f.cache)
	}
	hs, err := f.Holders(ctx)
	if err != nil {
		hs = nil
	}
	f.at, f.cache = time.Now(), hs
	return slices.Clone(hs)
}

// Summary is the warning in one sentence: what other processes hold, how much more than a day ago, who holds it and
// which Recipes it kept from starting.
func (f ForeignVRAM) Summary() string {
	s := "processes outside Vesta hold " + units.Bytes(f.Held) + " of card memory"
	if f.Grew > 0 {
		s += ", " + units.Bytes(f.Grew) + " more than " + f.Window + " ago"
	}
	if len(f.Holders) > 0 {
		var hs []string
		for _, h := range f.Holders {
			hs = append(hs, h.Name+" "+units.Bytes(h.Bytes))
		}
		s += "; the largest: " + strings.Join(hs, ", ")
	}
	if len(f.Blocked) > 0 {
		s += "; refused for a contested card in the last " + f.Window + ": " + strings.Join(f.Blocked, ", ")
	}
	return s
}
