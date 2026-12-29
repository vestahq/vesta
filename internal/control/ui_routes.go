package control

import (
	"context"
	"fmt"
	"maps"
	"net/http"
	"slices"
	"strconv"
	"time"

	"github.com/vestahq/vesta/internal/cookbook"
	"github.com/vestahq/vesta/internal/deploy"
	"github.com/vestahq/vesta/internal/gpumem"
	"github.com/vestahq/vesta/internal/httpjson"
	"github.com/vestahq/vesta/internal/telemetry"
)

// ModelView is one alias on this host, as the web UI shows it.
type ModelView struct {
	Alias  string    `json:"alias"`
	Recipe string    `json:"recipe"`
	Name   string    `json:"name"` // recipe Short(), the run name
	Engine string    `json:"engine"`
	Ctx    int       `json:"ctx"`
	Vision bool      `json:"vision"`
	State  string    `json:"state"` // deploy.State, "stopped" when never run
	Cause  string    `json:"cause"`
	Detail string    `json:"detail"` // deploy.Status.Detail: why a failed run failed
	Since  time.Time `json:"since"`
	VRAM   uint64    `json:"vram"`
}

// StatusReply is the GET /status body. The stream sends the same host state in pieces.
type StatusReply struct {
	Host   string            `json:"host"`
	Models []ModelView       `json:"models"`
	Claims []string          `json:"claims"`
	Held   bool              `json:"held"` // Manager.Held(): `free` holds the cards
	Sample *telemetry.Sample `json:"sample"`
	// Units are the units of host.json's yield, each with whether it runs and whether the card is kept for it; always
	// an array. The active state is up to a few seconds old.
	Units []deploy.UnitView `json:"units"`
	// GPULost names the PCI bus ids of the cards that fell off the bus, ascending; always an array, empty when
	// no card is lost or the Host has no Sampler.
	GPULost []string `json:"gpu_lost"`
	// GPUUnusable is why no card can be used while nvidia-smi cannot start NVML (a driver/library mismatch, a driver
	// not loaded), with what to do; "" when the cards work.
	GPUUnusable string `json:"gpu_unusable"`
	// BerthDown is why berthd cannot be reached, "" while it answers or when this Host has no berthd.
	BerthDown string `json:"berth_down"`
	// Aliases are every alias of the Cookbook, sorted: the same on every Host, so the web UI gives each alias one
	// colour across the Fleet.
	Aliases []string `json:"aliases"`
	// Memory is how this Host counts its card memory: kind "unified" (a Mac: GPU memory, with its limit and the RAM
	// it is part of), "none" (no GPU: no card, or only CPU cards) or "dedicated" (VRAM). Storage and wire names stay
	// vram_*; this carries the word.
	Memory gpumem.View `json:"memory"`
	// Evaluation is true on a CPU evaluation Host: every card of host.json is the machine's CPU (`vesta init --cpu`).
	Evaluation bool `json:"evaluation"`
	// Foreign warns that card memory held outside Vesta keeps growing or blocks a Recipe that ran here, naming the
	// largest holders; null while it does not.
	Foreign *ForeignVRAM `json:"foreign"`
	// VRAMUsers is who holds the card memory now, the Fleet view's list; null when this Host cannot say.
	VRAMUsers *VRAMUsers `json:"vram_users"`
	// CatalogError is the Cookbook or Registry commit serve refused to load, and what it uses instead, until a good one
	// is swapped in; null when the Catalog in use is the current one.
	CatalogError *cookbook.Refusal     `json:"catalog_error"`
	CookbookPull *cookbook.PullProblem `json:"cookbook_pull"`
}

// EventView is one telemetry event with the alias of its recipe.
type EventView struct {
	telemetry.StoredEvent
	Alias string `json:"alias"` // Catalog.AliasFor(recipe), "" for claims
}

// seriesReply is the GET /series body: the window asked for, then the column data.
type seriesReply struct {
	Window string `json:"window"`
	telemetry.Series
}

// windows maps ?window= to the span it covers and the Series step.
var windows = map[string]struct{ span, step time.Duration }{
	"1h":  {time.Hour, time.Second},
	"24h": {24 * time.Hour, time.Minute},
	"7d":  {7 * 24 * time.Hour, 5 * time.Minute},
}

