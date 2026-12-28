//go:build uidev

package main

import (
	"context"
	"fmt"
	"log"
	"time"

	"github.com/vestahq/vesta/internal/deploy"
	"github.com/vestahq/vesta/internal/gpumem"
	"github.com/vestahq/vesta/internal/telemetry"
)

// loaded reports whether a fake model is loaded at an offset from now. Inkling is loaded 35 to 5 minutes ago with a
// claim gap from 30 to 20 minutes ago. Coder-3d is loaded 55 to 40 minutes ago.
func loaded(off time.Duration, m fakeModel) bool {
	if m.alias == "inkling" {
		inClaim := off < -20*time.Minute && off > -30*time.Minute
		return off >= -35*time.Minute && off <= -5*time.Minute && !inClaim
	}
	return off >= -55*time.Minute && off <= -40*time.Minute
}

// seed fills the last hour of telemetry so the charts and the requests table have data before any click. The claim
// is recorded the way deploy/watch.go records one: a stopped event with a claim cause.
func seed(st *telemetry.Store, now time.Time) error {
	inkling, coder := fakeModels[0], fakeModels[1]
	for i := 0; i < 360; i++ {
		off := -time.Hour + time.Duration(i)*10*time.Second
		at := now.Add(off)
		for _, m := range []fakeModel{inkling, coder} {
			if loaded(off, m) {
				x := sampleFor(at, m, i)
				// The requests below come every 30 s to inkling and every 60 s to coder-3d; the card rests between them.
				if every := map[string]int{inkling.alias: 3, coder.alias: 6}[m.alias]; i%every != 0 {
					x.UtilPct, x.PowerW = 0, 45
				}
				if err := st.AddSample(x); err != nil {
					return err
				}
			}
		}
	}
	events := []telemetry.Event{
		{At: now.Add(-55 * time.Minute), Deployment: coder.stem, Recipe: coder.recipeID(), Kind: telemetry.KindReady, VRAM: coder.vram, LoadMS: 3000},
		{At: now.Add(-40 * time.Minute), Deployment: coder.stem, Recipe: coder.recipeID(), Kind: telemetry.KindStopped, Cause: "down"},
		{At: now.Add(-35 * time.Minute), Deployment: inkling.stem, Recipe: inkling.recipeID(), Kind: telemetry.KindReady, VRAM: inkling.vram, LoadMS: 4000},
		{At: now.Add(-30 * time.Minute), Deployment: inkling.stem, Recipe: inkling.recipeID(), Kind: telemetry.KindStopped, Cause: "claim:steam-game"},
		{At: now.Add(-20 * time.Minute), Deployment: inkling.stem, Recipe: inkling.recipeID(), Kind: telemetry.KindReady, VRAM: inkling.vram, LoadMS: 4000},
	}
	for _, e := range events {
		e.Host = host
		if err := st.AddEvent(e); err != nil {
			return err
		}
	}
	for i := 0; i < 60; i++ {
		at := now.Add(-35*time.Minute + time.Duration(i)*30*time.Second)
		if err := st.AddRequest(request(at, inkling, i)); err != nil {
			return err
		}
	}
	for i := 0; i < 15; i++ {
		at := now.Add(-55*time.Minute + time.Duration(i)*time.Minute)
		if err := st.AddRequest(request(at, coder, i)); err != nil {
			return err
		}
	}
	return seedVariety(st, now, inkling)
}

