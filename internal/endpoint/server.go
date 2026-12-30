// Package endpoint is the client-facing OpenAI- and Anthropic-compatible API. It authenticates API keys, lists
// aliases, applies the engine dialect's reasoning effort, ensures the Deployment is running, and proxies the request.
package endpoint

import (
	"context"
	"fmt"
	"maps"
	"net/http"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/vestahq/vesta/internal/clients"
	"github.com/vestahq/vesta/internal/config"
	"github.com/vestahq/vesta/internal/cookbook"
	"github.com/vestahq/vesta/internal/deploy"
	"github.com/vestahq/vesta/internal/dialect"
	"github.com/vestahq/vesta/internal/fit"
	"github.com/vestahq/vesta/internal/fleet"
	"github.com/vestahq/vesta/internal/httpjson"
	"github.com/vestahq/vesta/internal/peerapi"
	"github.com/vestahq/vesta/internal/quota"
	"github.com/vestahq/vesta/internal/roles"
	"github.com/vestahq/vesta/internal/telemetry"
)

// Manager starts and finds Deployments. *deploy.Manager satisfies it.
type Manager interface {
	// Acquire returns once name's Deployment is Ready, and keeps it from being switched away until release is called.
	Acquire(ctx context.Context, name string, cause deploy.Cause) (st deploy.Status, release func(), err error)
	// AcquireInOrder is Acquire for a member a Pool's order asks for ahead of others that can answer (ADR 0027).
	AcquireInOrder(ctx context.Context, name string, cause deploy.Cause) (st deploy.Status, release func(), err error)
	// OrderWait says why AcquireInOrder would not start r now, "" when it would, for an r that is not loaded.
	OrderWait(r cookbook.Recipe) string
	// Active returns the Deployment that holds the card, Ready or loading; ok is false when none does.
	Active() (st deploy.Status, ok bool)
	// Loaded returns every Deployment that holds the card, Ready or loading: several when a Group shares it.
	Loaded() []deploy.Status
	// SharedDuring reports whether more than one Deployment held the card at any point between from and to.
	SharedDuring(from, to time.Time) bool
}

// Keys looks up client API keys. *clients.Keys satisfies it.
type Keys interface {
	Lookup(token string) (clients.Client, bool)
	// List returns every Client, for a request that names one (explain).
	List() []clients.Client
}

// Recorder receives one telemetry Request per proxied call, one Step per call a Harness reports, and the folder each
// Harness session says it runs in. *telemetry.Store satisfies it.
type Recorder interface {
	AddRequest(q telemetry.Request) error
	AddStep(x telemetry.Step) error
	SetSession(client, session, cwd string, at time.Time) error
	SessionCwd(client, session string) (string, error)
}

// Fleet lists the peers a request may be forwarded to. *fleet.Fleet satisfies it; nil means no peers.
type Fleet interface {
	Peers() []fleet.Peer
	Token(name string) (string, bool)
}

// Speeds summarises this Host's measured speed per recipe. *telemetry.Store satisfies it.
type Speeds interface {
	RecipeSpeeds(host string, since time.Time) (map[string]telemetry.Speed, error)
}

