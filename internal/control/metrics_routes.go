package control

import (
	"context"
	"net/http"
	"slices"
	"time"

	"github.com/vestahq/vesta/internal/cookbook"
	"github.com/vestahq/vesta/internal/deploy"
	"github.com/vestahq/vesta/internal/gpumem"
	"github.com/vestahq/vesta/internal/httpjson"
	"github.com/vestahq/vesta/internal/quota"
	"github.com/vestahq/vesta/internal/telemetry"
)

// metricsRoutes registers GET /metrics, the one document an agent reads to learn how this Host is doing: current
// Deployment, latest sample, claims, hold, lost cards, aliases, the measured speed of every recipe served over the
// window, and each Plan's state from the freshest readings in the Fleet. ?since= sets the window (ParseWindow,
// default "24h").
func metricsRoutes(mux *http.ServeMux, d Deps) {
	mux.HandleFunc("GET /metrics", metricsRoute(d))
}

// MetricsReply is the GET /metrics body: everything an agent needs to know how the Host is doing, in one JSON
// document. Window is copied from the request, e.g. "24h". Speeds is keyed by recipe ID, empty when the catalog has
// no recipes or no request recorded. Deployment is nil when no Deployment is routable. Sample is nil when the
// sample stream has no data in the last two minutes. Plans is GET /plans?fleet=1's. CatalogError is null unless serve refused a Cookbook or Registry commit.
type MetricsReply struct {
	Host       string         `json:"host"`
	Now        time.Time      `json:"now"`
	Deployment *deploy.Status `json:"deployment"`
	// Loaded is every Deployment that holds the card: more than one when a Group shares it, with Deployment the first.
	Loaded  []deploy.Status   `json:"loaded,omitempty"`
	Sample  *telemetry.Sample `json:"sample"`
	Claims  []string          `json:"claims"`
	Held    bool              `json:"held"`
	GPULost []string          `json:"gpu_lost"`
	// GPUUnusable is why no card can be used (NVML does not start); "" when they can.
	GPUUnusable string `json:"gpu_unusable"`
	// Foreign is the warning of GET /status: card memory held outside Vesta keeps growing or blocks a Recipe; null when not.
	Foreign *ForeignVRAM `json:"foreign"`
	// VRAMUsers is who holds the card memory now; null when the Host cannot say (see VRAMUsers).
	VRAMUsers *VRAMUsers `json:"vram_users"`
	Aliases   []string   `json:"aliases"`
	// Memory is how the Host counts its card memory (see StatusReply.Memory).
	Memory gpumem.View                `json:"memory"`
	Speeds map[string]telemetry.Speed `json:"speeds"`
	Plans  []quota.PlanState          `json:"plans"`
	Window string                     `json:"window"`
	// CatalogError is the Cookbook or Registry commit serve refused, and what it uses instead; null when none.
	CatalogError *cookbook.Refusal `json:"catalog_error"`
	// CookbookPull is why the Cookbook could not be pulled (pull_cookbook); null when it can or is not pulled.
	CookbookPull *cookbook.PullProblem `json:"cookbook_pull"`
	// CookbookHead is the commit this Host's Cookbook is on; "" when it is not a git checkout this Host can read.
	CookbookHead string `json:"cookbook_head"`
}

// metricsRoute serves GET /metrics.
func metricsRoute(d Deps) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		window := r.URL.Query().Get("since")
		if window == "" {
			window = "24h"
		}
		span, err := ParseWindow(window)
		if err != nil {
			writeError(w, http.StatusBadRequest, err)
			return
		}
		reply, err := metrics(r.Context(), d, window, time.Now().Add(-span))
		if err != nil {
			writeError(w, http.StatusInternalServerError, err)
			return
		}
		httpjson.Write(w, http.StatusOK, reply)
	}
}

// metrics assembles the reply for the Host.
func metrics(ctx context.Context, d Deps, window string, since time.Time) (MetricsReply, error) {
	reply := MetricsReply{
		Host:        d.Host.Name,
		Now:         time.Now(),
		Claims:      d.Manager.Claims(),
		Held:        d.Manager.Held(),
		GPULost:     gpuLost(d),
		GPUUnusable: gpuUnusable(d),
		Foreign:     d.Foreign.View(ctx, d),
		VRAMUsers:   d.Foreign.Users(ctx, d),
		Aliases:     []string{},
		Memory:      memoryView(d),
		Speeds:      map[string]telemetry.Speed{},
		Window:      window,

		CatalogError: d.Catalog.Refusal(),
		CookbookPull: d.Catalog.PullProblem(),
	}
	if d.Drafts != nil {
		reply.CookbookHead, _ = d.Drafts.Head(ctx)
	}
	if active, ok := d.Manager.Active(); ok {
		st := active
		reply.Deployment = &st
	}
	if loaded := d.Manager.Loaded(); len(loaded) > 1 {
		reply.Loaded = loaded
	}
	sample, ok, err := d.Store.LatestSample(d.Host.Name, time.Now().Add(-2*time.Minute))
	if err != nil {
		return MetricsReply{}, err
	}
	if ok {
		s := sample
		reply.Sample = &s
	}
	cat := d.Catalog.Current()
	if cat != nil {
		for alias := range cat.Aliases {
			reply.Aliases = append(reply.Aliases, alias)
		}
		slices.Sort(reply.Aliases)
	}
	speeds, err := d.Store.RecipeSpeeds(d.Host.Name, since)
	if err != nil {
		return MetricsReply{}, err
	}
	reply.Speeds = speeds
	reply.Plans = plans(ctx, d, true).Plans
	if reply.Speeds == nil {
		reply.Speeds = map[string]telemetry.Speed{}
	}
	return reply, nil
}
