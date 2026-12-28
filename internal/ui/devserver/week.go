//go:build uidev

package main

import (
	"fmt"
	"math/rand/v2"
	"time"

	"github.com/vestahq/vesta/internal/telemetry"
)

// weekHost is what -week makes of one Host: the models it switches between, its cards' memory, and who calls it.
type weekHost struct {
	name    string
	models  []weekModel
	clients []string // the first calls the most
	total   uint64
	games   bool // a game takes the card two evenings of the week, and the Host is off one night
}

type weekModel struct {
	stem, recipe string
	vram         uint64
	tps          float64
}

// seedWeek fills the seven days before the last hour, which seed and seedBusy own, with the use of a Host that
// Harnesses lean on: a sample a minute, requests whose number follows the time of day, a switch of model each morning,
// games and a night off. It is the same week every time, so two screenshots of it can be compared.
func seedWeek(st *telemetry.Store, now time.Time, h weekHost) error {
	rng := rand.New(rand.NewPCG(7, uint64(len(h.name))))
	start, end := now.Add(-7*24*time.Hour).Truncate(time.Minute), now.Add(-time.Hour).Truncate(time.Minute)
	minutes := int(end.Sub(start) / time.Minute)
	busy := make([]float64, minutes) // the share of each minute a request ran
	var requests []telemetry.Request
	event := func(at time.Time, m weekModel, kind, cause string) error {
		e := telemetry.Event{At: at, Host: h.name, Kind: kind, Cause: cause}
		if m.stem != "" {
			e.Deployment, e.Recipe, e.VRAM = m.stem, m.recipe, m.vram
		}
		return st.AddEvent(e)
	}
	model := h.models[0]
	if err := event(start, model, telemetry.KindReady, "cli"); err != nil {
		return err
	}
	for i := 0; i < minutes; i++ {
		at := start.Add(time.Duration(i) * time.Minute)
		day, hour, minute := int(at.Sub(start)/(24*time.Hour)), at.Hour(), at.Minute()
		if len(h.models) > 1 && hour == 9 && minute == 0 {
			next := h.models[day%len(h.models)]
			if next != model {
				for j, e := range []struct {
					m    weekModel
					kind string
				}{{next, telemetry.KindRequested}, {model, telemetry.KindStopped}, {next, telemetry.KindReady}} {
					if err := event(at.Add(time.Duration(j)*20*time.Second), e.m, e.kind, "client:omp"); err != nil {
						return err
					}
				}
				model = next
			}
		}
		game := h.games && (day == 2 || day == 5) && hour >= 21 && hour < 23
		off := h.games && day == 3 && hour >= 1 && hour < 7
		if game && minute == 0 && hour == 21 {
			if err := event(at, weekModel{}, telemetry.KindClaimStarted, "claim:steam-game"); err != nil {
				return err
			}
		}
		if h.games && (day == 2 || day == 5) && hour == 23 && minute == 0 {
			if err := event(at, weekModel{}, telemetry.KindClaimEnded, "claim:steam-game"); err != nil {
				return err
			}
		}
		if off {
			continue
		}
		// How likely a run of calls starts in this minute: none at night but for a job at three, most in the afternoon.
		chance := []float64{.02, .01, .01, .12, .01, .01, .01, .02, .05, .10, .13, .14, .08, .07, .14, .16, .17, .15, .10, .06, .06, .08, .07, .04}[hour]
		if !game && rng.Float64() < chance {
			who := h.clients[0]
			if hour == 3 {
				who = h.clients[len(h.clients)-1]
			} else if rng.Float64() < .35 {
				who = h.clients[1+rng.IntN(len(h.clients)-1)]
			}
			t := at
			for range 2 + rng.IntN(9) {
				crowd := 1.0
				if m := int(t.Sub(start) / time.Minute); m < minutes {
					crowd += 2.2 * min(busy[m], 1)
				}
				wait := (0.3 + rng.ExpFloat64()*0.8) * crowd * crowd
				if rng.Float64() < .06 {
					wait += 10 + rng.Float64()*40 // a long prompt with nothing in the cache
				}
				tokens := 80 + rng.IntN(1400)
				tps := model.tps * (0.86 + rng.Float64()*0.24) / (0.75 + 0.25*crowd)
				took := time.Duration((wait + float64(tokens)/tps) * float64(time.Second))
				if !t.Add(took).Before(end) {
					break
				}
				r := telemetry.Request{At: t, Host: h.name, Deployment: model.stem, Recipe: model.recipe, Client: who, API: "chat",
					Status: 200, Outcome: "ok", PromptTokens: 2000 + rng.IntN(60000), OutputTokens: tokens, TTFTMS: int64(wait * 1000),
					DurationMS: took.Milliseconds(), PrefillTPS: 1800, DecodeTPS: tps}
				r.CachedTokens = r.PromptTokens * 9 / 10
				if rng.Float64() < .02 {
					r.Status, r.Outcome, r.OutputTokens, r.DecodeTPS = 500, "error", 0, 0
				}
				requests = append(requests, r)
				for s := t; s.Before(t.Add(took)); s = s.Add(time.Second) {
					busy[int(s.Sub(start)/time.Minute)] += 1.0 / 60
				}
				t = t.Add(took + time.Duration(rng.IntN(9))*time.Second)
			}
		}
		load := min(busy[i], 1) * (78 + rng.Float64()*16)
		x := telemetry.Sample{At: at, Host: h.name, Deployment: model.stem, VRAMUsed: model.vram + gib, VRAMTotal: h.total,
			DeploymentVRAM: model.vram, UtilPct: load, RAMUsed: 22 * gib, RAMTotal: 64 * gib}
		if game {
			x.Deployment, x.DeploymentVRAM, x.VRAMUsed, x.UtilPct = "", 0, 11*gib, 88+rng.Float64()*10
		}
		x.PowerW, x.TempC = 30+x.UtilPct*2.6, 40+x.UtilPct*0.38
		if err := st.AddSample(x); err != nil {
			return err
		}
	}
	for i := range requests {
		requests[i].RequestID = fmt.Sprintf("req_%012x", requests[i].At.UnixNano()/1000%(1<<48)+int64(i))
	}
	return addRequests(st, requests)
}
