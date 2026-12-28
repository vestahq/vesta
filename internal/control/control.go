// Package control serves the deploy Manager over a unix socket. The CLI talks to it through
// cmd/vesta/ctl.go.
package control

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"syscall"
	"time"

	"github.com/vestahq/vesta/internal/apierr"
	"github.com/vestahq/vesta/internal/audition"
	"github.com/vestahq/vesta/internal/clients"
	"github.com/vestahq/vesta/internal/config"
	"github.com/vestahq/vesta/internal/cookbook"
	"github.com/vestahq/vesta/internal/cookbook/draft"
	"github.com/vestahq/vesta/internal/deploy"
	"github.com/vestahq/vesta/internal/exam"
	"github.com/vestahq/vesta/internal/executor"
	"github.com/vestahq/vesta/internal/explain"
	"github.com/vestahq/vesta/internal/fit"
	"github.com/vestahq/vesta/internal/fleet"
	"github.com/vestahq/vesta/internal/gpumem"
	"github.com/vestahq/vesta/internal/httpjson"
	"github.com/vestahq/vesta/internal/install"
	"github.com/vestahq/vesta/internal/pairing"
	"github.com/vestahq/vesta/internal/peerapi"
	"github.com/vestahq/vesta/internal/prove"
	"github.com/vestahq/vesta/internal/quota"
	"github.com/vestahq/vesta/internal/telemetry"
)

// shutdownTimeout bounds how long Serve waits for in-flight requests after ctx ends. Their contexts
// already derive from ctx, so they normally finish at once; the bound covers a handler that ignores
// cancellation.
const shutdownTimeout = 10 * time.Second

// Deps are the collaborators the handlers need. Manager runs the Deployments; Host and Catalog serve the fit and
// client routes; Keys serves the client routes; Keys and Fleet serve the host routes; Store serves the fit and read
// routes. Stopping ends the open streams. Pairing issues browser pairing codes.
type Deps struct {
	Host    config.Host
	Catalog *cookbook.Live
	Manager *deploy.Manager
	Keys    *clients.Keys
	Fleet   *fleet.Fleet // peers; changed only through the host routes
	// Peers reads the other Hosts for the Fleet-wide reports and remembers one that did not answer (peerapi.DownFor);
	// nil asks each time and remembers none.
	Peers *peerapi.Client
	// JoinWindow is how long POST /hosts waits for its commit before it rolls back; zero means DefaultJoinWindow.
	JoinWindow time.Duration
	// Version is the running vesta's version, as GET /hosts tells vesta host ls; "" when unknown.
	Version  string
	Store    *telemetry.Store
	Live     *telemetry.Live // the requests in flight, which GET /activity counts; nil means none are known
	Stopping <-chan struct{} // closed on daemon shutdown; ends open streams
	Pairing  *pairing.Codes  // issues browser pairing codes for POST /ui/pair

	// Harnesses backs POST /clients/sync and GET /clients/check.
	Harnesses *clients.Syncer
	// FleetChanged is called after a successful POST /hosts or DELETE /hosts/{name}; nil means nothing.
	FleetChanged func()
	// Drafts writes Drafts into the Cookbook for POST and DELETE /drafts; nil makes them answer 503.
	Drafts *draft.Store
	// Reload loads and swaps in the Catalog now. The drafts routes call it after a commit; required with Drafts.
	Reload func() error
	// Models backs GET /models; nil makes it answer 503.
	Models *ModelsSource
	// Installer backs POST, GET and DELETE /install (vesta install); nil makes them answer 503.
	Installer *install.Installer
	// Sampler reports the per-card GPU lost state in GET /status and the stream; nil means no card state.
	Sampler *telemetry.Sampler
	// Foreign reads the card memory other processes hold, for the "foreign" warning of GET /status, the stream and GET
	// /metrics; nil means none.
	Foreign *Foreign
	// Machine is what Fit reads from this machine; nil means fit.Real. The dev server brings a fixed one.
	Machine fit.Machine
	// Usage reads this Host's quota readings for GET /plans and GET /metrics; nil means none.
	Usage func(ctx context.Context) ([]quota.Reading, error)
	// HarnessRoles reads the models the Roles of this Host's Harnesses use now, for GET /roles; nil means none known.
	HarnessRoles func() (map[string]map[string]string, []error)
	// Warnings cross-checks the Catalog against omp's data on this Host (roles.Warn) for GET /roles, given what each
	// Harness's Roles use now; nil means no warnings.
	Warnings func(ctx context.Context, cat *cookbook.Catalog, current map[string]map[string]string) []string
	// Auditions backs the Auditions routes (the Roles view); nil makes them answer 503.
	Auditions *audition.Store
	// Prover backs POST /prove (vesta prove); nil makes it answer 503.
	Prover *prove.Prover
	// Start backs GET /start, the web UI's Get started card (doctor, the first model to try, the Harnesses); nil makes
	// it answer 503.
	Start StartFunc
	// ExamRuns backs the Exam run routes (the Roles view); nil makes them answer 503.
	ExamRuns *exam.Runner
	// Daemon is the executor's own daemon (berthd), for berth_down in GET /status and the stream and for POST /berth/start;
	// nil means the executor has none.
	Daemon executor.Daemon
	// Explain backs POST /pools/explain, the dry run of a Pool request; peer is true for a call forwarded by a peer
	// Host. The endpoint implements it (wire sets it); nil makes the route answer 503.
	Explain func(ctx context.Context, req explain.Request, peer bool) (explain.Reply, error)
}

