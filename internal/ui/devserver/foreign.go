//go:build uidev

package main

import (
	"context"
	"log"
	"time"

	"github.com/vestahq/vesta/internal/control"
	"github.com/vestahq/vesta/internal/telemetry"
)

// seedForeign is what -foreign adds to the seed: a sample from the start of the window at which other processes held
// nothing, so that the 2 GiB they hold in every sample since is growth, and a refused start of a model that ran here.
func seedForeign(st *telemetry.Store, now time.Time) error {
	inkling := fakeModels[0]
	if err := st.AddSample(telemetry.Sample{At: now.Add(-24 * time.Hour), Host: host, Deployment: inkling.stem, VRAMUsed: inkling.vram,
		VRAMTotal: 32 * gib, DeploymentVRAM: inkling.vram}); err != nil {
		return err
	}
	return st.AddEvent(telemetry.Event{At: now.Add(-10 * time.Minute), Host: host, Deployment: inkling.stem, Recipe: inkling.recipeID(),
		Kind: telemetry.KindFailed, Cause: "card", Detail: "card contested"})
}

// fakeForeign reads the holders of -foreign's nvidia-smi: a desktop shell that holds most of what the others do; nil
// without the flag, so no other fixture warns.
func fakeForeign() *control.Foreign {
	if !*foreign {
		return nil
	}
	return &control.Foreign{Holders: func(context.Context) ([]telemetry.Holder, error) {
		return []telemetry.Holder{
			{PID: 2214, Name: "gnome-shell", Bytes: 3*gib/2 + gib/4, Kind: "graphics"},
			{PID: 4310, Name: "firefox", Bytes: gib / 4, Kind: "graphics"},
			{PID: 5120, Name: "sunshine", Bytes: 600 << 20, Kind: "compute+graphics"},
			{PID: 5900, Name: "WebKitWebProcess", Bytes: 180 << 20, Kind: "graphics"},
		}, nil
	}}
}

// liveForeign keeps -foreign's card in view: an idle sample every 2 s on which other processes hold 2 GiB, as the Sampler
// takes them while no Deployment runs.
func liveForeign(ctx context.Context, st *telemetry.Store) {
	t := time.NewTicker(2 * time.Second)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case now := <-t.C:
			if err := st.AddSample(telemetry.Sample{At: now, Host: host, VRAMUsed: 2 * gib, VRAMTotal: 32 * gib}); err != nil {
				log.Printf("sample: %v", err)
			}
		}
	}
}
