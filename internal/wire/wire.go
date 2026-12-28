// Package wire assembles the control plane's HTTP surface — the control API, the web UI and the endpoint mux — from
// the adapters a Host's serve and the dev server each bring. Deps construction lives here so a dependency is wired
// once and a builder cannot silently omit one: this Host's room and the Models source are derived from the required
// adapters, and Build refuses the adapters the routes cannot do without.
package wire

import (
	"cmp"
	"context"
	"fmt"
	"net/http"

	"github.com/vestahq/vesta/internal/audition"
	"github.com/vestahq/vesta/internal/clients"
	"github.com/vestahq/vesta/internal/config"
	"github.com/vestahq/vesta/internal/control"
	"github.com/vestahq/vesta/internal/cookbook"
	"github.com/vestahq/vesta/internal/cookbook/draft"
	"github.com/vestahq/vesta/internal/deploy"
	"github.com/vestahq/vesta/internal/endpoint"
	"github.com/vestahq/vesta/internal/exam"
	"github.com/vestahq/vesta/internal/executor"
	"github.com/vestahq/vesta/internal/explain"
	"github.com/vestahq/vesta/internal/fit"
	"github.com/vestahq/vesta/internal/fleet"
	"github.com/vestahq/vesta/internal/install"
	"github.com/vestahq/vesta/internal/pairing"
	"github.com/vestahq/vesta/internal/peerapi"
	"github.com/vestahq/vesta/internal/prove"
	"github.com/vestahq/vesta/internal/quota"
	"github.com/vestahq/vesta/internal/telemetry"
	"github.com/vestahq/vesta/internal/ui"
)

// Adapters are what serve (real) and the dev server (fake) each bring to Build. The required ones back routes that
// cannot answer without them; the optional ones follow control.Deps' documented nil behaviour (503, none, no-op).
type Adapters struct {
	Host     config.Host
	Catalog  *cookbook.Live
	Manager  *deploy.Manager
	Store    *telemetry.Store
	Keys     *clients.Keys
	Fleet    *fleet.Fleet    // peers to forward to; nil means none
	Pairing  *pairing.Codes  // issues browser pairing codes; nil answers 503
	Stopping <-chan struct{} // closed on daemon shutdown; nil never closes
	Version  string

	Drafts       *draft.Store       // nil answers 503
	Reload       func() error       // loads and swaps the Catalog now; required with Drafts
	Installer    *install.Installer // nil answers 503
	Start        control.StartFunc  // backs GET /start, the Get started card; nil answers 503
	Harnesses    *clients.Syncer    // nil answers 503
	FleetChanged func()             // nil means nothing
	Machine      fit.Machine        // what Fit reads from this machine; nil means fit.Real
	Sampler      *telemetry.Sampler // per-card GPU lost state in GET /status and the stream; nil means none
	Foreign      *control.Foreign   // card memory held outside Vesta, for the "foreign" warning; nil means none
	// Usage reads this Host's quota readings (omp's, quota.ReadOmp); nil means none.
	Usage func(ctx context.Context) ([]quota.Reading, error)
	// HarnessRoles reads the models the Roles of this Host's Harnesses use now (roles.Current); nil means none known.
	HarnessRoles func() (map[string]map[string]string, []error)
	// Warnings cross-checks the Catalog against omp's data (roles.Warn), for GET /roles; nil means no warnings.
	Warnings  func(ctx context.Context, cat *cookbook.Catalog, current map[string]map[string]string) []string
	Auditions *audition.Store // the Auditions routes; nil answers 503
	Prover    *prove.Prover   // POST /prove; nil answers 503
	ExamRuns  *exam.Runner    // the Exam run routes; nil answers 503
	Daemon    executor.Daemon // the executor's own daemon (berthd); nil means it has none
}

// Handlers is what Build assembles: the control socket's Deps (control.Serve opens it with them), the public mux, and
// the Models source a Catalog swap reloads.
type Handlers struct {
	Control control.Deps
	Mux     *http.ServeMux
	Models  *control.ModelsSource
}