// Handler returns the control API's routes. It is the one mux for this socket: fitRoutes and clientRoutes register
// their routes on it before it is returned. Do not create a second mux.
func Handler(d Deps) http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("POST /up", up(d))
	mux.HandleFunc("POST /down", down(d))
	mux.HandleFunc("GET /ps", ps(d))
	mux.HandleFunc("POST /free", free(d))
	keepRoutes(mux, d)
	fitRoutes(mux, d)
	poolsRoutes(mux, d)
	explainRoutes(mux, d)
	clientRoutes(mux, d)
	hostRoutes(mux, d)
	uiRoutes(mux, d)
	draftRoutes(mux, d)
	modelsRoutes(mux, d)
	installRoutes(mux, d)
	startRoutes(mux, d)
	proveRoutes(mux, d)
	metricsRoutes(mux, d)
	plansRoutes(mux, d)
	rolesRoutes(mux, d)
	auditionRoutes(mux, d)
	examRoutes(mux, d)
	examRunRoutes(mux, d)
	examOnlineRoutes(mux, d)
	berthRoutes(mux, d)
	forwardRoutes(mux, d)
	mux.HandleFunc("GET /stream", streamRoute(d))
	pairRoutes(mux, d)
	return mux
}

// Serve listens on the unix socket at sock until ctx is cancelled. It removes a stale socket file
// first and returns nil after a clean shutdown. Request contexts derive from ctx, so cancelling ctx
// also ends any request still waiting on a Berth grant or on readiness; Shutdown then returns.
// The socket is owner-only (0600) and its directory is 0700.
func Serve(ctx context.Context, sock string, d Deps) error {
	dir := filepath.Dir(sock)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return fmt.Errorf("create socket dir: %w", err)
	}
	// MkdirAll leaves an existing directory's mode alone, so set it explicitly.
	if err := os.Chmod(dir, 0o700); err != nil {
		return fmt.Errorf("chmod socket dir: %w", err)
	}
	if err := os.Remove(sock); err != nil && !errors.Is(err, os.ErrNotExist) {
		return fmt.Errorf("remove stale socket: %w", err)
	}
	ln, err := listenPrivate(sock)
	if err != nil {
		return fmt.Errorf("listen %s: %w", sock, err)
	}
	// No WriteTimeout: POST /up may wait for readiness for up to 15 minutes.
	srv := &http.Server{
		Handler:           Handler(d),
		ReadHeaderTimeout: 10 * time.Second,
		BaseContext:       func(net.Listener) context.Context { return ctx },
	}
	served := make(chan error, 1)
	go func() { served <- srv.Serve(ln) }()

	select {
	case err := <-served:
		// Serve stopped on its own, before ctx ended: report it.
		if errors.Is(err, http.ErrServerClosed) {
			return nil
		}
		return err
	case <-ctx.Done():
	}
	sctx, cancel := context.WithTimeout(context.Background(), shutdownTimeout)
	defer cancel()
	if err := srv.Shutdown(sctx); err != nil {
		_ = srv.Close()
	}
	if err := <-served; err != nil && !errors.Is(err, http.ErrServerClosed) {
		return err
	}
	return nil
}