// Deps are the endpoint's collaborators.
type Deps struct {
	Host    config.Host
	Catalog *cookbook.Live
	// CookbookDir is where the Cookbook's saved Auditions and Exams are, for the Pools' step Strategy; "" means no
	// evidence, so that Strategy drops nothing (or, with "unknown": "drop", everything it may).
	CookbookDir string
	Manager     Manager
	Keys        Keys
	Store       Recorder
	Live        *telemetry.Live   // told of each request while an engine serves it; nil keeps none
	Fleet       Fleet             // peers to forward to; nil means none
	Speeds      Speeds            // serves /v1/vesta/measured to peers; nil answers 404
	Room        func() fit.Report // what this Host says of its recipes: room verdict and install state; nil sends none
	Control     http.Handler      // the control API, for peers' /v1/vesta/control/ calls; nil answers 404
	// RecipeFit reports whether a recipe can start on this Host's card right now, for the Pool's member choice;
	// nil means every recipe passes. The card counts as free of Vesta's own Deployments, which a start replaces. why is
	// the reason it cannot, or, when ok, what the start will be refused for all the same (no room, not installed; "" for
	// nothing): the text GET /pools shows as cannot_start.
	RecipeFit func(r cookbook.Recipe) (ok bool, why string)
	// CardState reports this Host's cards that fell off the bus and why none can be used ("" when they can), for
	// /v1/vesta/hello; nil means no card problem is known.
	CardState func() (lost []string, unusable string)
	// OtherHolds is the card memory processes outside Vesta hold now, for retrying a contested start once it drops; nil
	// retries on the backoff alone.
	OtherHolds func() (bytes uint64, ok bool)
	Version    string          // vesta's version, for /v1/vesta/hello
	Stopping   <-chan struct{} // closed when shutdown begins; nil never closes
	// PlanStates is every Plan's state across the Fleet, for /v1/vesta/choose; nil means no Plan has one. It must not
	// wait on a peer: the Harness extension gives up on choose after 300 ms (control.PlanCache).
	PlanStates func(ctx context.Context) []quota.PlanState
	// HarnessRoles reads the models the Roles of this Host's Harnesses use now, for /v1/vesta/choose; nil means
	// none known.
	HarnessRoles func() (map[string]map[string]string, []error)
	// Peers calls the other Hosts and remembers one that did not answer (peerapi.DownFor); nil makes a Client of its own.
	Peers *peerapi.Client
}

// Server is the endpoint's http.Handler factory.
type Server struct {
	deps        Deps
	upstream    *http.Client
	peers       *peerapi.Client // calls peer endpoints and remembers the ones that did not answer
	bodyLimit   int64
	bodyTimeout time.Duration
	watchEvery  time.Duration // whileThere's

	cardsMu sync.Mutex
	cards   map[string]cardsCache // peer name -> its card state as last read (peerCards), guarded by cardsMu

	psMu sync.Mutex
	ps   map[string]*psEntry // peer name -> its Ready recipes as last read (peerPS), guarded by psMu

	saysMu sync.Mutex
	says   map[string]sayEntry // memberKey -> what its peer last said of it (peerSays), guarded by saysMu

	contestedMu sync.Mutex
	contested   map[string]contestedMemo // recipe -> its last start refused for a contested card (noteContested), guarded by contestedMu

	evMu  sync.Mutex
	evCat *cookbook.Catalog                          // the Catalog ev was read for
	ev    map[string]map[string]roles.MemberEvidence // Pool -> member -> its evidence (stepEvidence), guarded by evMu
}

// New returns a Server for d.
func New(d Deps) *Server {
	peers := d.Peers
	if peers == nil {
		peers = peerapi.New()
	}
	return &Server{deps: d, upstream: http.DefaultClient, peers: peers, bodyLimit: maxBody,
		bodyTimeout: d.Host.BodyTimeout(), watchEvery: watchEvery, cards: map[string]cardsCache{}, ps: map[string]*psEntry{}, says: map[string]sayEntry{}, contested: map[string]contestedMemo{}, ev: map[string]map[string]roles.MemberEvidence{}}
}