// uiRoutes registers the read routes the web UI polls. GET /stream is registered in stream.go.
func uiRoutes(mux *http.ServeMux, d Deps) {
	mux.HandleFunc("GET /status", func(w http.ResponseWriter, r *http.Request) {
		s, err := Status(d)
		if err != nil {
			writeError(w, http.StatusInternalServerError, err)
			return
		}
		httpjson.Write(w, http.StatusOK, s)
	})
	mux.HandleFunc("GET /series", func(w http.ResponseWriter, r *http.Request) {
		name, span, step, err := windowOf(r)
		if err != nil {
			writeError(w, http.StatusBadRequest, err)
			return
		}
		now := time.Now()
		s, err := d.Store.Series(d.Host.Name, now.Add(-span), now, step)
		if err != nil {
			writeError(w, http.StatusInternalServerError, err)
			return
		}
		httpjson.Write(w, http.StatusOK, seriesReply{Window: name, Series: s})
	})
	mux.HandleFunc("GET /activity", func(w http.ResponseWriter, r *http.Request) {
		q := r.URL.Query()
		to := time.Now()
		var from time.Time
		if q.Has("window") {
			_, span, _, err := windowOf(r)
			if err != nil {
				writeError(w, http.StatusBadRequest, err)
				return
			}
			from = to.Add(-span)
		} else {
			var err error
			if from, to, err = rangeOf(r); err != nil {
				writeError(w, http.StatusBadRequest, err)
				return
			}
		}
		a, err := d.Store.Activity(d.Host.Name, from, to, whoOf(r), d.Live.List())
		if err != nil {
			writeError(w, http.StatusInternalServerError, err)
			return
		}
		httpjson.Write(w, http.StatusOK, a)
	})
	mux.HandleFunc("GET /events", func(w http.ResponseWriter, r *http.Request) {
		_, span, _, err := windowOf(r)
		if err != nil {
			writeError(w, http.StatusBadRequest, err)
			return
		}
		now := time.Now()
		evs, err := d.Store.EventsBetween(d.Host.Name, now.Add(-span), now.Add(time.Second))
		if err != nil {
			writeError(w, http.StatusInternalServerError, err)
			return
		}
		out := make([]EventView, 0, len(evs))
		for _, e := range evs {
			out = append(out, EventView{StoredEvent: e, Alias: d.Catalog.Current().AliasFor(e.Recipe)})
		}
		httpjson.Write(w, http.StatusOK, out)
	})
	mux.HandleFunc("GET /requests", func(w http.ResponseWriter, r *http.Request) {
		q := r.URL.Query()
		if q.Has("window") {
			if q.Has("limit") || q.Has("before") {
				writeError(w, http.StatusBadRequest, fmt.Errorf("window cannot be combined with limit or before"))
				return
			}
			_, span, _, err := windowOf(r)
			if err != nil {
				writeError(w, http.StatusBadRequest, err)
				return
			}
			rs, err := d.Store.RequestsSince(d.Host.Name, time.Now().Add(-span), windowRequestCap)
			if err != nil {
				writeError(w, http.StatusInternalServerError, err)
				return
			}
			httpjson.Write(w, http.StatusOK, rs)
			return
		}
		limit, before, err := requestsParams(r)
		if err != nil {
			writeError(w, http.StatusBadRequest, err)
			return
		}
		if q.Has("from") || q.Has("to") {
			from, to, err := rangeOf(r)
			if err != nil {
				writeError(w, http.StatusBadRequest, err)
				return
			}
			rs, err := d.Store.Served(d.Host.Name, telemetry.ServedFilter{From: from, To: to, Who: whoOf(r),
				Deployment: q.Get("deployment"), Before: before}, limit)
			if err != nil {
				writeError(w, http.StatusInternalServerError, err)
				return
			}
			httpjson.Write(w, http.StatusOK, rs)
			return
		}
		rs, err := d.Store.Requests(d.Host.Name, limit, before)
		if err != nil {
			writeError(w, http.StatusInternalServerError, err)
			return
		}
		httpjson.Write(w, http.StatusOK, rs)
	})
}

// whoOf parses ?client= and ?cwd=. An empty cwd picks the requests whose folder is not known; none at all, any folder.
func whoOf(r *http.Request) telemetry.Who {
	q := r.URL.Query()
	who := telemetry.Who{Client: q.Get("client")}
	if q.Has("cwd") {
		cwd := q.Get("cwd")
		who.Cwd = &cwd
	}
	return who
}

// rangeOf parses ?from= and ?to=, Unix seconds with from before to and at most telemetry.MaxActivitySpan apart.
func rangeOf(r *http.Request) (from, to time.Time, err error) {
	q := r.URL.Query()
	f, err1 := strconv.ParseInt(q.Get("from"), 10, 64)
	t, err2 := strconv.ParseInt(q.Get("to"), 10, 64)
	if err1 != nil || err2 != nil || f < 0 || t <= f || t-f > int64(telemetry.MaxActivitySpan/time.Second) {
		return time.Time{}, time.Time{}, fmt.Errorf("from and to must be Unix seconds, from before to, at most %d days apart",
			telemetry.MaxActivitySpan/(24*time.Hour))
	}
	return time.Unix(f, 0), time.Unix(t, 0), nil
}

// windowRequestCap bounds GET /requests?window=, newest first.
const windowRequestCap = 5000

// windowOf parses ?window=: the name, the span it covers, and its Series step. A missing or unknown window is an error.
func windowOf(r *http.Request) (name string, span, step time.Duration, err error) {
	name = r.URL.Query().Get("window")
	w, ok := windows[name]
	if !ok {
		return "", 0, 0, fmt.Errorf("window must be 1h, 24h, or 7d")
	}
	return name, w.span, w.step, nil
}