// listenPrivate binds the unix socket at sock under a 0177 umask, so it is created 0600 with no window
// where it is wider. The umask is restored before it returns.
func listenPrivate(sock string) (net.Listener, error) {
	old := syscall.Umask(0o177)
	defer syscall.Umask(old)
	return net.Listen("unix", sock)
}

func up(d Deps) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			Model string `json:"model"`
			Force bool   `json:"force"` // skip the room check (vesta up --force)
			// AllowImage starts a Registry recipe whose image is not in images.allow (vesta up --allow-image).
			AllowImage bool `json:"allow_image"`
		}
		if !decode(w, r, &req) {
			return
		}
		if req.Model == "" {
			writeError(w, http.StatusBadRequest, errors.New("model is required"))
			return
		}
		st, err := d.Manager.StartWith(r.Context(), req.Model, deploy.CauseCLI, deploy.StartOpts{Force: req.Force, AllowImage: req.AllowImage})
		if err != nil {
			writeManagerError(w, err)
			return
		}
		httpjson.Write(w, http.StatusOK, st)
	}
}

func down(d Deps) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			Model string `json:"model"`
		}
		if !decode(w, r, &req) {
			return
		}
		halted, err := d.Manager.Down(r.Context(), req.Model)
		if err != nil {
			writeManagerError(w, err)
			return
		}
		httpjson.Write(w, http.StatusOK, DownReply{OK: true, Stopped: nonNil(halted)})
	}
}

// PsReply is GET /ps?warnings=1: the Deployments with what explains their failures at the Host level, so vesta ps
// needs no second call. GPULost, Yielded and Kept are always arrays, GPUUnusable is "" while the cards work; CatalogError is null unless serve refused a Cookbook or
// Registry commit. Plain GET /ps answers the bare list of Deployments, which the Fleet's peers and old clients read.
type PsReply struct {
	Deployments  []deploy.Status   `json:"deployments"`
	GPULost      []string          `json:"gpu_lost"`
	GPUUnusable  string            `json:"gpu_unusable"`
	CatalogError *cookbook.Refusal `json:"catalog_error"`
	// Memory is how the Host counts its card memory (see StatusReply.Memory).
	Memory gpumem.View `json:"memory"`
	// Yielded is the units a start stopped for the card (host.json's yield) since vesta serve began.
	Yielded []deploy.Yielded `json:"yielded"`
	// Kept is the Keeps in force: the units the card is kept for (vesta keep).
	Kept []deploy.Keep `json:"kept"`
}

func ps(d Deps) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		list := d.Manager.List()
		if r.URL.Query().Get("warnings") == "" {
			httpjson.Write(w, http.StatusOK, list)
			return
		}
		httpjson.Write(w, http.StatusOK, PsReply{Deployments: list, GPULost: gpuLost(d), GPUUnusable: gpuUnusable(d), CatalogError: d.Catalog.Refusal(), Memory: memoryView(d), Yielded: d.Manager.Yielded(), Kept: d.Manager.Kept()})
	}
}

// gpuLost names the PCI bus ids of the cards that fell off the bus, ascending; an empty array when none, or when the
// Host does not track them.
func gpuLost(d Deps) []string {
	if d.Sampler != nil {
		if lost := d.Sampler.Lost(); len(lost) > 0 {
			return lost
		}
	}
	return []string{}
}

// gpuUnusable is why no card of this Host can be used (NVML does not start), "" when they can or when the Host does
// not track it.
func gpuUnusable(d Deps) string {
	if d.Sampler != nil {
		return d.Sampler.Unusable()
	}
	return ""
}