// Handler returns the routes behind API-key auth.
func (s *Server) Handler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /v1/models", s.models)
	mux.HandleFunc("GET /v1/models/{id...}", s.model)
	mux.HandleFunc("POST /v1/chat/completions", s.proxy("chat", dialect.Dialect.Chat))
	mux.HandleFunc("POST /v1/completions", s.proxy("completions", nil))
	mux.HandleFunc("POST /v1/embeddings", s.proxy("embeddings", nil))
	mux.HandleFunc("POST /v1/classify", s.proxy("classify", nil))
	mux.HandleFunc("POST /v1/images/generations", s.proxyFor("images", cookbook.CapabilityImage, nil))
	mux.HandleFunc("POST "+transcriptionsPath, s.proxyFor(apiTranscriptions, cookbook.CapabilityTranscribe, nil))
	mux.HandleFunc("POST /v1/messages", s.proxy("messages", dialect.Dialect.Messages))
	mux.HandleFunc("POST /v1/responses", s.proxy("responses", dialect.Dialect.Responses))
	mux.HandleFunc("POST /v1/messages/count_tokens", s.proxy("count_tokens", nil))
	mux.HandleFunc("GET "+peerapi.Measured, s.measured)
	mux.HandleFunc("GET "+peerapi.Hello, s.hello)
	mux.HandleFunc("POST "+peerapi.Choose, s.choose)
	mux.HandleFunc("POST "+peerapi.Report, s.report)
	mux.HandleFunc("POST "+peerapi.Session, s.session)
	mux.HandleFunc("GET "+peerapi.Weights+"/{rest...}", s.shareWeights)
	mux.HandleFunc(peerapi.ControlPrefix+"/", s.control)
	return withRequestID(s.auth(jsonMuxErrors(mux)))
}

// jsonMuxErrors answers the 404 and 405 the mux would send as text/plain with an error body in the wire shape of the
// API the request used, so an SDK parses it. The 405 keeps the mux's Allow header. Redirects and matched routes pass
// through.
func jsonMuxErrors(mux *http.ServeMux) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		h, pattern := mux.Handler(r)
		if pattern != "" {
			mux.ServeHTTP(w, r) // not h: only the mux sets the request's path values
			return
		}
		probe := &statusProbe{header: http.Header{}}
		h.ServeHTTP(probe, r)
		switch probe.status {
		case http.StatusNotFound:
			writeError(w, r, http.StatusNotFound, fmt.Sprintf("no such route: %s %s", r.Method, r.URL.Path))
		case http.StatusMethodNotAllowed:
			if allow := probe.header.Get("Allow"); allow != "" {
				w.Header().Set("Allow", allow)
			}
			writeError(w, r, http.StatusMethodNotAllowed, fmt.Sprintf("%s is not allowed on %s", r.Method, r.URL.Path))
		default: // a redirect to the cleaned path
			mux.ServeHTTP(w, r)
		}
	})
}

// statusProbe records the status and headers of a handler's answer and drops its body.
type statusProbe struct {
	header http.Header
	status int
}

func (p *statusProbe) Header() http.Header         { return p.header }
func (p *statusProbe) Write(b []byte) (int, error) { return len(b), nil }
func (p *statusProbe) WriteHeader(status int) {
	if p.status == 0 {
		p.status = status
	}
}

// ctxKey carries the authenticated client through the request context.
type ctxKey struct{}

// ctxKeyToken carries the key that authenticated the request.
type ctxKeyToken struct{}

// auth accepts "Authorization: Bearer <key>" or "x-api-key: <key>" and attaches the client to the context.
func (s *Server) auth(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		tokens := apiKeys(r)
		if len(tokens) == 0 {
			if scheme, _, _ := strings.Cut(strings.TrimSpace(r.Header.Get("Authorization")), " "); scheme != "" && !strings.EqualFold(scheme, "Bearer") {
				writeError(w, r, http.StatusUnauthorized, "unsupported auth scheme")
				return
			}
			writeError(w, r, http.StatusUnauthorized, "missing API key")
			return
		}
		var client clients.Client
		var token string
		found := false
		for _, t := range tokens {
			if client, found = s.deps.Keys.Lookup(t); found {
				token = t
				break
			}
		}
		if !found {
			writeError(w, r, http.StatusUnauthorized, "unknown API key")
			return
		}
		if client.Harness == "web" {
			writeError(w, r, http.StatusUnauthorized, "web clients cannot use the inference API")
			return
		}
		ctx := context.WithValue(r.Context(), ctxKey{}, client)
		if id, ok := adoptedRequestID(r, client.Harness); ok {
			ctx = useRequestID(ctx, w, id)
		}
		next.ServeHTTP(w, r.WithContext(context.WithValue(ctx, ctxKeyToken{}, token)))
	})
}