// requestsParams parses ?limit= (1 to 200, default 50) and ?before= (a row id, 0 = none).
func requestsParams(r *http.Request) (limit int, before int64, err error) {
	limit = 50
	q := r.URL.Query()
	if v := q.Get("limit"); v != "" {
		n, perr := strconv.Atoi(v)
		if perr != nil || n < 1 || n > 200 {
			return 0, 0, fmt.Errorf("limit must be 1 to 200")
		}
		limit = n
	}
	if v := q.Get("before"); v != "" {
		n, perr := strconv.ParseInt(v, 10, 64)
		if perr != nil || n < 0 {
			return 0, 0, fmt.Errorf("before must be a row id of 0 or more")
		}
		before = n
	}
	return limit, before, nil
}

// Status is the host state the web UI reads: every alias on this host's cards with its latest run, the active
// claim rules, whether free holds the cards, and the newest sample. It makes no executor call.
func Status(d Deps) (StatusReply, error) {
	cat := d.Catalog.Current()
	offers, err := cat.Offers(d.Host.Cards)
	if err != nil {
		return StatusReply{}, err
	}
	sample, ok, err := d.Store.NewestSample(d.Host.Name)
	if err != nil {
		return StatusReply{}, err
	}
	var newest *telemetry.Sample
	if ok {
		newest = &sample
	}
	reply := StatusReply{
		Host:        d.Host.Name,
		Models:      modelViews(offers, d.Manager.List(), newest),
		Claims:      d.Manager.Claims(),
		Held:        d.Manager.Held(),
		Units:       d.Manager.Units(),
		Sample:      newest,
		GPULost:     gpuLost(d),
		GPUUnusable: gpuUnusable(d),
		BerthDown:   berthDown(context.Background(), d),
		Aliases:     slices.Sorted(maps.Keys(cat.Aliases)),
		Memory:      memoryView(d),
		Evaluation:  cookbook.Evaluation(d.Host.Cards, cat.Cards),
		Foreign:     d.Foreign.View(context.Background(), d),
		VRAMUsers:   d.Foreign.Users(context.Background(), d),

		CatalogError: d.Catalog.Refusal(),
		CookbookPull: d.Catalog.PullProblem(),
	}
	if reply.Claims == nil {
		reply.Claims = []string{}
	}
	return reply, nil
}

// hostMemory is how d's Host counts its memory (fit.Real's reading of this machine).
func hostMemory(d Deps) gpumem.Memory {
	return d.machine().Memory(d.Host, gpumem.Unified(d.Host, catalogCards(d)))
}

// memoryView is hostMemory as /status says it: kind "none" for a Host without a GPU.
func memoryView(d Deps) gpumem.View {
	return gpumem.ViewOf(hostMemory(d), gpumem.NoGPU(d.Host, catalogCards(d)))
}

// catalogCards are the cards of d's current Catalog, nil before one loads.
func catalogCards(d Deps) map[string]cookbook.Card {
	if cat := d.Catalog.Current(); cat != nil {
		return cat.Cards
	}
	return nil
}

// modelViews lists offers in their order. Each carries its latest run in statuses (the run with the latest Since).
// VRAM comes from sample only when sample names this run and the run is live. It is pure, so tests can pass
// statuses and a sample directly.
func modelViews(offers []cookbook.Offer, statuses []deploy.Status, sample *telemetry.Sample) []ModelView {
	latest := latestRuns(statuses)
	models := make([]ModelView, 0, len(offers))
	for _, o := range offers {
		rec := o.Recipe
		mv := ModelView{
			Alias:  o.Alias,
			Recipe: rec.ID,
			Name:   rec.Short(),
			Engine: o.Launch.Engine,
			Ctx:    o.Launch.Ctx,
			Vision: o.Launch.Vision,
			State:  string(deploy.Stopped),
		}
		if s, ok := latest[rec.ID]; ok {
			mv.State = string(s.State)
			mv.Cause = string(s.Cause)
			mv.Detail = s.Detail
			mv.Since = s.Since
			if isLive(s.State) && sample != nil {
				if v, ok := sample.Holdings[s.Name]; ok {
					mv.VRAM = v // a shared card: this Deployment's own share (ADR 0021)
				} else if sample.Deployment == s.Name {
					mv.VRAM = sample.DeploymentVRAM
				}
			}
		}
		models = append(models, mv)
	}
	return models
}

// latestRuns maps each recipe to its latest run in statuses: the one with the latest Since.
func latestRuns(statuses []deploy.Status) map[string]deploy.Status {
	latest := map[string]deploy.Status{}
	for _, s := range statuses {
		if cur, ok := latest[s.Recipe]; !ok || s.Since.After(cur.Since) {
			latest[s.Recipe] = s
		}
	}
	return latest
}

// isLive reports whether a run in state st holds its card or is taking it.
func isLive(st deploy.State) bool { return st == deploy.Starting || st == deploy.Ready }