func free(d Deps) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			Release bool `json:"release"`
		}
		if !decode(w, r, &req) {
			return
		}
		reply := FreeReply{Stopped: []deploy.Halted{}}
		if req.Release {
			released, err := d.Manager.Release()
			if err != nil {
				writeManagerError(w, err)
				return
			}
			reply.Released = released
		} else {
			halted, already, err := d.Manager.Free(r.Context())
			if err != nil {
				writeManagerError(w, err)
				return
			}
			reply.Stopped, reply.AlreadyHeld = nonNil(halted), already
		}
		reply.Held = d.Manager.Held()
		httpjson.Write(w, http.StatusOK, reply)
	}
}

// DownReply is the POST /down body: ok, and the Deployments the call stopped, as they stood (empty when the model was
// not running).
type DownReply struct {
	OK      bool            `json:"ok"`
	Stopped []deploy.Halted `json:"stopped"`
}

// FreeReply is the POST /free body. Held is whether vesta holds the cards after the call. Stopped is what a free
// stopped, AlreadyHeld that the cards were held before it (so it did nothing), and Released that a release dropped a
// hold (false when none was held).
type FreeReply struct {
	Held        bool            `json:"held"`
	Stopped     []deploy.Halted `json:"stopped"`
	AlreadyHeld bool            `json:"already_held"`
	Released    bool            `json:"released"`
}

// nonNil is s, or an empty slice for nil, so a reply prints [] and not null.
func nonNil[T any](s []T) []T {
	if s == nil {
		return []T{}
	}
	return s
}

// writeManagerError answers a Manager error with the status apierr maps it to (500 when unmapped) and {"error": text}.
// An error that carries a deploy.Hint adds it as "hint": the structured next step, for a client that offers it as a
// button. The text of "error" is the same with or without it, so the CLI prints what it always printed.
func writeManagerError(w http.ResponseWriter, err error) {
	status, _, ok := apierr.Status(err)
	if !ok {
		status = http.StatusInternalServerError
	}
	body := map[string]any{"error": err.Error()}
	if h, ok := deploy.HintOf(err); ok {
		body["hint"] = h
	}
	httpjson.Write(w, status, body)
}

// maxBody is the largest request body a control route reads.
const maxBody = 1 << 20

// decode reads a JSON object body into v, numbers in untyped fields as json.Number. An empty body is accepted. It
// refuses what a typo would turn into the route's default (a body with a field v lacks, which would make /down stop
// everything), a body that is not one JSON object, and data after it. A malformed body is 400; one over maxBody is
// 413. On a refusal it replies and returns false.
func decode(w http.ResponseWriter, r *http.Request, v any) bool {
	r.Body = http.MaxBytesReader(w, r.Body, maxBody)
	var raw json.RawMessage
	dec := json.NewDecoder(r.Body)
	err := dec.Decode(&raw)
	if errors.Is(err, io.EOF) {
		return true
	}
	if err == nil {
		if _, rest := dec.Token(); !errors.Is(rest, io.EOF) {
			err = errors.New("unexpected data after the JSON body")
			if mbe, ok := errors.AsType[*http.MaxBytesError](rest); ok {
				err = mbe
			}
		} else if !bytes.HasPrefix(raw, []byte("{")) {
			err = errors.New("the body must be a JSON object")
		}
	}
	if err == nil {
		dec = json.NewDecoder(bytes.NewReader(raw))
		dec.UseNumber()
		dec.DisallowUnknownFields()
		err = dec.Decode(v)
	}
	if err != nil {
		if mbe, ok := errors.AsType[*http.MaxBytesError](err); ok {
			writeError(w, http.StatusRequestEntityTooLarge, fmt.Errorf("request body too large (limit %d bytes)", mbe.Limit))
			return false
		}
		writeError(w, http.StatusBadRequest, fmt.Errorf("bad request body: %w", err))
		return false
	}
	return true
}

// writeError writes err as {"error": "..."} with the given status code.
func writeError(w http.ResponseWriter, code int, err error) {
	httpjson.Error(w, code, err.Error())
}

// machine is the Machine Fit reads: Deps.Machine, else this one.
func (d Deps) machine() fit.Machine {
	if d.Machine != nil {
		return d.Machine
	}
	return fit.Real
}