// apiKeys is the keys the request offers, in the order to try them: the Bearer token of "Authorization" (the scheme
// is case-insensitive, RFC 9110 section 11.1), then "x-api-key". A client that sends a stale Bearer next to a valid
// x-api-key is let in by the second. Empty values are left out.
func apiKeys(r *http.Request) []string {
	var keys []string
	if scheme, token, ok := strings.Cut(strings.TrimSpace(r.Header.Get("Authorization")), " "); ok && strings.EqualFold(scheme, "Bearer") {
		if token = strings.TrimSpace(token); token != "" {
			keys = append(keys, token)
		}
	}
	if token := strings.TrimSpace(r.Header.Get("x-api-key")); token != "" {
		keys = append(keys, token)
	}
	return keys
}

// tokenFrom returns the key auth accepted.
func tokenFrom(ctx context.Context) string {
	t, _ := ctx.Value(ctxKeyToken{}).(string)
	return t
}

// clientFrom returns the client auth attached.
func clientFrom(ctx context.Context) clients.Client {
	c, _ := ctx.Value(ctxKey{}).(clients.Client)
	return c
}

// modelEntry is one entry of the models list: a superset of OpenAI's Model object (id, object, created, owned_by)
// and Anthropic's ModelInfo (type, id, display_name, created_at). A Cookbook alias has no release date, so created is
// the Unix epoch, which Anthropic's reference allows for an unknown one.
type modelEntry struct {
	ID          string `json:"id"`
	Object      string `json:"object"`
	Created     int64  `json:"created"`
	OwnedBy     string `json:"owned_by"`
	Type        string `json:"type"`
	DisplayName string `json:"display_name"`
	CreatedAt   string `json:"created_at"`
}

// newModelEntry is the entry for a model id served by host.
func newModelEntry(id, host string) modelEntry {
	return modelEntry{ID: id, Object: "model", Created: 0, OwnedBy: host, Type: "model", DisplayName: id,
		CreatedAt: time.Unix(0, 0).UTC().Format(time.RFC3339)}
}

// modelOwners is fleet.ModelOwners for this Host and its Fleet.
func (s *Server) modelOwners() (map[string]string, error) {
	return fleet.ModelOwners(s.deps.Catalog.Current(), s.deps.Host.Name, s.deps.Host.Cards, fleet.PeersOf(s.deps.Fleet))
}

// models lists the models modelOwners finds, sorted, with owned_by naming the Host.
func (s *Server) models(w http.ResponseWriter, r *http.Request) {
	// Codex asks for its own catalog format with client_version; Vesta has no Codex catalog (Codex spec, decision 4),
	// and an empty one keeps Codex from logging a decode error.
	if r.URL.Query().Has("client_version") {
		httpjson.Write(w, http.StatusOK, map[string]any{"models": []any{}})
		return
	}
	owner, err := s.modelOwners()
	if err != nil {
		writeError(w, r, http.StatusInternalServerError, err.Error())
		return
	}
	data := make([]modelEntry, 0, len(owner))
	for _, name := range slices.Sorted(maps.Keys(owner)) {
		data = append(data, newModelEntry(name, owner[name]))
	}
	// The list has no pages, so has_more is false and first_id and last_id bound it (Anthropic's list fields).
	var first, last *string
	if len(data) > 0 {
		first, last = &data[0].ID, &data[len(data)-1].ID
	}
	httpjson.Write(w, http.StatusOK, map[string]any{"object": "list", "data": data, "has_more": false, "first_id": first, "last_id": last})
}

// model answers GET /v1/models/{id} with the entry the list holds for id, or 404 when the list has none.
func (s *Server) model(w http.ResponseWriter, r *http.Request) {
	owner, err := s.modelOwners()
	if err != nil {
		writeError(w, r, http.StatusInternalServerError, err.Error())
		return
	}
	id := r.PathValue("id")
	host, ok := owner[id]
	if !ok {
		writeUnknownModel(w, r, id)
		return
	}
	httpjson.Write(w, http.StatusOK, newModelEntry(id, host))
}