// Build derives this Host's room and the Models source from the required adapters, wires the control API, the web UI
// and the endpoint on one mux, and returns the control Deps for the control socket.
func Build(a Adapters) (Handlers, error) {
	switch {
	case a.Catalog == nil:
		return Handlers{}, fmt.Errorf("wire: a Catalog is required")
	case a.Manager == nil:
		return Handlers{}, fmt.Errorf("wire: a Deployment Manager is required")
	case a.Store == nil:
		return Handlers{}, fmt.Errorf("wire: a telemetry Store is required")
	case a.Keys == nil:
		return Handlers{}, fmt.Errorf("wire: client Keys are required")
	}
	machine := a.Machine
	if machine == nil {
		machine = fit.Real
	}
	room := func() fit.Report { return fit.Rooms(a.Host, machine, a.Catalog.Current(), a.Store) }
	models := control.NewModelsSource(a.Host.Registry.Dirs(), room)
	peers := peerapi.New() // one transport and one memory of down peers for the control routes and the endpoint
	live := &telemetry.Live{}
	cdeps := control.Deps{
		Host:     a.Host,
		Catalog:  a.Catalog,
		Manager:  a.Manager,
		Store:    a.Store,
		Live:     live,
		Keys:     a.Keys,
		Fleet:    a.Fleet,
		Peers:    peers,
		Version:  a.Version,
		Pairing:  a.Pairing,
		Stopping: a.Stopping,

		Harnesses:    a.Harnesses,
		FleetChanged: a.FleetChanged,
		Drafts:       a.Drafts,
		Reload:       a.Reload,
		Models:       models,
		Installer:    a.Installer,
		Start:        a.Start,
		Sampler:      a.Sampler,
		Foreign:      a.Foreign,
		Machine:      machine,
		Usage:        a.Usage,
		HarnessRoles: a.HarnessRoles,
		Warnings:     a.Warnings,
		Auditions:    a.Auditions,
		Prover:       a.Prover,
		ExamRuns:     a.ExamRuns,
		Daemon:       a.Daemon,
	}
	var ep *endpoint.Server // built below, once the control API it serves to peers exists
	cdeps.Explain = func(ctx context.Context, req explain.Request, peer bool) (explain.Reply, error) {
		return ep.Explain(ctx, req, peer)
	}
	ctl := control.Handler(cdeps)
	mux := http.NewServeMux()
	mux.Handle("/ui/", ui.Handler(ui.Deps{
		Control:  ctl,
		Keys:     a.Keys,
		Pairing:  a.Pairing,
		Stopping: a.Stopping,
		Host:     a.Host,
		Fleet:    a.Fleet,
		Version:  a.Version,
	}))
	ep = endpoint.New(endpoint.Deps{
		Host:        a.Host,
		Catalog:     a.Catalog,
		CookbookDir: a.Host.Cookbook,
		Manager:     a.Manager,
		Keys:        a.Keys,
		Store:       a.Store,
		Live:        live,
		Fleet:       a.Fleet,
		Peers:       peers,
		Speeds:      a.Store,
		Room:        room,
		// localFits reports whether a recipe on this Host's card can start now: Fit's card check, so a Pool never
		// loads a recipe whose card is contested. Fit errors (not installed, no launch) leave the member in — the
		// start path refuses with its own named cause.
		RecipeFit: func(r cookbook.Recipe) (bool, string) {
			v, err := fit.Of(a.Host, machine, a.Catalog.Current(), a.Store, r)
			if err != nil {
				return false, err.Error()
			}
			return v.Card == "", cmp.Or(v.Card, v.Why())
		},
		Control:      ctl,
		CardState:    cardState(a.Sampler),
		OtherHolds:   func() (uint64, bool) { return fit.OtherHolds(a.Store, a.Host) },
		Version:      a.Version,
		Stopping:     a.Stopping,
		PlanStates:   control.NewPlanCache(cdeps).States,
		HarnessRoles: a.HarnessRoles,
	})
	mux.Handle("/", ep.Handler())
	return Handlers{Control: cdeps, Mux: mux, Models: models}, nil
}

// cardState is what the endpoint's hello says of the cards: those lost and why none can be used. A nil sampler says
// nothing.
func cardState(s *telemetry.Sampler) func() ([]string, string) {
	if s == nil {
		return nil
	}
	return func() ([]string, string) { return s.Lost(), s.Unusable() }
}