// seedVariety adds the newest requests that are not plain successes: a failure with its HTTP status, a cancellation,
// a request that named a Pool and one with an effort level, from a client with a long label.
func seedVariety(st *telemetry.Store, now time.Time, m fakeModel) error {
	long := "harness-with-a-very-long-client-label-from-a-remote-laptop"
	list := []telemetry.Request{
		{Client: long, Status: 409, Outcome: "error"},
		{Client: "dev-browser", Status: 500, Outcome: "error"},
		{Client: "dev-browser", Status: 499, Outcome: "cancelled", PromptTokens: 640, OutputTokens: 12},
		{Client: "omp", Pool: "auto", PoolReason: "ready", PoolWhy: "member loaded"},
		{Client: "omp", Pool: "auto", PoolReason: "context", Effort: "high"},
		// Two that a replay can try again: one the Pool would send to the same member now, one to another (coder-3d is
		// no member of auto), each with the shape recorded.
		{Client: "omp", Pool: "auto", PoolReason: "first", PromptTokens: 12000, Images: ptr(0), Held: ptr(m.recipeID())},
		{Client: "omp", Pool: "auto", PoolReason: "ready", PoolWhy: "member loaded", Recipe: fakeModels[1].recipeID(), PromptTokens: 9000, Images: ptr(0)},
	}
	for i, r := range list {
		base := request(now.Add(-time.Duration(len(list)-i)*20*time.Second), m, i)
		recipe := base.Recipe
		if r.Recipe != "" {
			recipe = r.Recipe
		}
		r.At, r.Host, r.Deployment, r.Recipe, r.API, r.RequestID = base.At, base.Host, base.Deployment, recipe, "chat", base.RequestID
		if r.Outcome == "" {
			r.Status, r.Outcome = 200, "ok"
			if r.PromptTokens == 0 {
				r.PromptTokens = base.PromptTokens
			}
			r.OutputTokens = base.OutputTokens
			r.TTFTMS, r.DurationMS, r.PrefillTPS, r.DecodeTPS = base.TTFTMS, base.DurationMS, base.PrefillTPS, base.DecodeTPS
		}
		if err := st.AddRequest(r); err != nil {
			return err
		}
	}
	return nil
}

// sampleFor is a deterministic telemetry sample for one model at one tick.
func sampleFor(at time.Time, m fakeModel, i int) telemetry.Sample {
	wobble := uint64(i%7) * 64 << 20
	total, ram := uint64(32*gib), uint64(64*gib)
	if macFixture {
		total, ram = gpumem.Rule(32*gib), 32*gib
	}
	return telemetry.Sample{
		At:             at,
		Host:           host,
		Deployment:     m.stem,
		GPU:            0,
		VRAMUsed:       m.vram + 2*gib + wobble,
		VRAMTotal:      total,
		DeploymentVRAM: m.vram,
		UtilPct:        float64(40 + i%30),
		PowerW:         float64(180 + i%40),
		TempC:          float64(55 + i%10),
		RAMUsed:        22 * gib,
		RAMTotal:       ram,
	}
}

// request is a deterministic completed request for one model.
func request(at time.Time, m fakeModel, i int) telemetry.Request {
	return telemetry.Request{
		At:           at,
		Host:         host,
		Deployment:   m.stem,
		Recipe:       m.recipeID(),
		RequestID:    fmt.Sprintf("req_%012x", at.UnixNano()/1000%(1<<48)+int64(i)),
		Client:       "dev-browser",
		API:          "chat",
		Status:       200,
		Outcome:      "ok",
		PromptTokens: 800 + i*13%400,
		OutputTokens: 200 + i*7%300,
		TTFTMS:       int64(300 + i*11%250),
		DurationMS:   int64(4000 + i*97%3000),
		PrefillTPS:   float64(900 + i%200),
		DecodeTPS:    float64(60 + i%25),
	}
}

// live samples the active deployment every 2 s and records a request every third tick, so the charts move.
func live(ctx context.Context, st *telemetry.Store, mgr *deploy.Manager) {
	t := time.NewTicker(2 * time.Second)
	defer t.Stop()
	for i := 0; ; i++ {
		select {
		case <-ctx.Done():
			return
		case now := <-t.C:
			s, ok := mgr.Active()
			if !ok {
				continue
			}
			m, ok := modelByStem(s.Name)
			if !ok {
				continue
			}
			if err := st.AddSample(sampleFor(now, m, i)); err != nil {
				log.Printf("sample: %v", err)
			}
			if i%3 == 0 {
				if err := st.AddRequest(request(now, m, i)); err != nil {
					log.Printf("request: %v", err)
				}
			}
		}
	}
}

func ptr[T any](v T) *T { return &v }