// measured gives a peer this Host's measured speed per recipe over the last 30 days, and whether this Host has the
// room for each recipe on its cards, for its Models view. Only peer clients may read it.
func (s *Server) measured(w http.ResponseWriter, r *http.Request) {
	if s.deps.Speeds == nil {
		writeError(w, r, http.StatusNotFound, "this Host does not keep telemetry")
		return
	}
	if clientFrom(r.Context()).Harness != "peer" {
		writeError(w, r, http.StatusForbidden, "only peer Hosts may read measured speeds")
		return
	}
	speeds, err := s.deps.Speeds.RecipeSpeeds(s.deps.Host.Name, time.Now().Add(-peerapi.MeasuredWindow))
	if err != nil {
		writeError(w, r, http.StatusInternalServerError, err.Error())
		return
	}
	reply := map[string]any{"host": s.deps.Host.Name, "recipes": speeds}
	if s.deps.Room != nil {
		rep := s.deps.Room()
		reply["room"], reply["installed"] = rep.Why, rep.Installed
	}
	httpjson.Write(w, http.StatusOK, reply)
}

// writeError sends msg as an error in the wire shape of the API the request used: Anthropic for /v1/messages,
// OpenAI otherwise.
func writeError(w http.ResponseWriter, r *http.Request, status int, msg string) {
	writeErrorDetail(w, r, status, msg, "", "")
}

// writeUnknownModel answers a model name no Host of the Fleet serves: 404 with OpenAI's code model_not_found.
func writeUnknownModel(w http.ResponseWriter, r *http.Request, model string) {
	writeErrorDetail(w, r, http.StatusNotFound, fmt.Sprintf("unknown model %q", model), "model_not_found", "")
}

// writeErrorDetail is writeError with the OpenAI error's code and param, each a string or, when empty, null.
// Anthropic's error has neither, but carries the request's id as request_id, which its SDKs print. A 409 here is a state waiting does not change (a held card, no room, a recipe not
// installed, a peer that does not hold the card), so it carries x-should-retry: false, which the OpenAI and Anthropic
// SDKs obey where they would retry a 409 by default (apierr).
func writeErrorDetail(w http.ResponseWriter, r *http.Request, status int, msg, code, param string) {
	if status == http.StatusConflict {
		w.Header().Set("x-should-retry", "false")
	}
	if strings.HasPrefix(r.URL.Path, "/v1/messages") {
		body := map[string]any{"type": "error",
			"error": map[string]string{"type": errorType(status, true), "message": msg}}
		if id := requestIDFrom(r.Context()); id != "" {
			body["request_id"] = id
		}
		httpjson.Write(w, status, body)
		return
	}
	httpjson.Write(w, status, map[string]any{"error": map[string]any{
		"message": msg, "type": errorType(status, false), "param": nilIfEmpty(param), "code": nilIfEmpty(code)}})
}

// nilIfEmpty is s, or nil (JSON null) when s is empty.
func nilIfEmpty(s string) any {
	if s == "" {
		return nil
	}
	return s
}

// errorType names an HTTP status in the vocabulary of the API that returns it. 409 is conflict_error, which Anthropic
// documents; OpenAI documents no type for it, and its SDKs choose by status.
func errorType(status int, anthropic bool) string {
	switch status {
	case http.StatusBadRequest, http.StatusMethodNotAllowed: // Anthropic: invalid_request_error covers other 4XX
		return "invalid_request_error"
	case http.StatusUnauthorized:
		return "authentication_error"
	case http.StatusForbidden:
		return "permission_error"
	case http.StatusNotFound:
		return "not_found_error"
	case http.StatusConflict:
		return "conflict_error"
	case http.StatusRequestEntityTooLarge:
		return "request_too_large"
	case http.StatusServiceUnavailable:
		if anthropic {
			return "overloaded_error"
		}
		return "service_unavailable_error"
	}
	if anthropic {
		return "api_error"
	}
	return "server_error"
}
