package endpoint

import (
	"bytes"
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"slices"
	"strings"
	"time"

	"github.com/vestahq/vesta/internal/apierr"
	"github.com/vestahq/vesta/internal/clients"
	"github.com/vestahq/vesta/internal/cookbook"
	"github.com/vestahq/vesta/internal/deploy"
	"github.com/vestahq/vesta/internal/dialect"
	"github.com/vestahq/vesta/internal/fit"
	"github.com/vestahq/vesta/internal/roles"
	"github.com/vestahq/vesta/internal/telemetry"
)

// maxBody bounds a request body in bytes by default. A larger body is 413; Server.bodyLimit holds the live value.
const maxBody = 64 << 20

// maxPrealloc bounds the buffer a request's declared Content-Length reserves before any body byte has arrived.
const maxPrealloc = 8 << 20

// byteSize writes a body limit as whole MiB when it is one, else as bytes.
func byteSize(n int64) string {
	if n > 0 && n%(1<<20) == 0 {
		return fmt.Sprintf("%d MiB", n>>20)
	}
	return fmt.Sprintf("%d bytes", n)
}

// applyFunc returns the changes a model's dialect makes to the request's members (the zero Edit keeps the request's
// own) and the applied level.
type applyFunc func(dialect.Dialect, map[string]any) (dialect.Edit, string, error)

// proxy returns the handler for one API route. apply, when non-nil, returns the changes the model's dialect makes to
// the request and the applied level; api labels the telemetry request.
func (s *Server) proxy(api string, apply applyFunc) http.HandlerFunc {
	return s.proxyFor(api, "", apply)
}

// proxyFor is proxy for a route that serves one Capability: want is cookbook.CapabilityImage or CapabilityTranscribe,
// or "" for the routes of chat and the models the Catalog cannot tell apart, which refuse a model that declares
// another. A transcription request is multipart/form-data, not JSON; its model is the form's "model" field.
func (s *Server) proxyFor(api, want string, apply applyFunc) http.HandlerFunc {
	multipart := want == cookbook.CapabilityTranscribe
	return func(w http.ResponseWriter, r *http.Request) {
		if s.stopping() {
			notStarted(w, r)
			w.Header().Set("Retry-After", "5")
			writeError(w, r, http.StatusServiceUnavailable, "endpoint is shutting down")
			return
		}
		started := time.Now()
		client := clientFrom(r.Context())

		rb, ok := s.readRequest(w, r, multipart)
		if !ok {
			return
		}

		model := rb.model
		if model == "" {
			writeErrorDetail(w, r, http.StatusBadRequest, "model is required", "", "model")
			return
		}
		cands, pool, step, seen, err := s.resolve(r.Context(), client, model, rb)
		if err != nil {
			s.writeResolveError(w, r, err, client, model)
			return
		}
		if err := checkCapability(cands, want, model); err != nil {
			writeError(w, r, http.StatusBadRequest, err.Error())
			return
		}
		label := clientLabel(client, r)
		q := telemetry.Request{At: started, Host: s.deps.Host.Name, RequestID: requestIDFrom(r.Context()), Client: label, API: api, Pool: pool}
		if seen != nil {
			q.Images, q.Held = &seen.images, &seen.held
		}
		if step != nil {
			q.PoolClass, q.PoolDropped = string(step.Class), stepDropped(step)
		}
		q.Session, q.Cwd = s.sessionOf(r, client)
		if p := cands[0].target.Peer; p != nil && pool == "" {
			s.forwardPeer(w, r, *p, client, rb.raw, q)
			return
		}
		if client.Harness == "peer" && pool == "" {
			if !s.peerPoolOK(w, r, &q, cands[0], model) {
				return
			}
			cands[0].inOrder = r.Header.Get(orderHeader) == "1"
		}
		h, done := s.acquireMember(w, r, cands, client, rb, pool, label, apply, &q)
		if done {
			return
		}
		defer h.release()
		if h.err != nil {
			s.refuse(w, r, q, h.err)
			return
		}

		out, err := rb.rewrite(h.st.Served, h.edit)
		if err != nil {
			writeError(w, r, http.StatusInternalServerError, "re-encode body: "+err.Error())
			return
		}
		q.Deployment = h.st.Name
		s.forward(w, r, client, h.st, q, out)
	}
}

// checkCapability refuses a request to a route that serves want for a model that serves something else: a chat or
// embeddings route for an image or transcription model, or an image or transcription route for any other. A Pool's
// members share one Capability (vesta cookbook check), so its first candidate speaks for all.
func checkCapability(cands []candidate, want, model string) error {
	have := cands[0].target.Offer.Capability()
	switch {
	case want == "" && (have == cookbook.CapabilityImage || have == cookbook.CapabilityTranscribe):
		return fmt.Errorf("%q serves %s, not this API: use %s", model, have, capabilityRoute[have])
	case want != "" && have != want:
		return fmt.Errorf("%q does not serve %s: this route is for %s models", model, want, want)
	}
	return nil
}

// capabilityRoute is the route a Capability is served on.
var capabilityRoute = map[string]string{
	cookbook.CapabilityImage:      "POST /v1/images/generations",
	cookbook.CapabilityTranscribe: "POST /v1/audio/transcriptions",
}

// readRequest reads the request body as a JSON object. It answers the error itself and reports false when the body is
// too big, unreadable or not an object.
func (s *Server) readRequest(w http.ResponseWriter, r *http.Request, multipart bool) (*reqBody, bool) {
	raw, err := s.readBody(w, r)
	if err != nil {
		var tooBig *http.MaxBytesError
		if errors.As(err, &tooBig) {
			writeError(w, r, http.StatusRequestEntityTooLarge, "request body over "+byteSize(s.bodyLimit))
			return nil, false
		}
		writeError(w, r, http.StatusBadRequest, "read body: "+err.Error())
		return nil, false
	}
	if multipart {
		rb, err := parseMultipart(raw, r.Header.Get("Content-Type"))
		if err != nil {
			writeError(w, r, http.StatusBadRequest, "body must be multipart/form-data: "+err.Error())
			return nil, false
		}
		return rb, true
	}
	rb, err := parseRequest(raw)
	if err != nil {
		writeError(w, r, http.StatusBadRequest, "body must be a JSON object")
		return nil, false
	}
	return rb, true
}

// writeResolveError answers a request whose model did not resolve with the status that error maps to.
func (s *Server) writeResolveError(w http.ResponseWriter, r *http.Request, err error, client clients.Client, model string) {
	if client.Harness == "peer" {
		w.Header().Set(notStartedHeader, "1") // resolving serves nothing
	}
	status, msg := s.resolveStatus(err, client, model)
	if status == http.StatusNotFound && msg == "" {
		writeUnknownModel(w, r, model)
		return
	}
	writeError(w, r, status, msg)
}

// resolveStatus is the status a request whose model did not resolve gets, with its text; the text is "" for the plain
// unknown model.
func (s *Server) resolveStatus(err error, client clients.Client, model string) (int, string) {
	switch {
	case errors.Is(err, cookbook.ErrAmbiguous), errors.Is(err, errNoVision):
		return http.StatusBadRequest, err.Error()
	case errors.Is(err, cookbook.ErrNoRecipe) && client.Harness == "peer":
		return http.StatusNotFound, fmt.Sprintf("%q is not served by %s (its Cookbook may be behind %s's)",
			model, s.deps.Host.Name, strings.TrimPrefix(client.Name, "peer-"))
	case errors.Is(err, cookbook.ErrNoRecipe):
		return http.StatusNotFound, ""
	case deploy.IsCardDown(err):
		return http.StatusServiceUnavailable, err.Error()
	}
	return http.StatusInternalServerError, err.Error()
}

// peerPoolOK fills q with what a peer forwarding a Pool's request says: which Pool and why. The peer may ask for the
// member only if it holds the card here, so that a stale answer of ours to its GET /ps never makes us switch (ADR
// 0012). It answers 409 and reports false when c's card is not the active one.
func (s *Server) peerPoolOK(w http.ResponseWriter, r *http.Request, q *telemetry.Request, c candidate, model string) bool {
	q.Pool, q.PoolReason, q.PoolWhy = r.Header.Get(poolHeader), r.Header.Get(poolReasonHeader), r.Header.Get(poolWhyHeader)
	if r.Header.Get(ifActiveHeader) == "1" {
		if !slices.ContainsFunc(s.deps.Manager.Loaded(), func(st deploy.Status) bool { return st.Recipe == c.target.Offer.Recipe.ID }) {
			w.Header().Set(notActiveHeader, "1")
			writeError(w, r, http.StatusConflict, fmt.Sprintf("%s does not hold %s's card", model, s.deps.Host.Name))
			return false
		}
	}
	return true
}

// held is the member a request got: its Deployment's status, the release of the hold on it, the changes its Dialect
// makes to the request and the error of its start.
type held struct {
	st      deploy.Status
	release func()
	edit    dialect.Edit
	err     error
}

// acquireMember walks cands in order for the one that serves the request. A peer's member takes the request when
// forwardPool does; a member here is applied to its Dialect and ensured, and a Pool moves on only from a member this
// Host cannot start, or, with the order Strategy, from one that fails for any reason while others are left. It reports
// done when it has answered the request itself.
func (s *Server) acquireMember(w http.ResponseWriter, r *http.Request, cands []candidate, client clients.Client,
	rb *reqBody, pool, label string, apply applyFunc, q *telemetry.Request) (h held, done bool) {
	h = held{release: func() {}}
	tried := false           // a member here was tried: h.err is its start's
	heldHere := false        // vesta free holds this Host's cards: no other member here can start either
	var refused *peerRefusal // the first answer a peer gave without serving, for when no member takes the request
	refusedInOrder := false  // refused is of a member the Pool's order asked for: a later member's says more
	passed := ""             // why the member the Pool's order asked for first did not start, for the record
	for _, c := range cands {
		if passed != "" {
			c.why = passed
			if c.reason == poolReady && c.target.Peer == nil && !loadedHere(s.deps.Manager.Loaded(), c.target) {
				c.reason = poolFirst // the start that failed took its card: it loads again
			}
		}
		if p := c.target.Peer; p != nil {
			served, refusal := s.forwardPool(w, r, c, *p, client, rb, *q)
			if served {
				return h, true
			}
			if refusal != nil && (refused == nil || refusedInOrder) {
				refused, refusedInOrder = refusal, c.inOrder
			}
			if c.inOrder {
				s.forgetSay(c.target)
				passed = cmp.Or(passed, memberName(c.target)+" did not start on "+p.Name)
			}
			continue
		}
		if heldHere {
			continue
		}
		if tried {
			h.release()
		}
		tried = true
		q.Recipe, q.Effort = c.target.Offer.Recipe.ID, ""
		if pool != "" {
			q.PoolReason, q.PoolWhy = c.reason, c.why
		}
		h.edit = dialect.Edit{}
		if apply != nil {
			edit, effort, err := apply(c.target.Offer.Dialect, rb.reads(dialect.Reads))
			if err != nil {
				writeError(w, r, http.StatusBadRequest, err.Error())
				return h, true
			}
			q.Effort, h.edit = effort, edit
		}
		id := c.target.Offer.Recipe.ID
		if h.err = s.contestedRefusal(id); h.err == nil {
			h.st, h.release, h.err = s.ensure(r.Context(), id, deploy.ClientCause(label), c.inOrder)
			s.noteContested(id, h.err)
		} else {
			h.st, h.release = deploy.Status{}, func() {}
		}
		// A model asked for by name, on a card other applications hold, goes to a peer that serves the same model;
		// a Pool has its members for that.
		if pool == "" && client.Harness != "peer" && deploy.IsCardContested(h.err) {
			for _, f := range s.contestedFallbacks(r.Context(), c.target.Offer, needsOf(rb.object()), h.err.Error()) {
				if served, _ := s.forwardPool(w, r, f, *f.target.Peer, client, rb, *q); served {
					h.release()
					return h, true
				}
			}
		}
		if c.inOrder && h.err != nil && r.Context().Err() == nil {
			heldHere = heldHere || errors.Is(h.err, deploy.ErrHeld)
			passed = cmp.Or(passed, oneLine(h.err.Error()))
			continue
		}
		// A Pool moves on only from a member this Host cannot start; waiting would not help either way. Held cards
		// stop every member here, so only the peers' remain.
		heldHere = errors.Is(h.err, deploy.ErrHeld)
		if h.err == nil || !(heldHere || errors.Is(h.err, deploy.ErrNoRoom) || errors.Is(h.err, fit.ErrNotInstalled) ||
			deploy.IsCardDown(h.err)) {
			break
		}
	}
	if !tried {
		// Nothing took the request: a peer's refusal tells the client why (that peer recorded it), else the Fleet had
		// no Host for it.
		if refused != nil {
			refused.write(w)
			return h, true
		}
		q.Status, q.Outcome = http.StatusServiceUnavailable, "error"
		s.record(*q)
		w.Header().Set("Retry-After", "30")
		writeError(w, r, http.StatusServiceUnavailable, fmt.Sprintf("no Host of the Fleet took pool %q", pool))
		return h, true
	}
	return h, false
}

// refuse records a request whose member did not start and answers it with the status that err maps to.
func (s *Server) refuse(w http.ResponseWriter, r *http.Request, q telemetry.Request, err error) {
	status, retry := http.StatusServiceUnavailable, "5"
	if code, ra, ok := apierr.Status(err); ok {
		status, retry = code, ra
	}
	q.Status = status
	q.Outcome = outcome(status, err, r.Context())
	s.record(q)
	notStarted(w, r)
	if retry != "" {
		w.Header().Set("Retry-After", retry)
	}
	writeError(w, r, status, err.Error())
}

// ensure starts or finds the Deployment for name and holds it until release, so no switch cuts off the request it
// serves. Shutdown cancels the wait. The upstream request keeps only the request context, so a stream already
// running still finishes. inOrder starts it as a Pool's order does (AcquireInOrder).
func (s *Server) ensure(ctx context.Context, name string, cause deploy.Cause, inOrder bool) (deploy.Status, func(), error) {
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	done := make(chan struct{})
	defer close(done)
	go func() {
		select {
		case <-s.deps.Stopping:
			cancel()
		case <-done:
		}
	}()
	if inOrder {
		return s.deps.Manager.AcquireInOrder(ctx, name, cause)
	}
	return s.deps.Manager.Acquire(ctx, name, cause)
}

// stopping reports whether shutdown has begun.
func (s *Server) stopping() bool {
	select {
	case <-s.deps.Stopping:
		return true
	default:
		return false
	}
}

// readBody reads the request body under the body limit and the body deadline. The deadline is cleared only after a
// full read, so a timed-out read leaves the connection bounded while the server closes it.
func (s *Server) readBody(w http.ResponseWriter, r *http.Request) ([]byte, error) {
	rc := http.NewResponseController(w)
	_ = rc.SetReadDeadline(time.Now().Add(s.bodyTimeout))
	// A declared length sizes the buffer once, so a large body is not copied again at every growth of io.ReadAll's.
	// The size is capped: the length is a claim, not yet bytes.
	var buf bytes.Buffer
	if n := r.ContentLength; n > 0 {
		buf.Grow(int(min(n, s.bodyLimit, maxPrealloc)) + bytes.MinRead)
	}
	if _, err := buf.ReadFrom(http.MaxBytesReader(w, r.Body, s.bodyLimit)); err != nil {
		return nil, err
	}
	_ = rc.SetReadDeadline(time.Time{})
	return buf.Bytes(), nil
}

// forward sends body to the Deployment and streams the response back, recording one telemetry Request. The engine
// sees the caller's address in X-Forwarded-For, so it does not mistake this loopback call for a local one.
func (s *Server) forward(w http.ResponseWriter, r *http.Request, client clients.Client, st deploy.Status, q telemetry.Request, body []byte) {
	up, err := http.NewRequestWithContext(r.Context(), r.Method, st.URL+r.URL.Path, bytes.NewReader(body))
	if err != nil {
		q.Status = http.StatusInternalServerError
		q.Outcome = "error"
		s.record(q)
		writeError(w, r, http.StatusInternalServerError, "build upstream request: "+err.Error())
		return
	}
	up.Header = upstreamHeader(r)
	setBodyType(up.Header, r.URL.Path)
	setRequestID(up.Header, q.RequestID)
	if st.Key != "" {
		up.Header.Set("Authorization", "Bearer "+st.Key)
	}
	setForwardedFor(up.Header, r, client)
	defer s.deps.Live.Begin(telemetry.InFlight{At: q.At, Client: q.Client, Deployment: q.Deployment, Session: q.Session, Cwd: q.Cwd})()

	sent := time.Now() // TTFT is measured from the engine call, not from the handler start
	res, err := s.upstream.Do(up)
	if err != nil {
		q.Status = http.StatusBadGateway
		q.Outcome = outcome(0, err, r.Context())
		s.record(q)
		writeError(w, r, http.StatusBadGateway, "engine unreachable: "+err.Error())
		return
	}
	defer res.Body.Close()

	if q.Effort != "" {
		w.Header().Set("X-Vesta-Effort", q.Effort)
	}
	copyResponseHeaders(w, res)

	t := newTally(sent, q.API, res.Header.Get("Content-Type"))
	copyErr := relay(w, res.Body, t.observe)
	t.finish()
	t.fill(&q)
	q.Status = res.StatusCode
	q.Outcome = outcome(res.StatusCode, copyErr, r.Context())
	if q.Outcome == "ok" && t.failed {
		q.Outcome = "error"
	}
	s.record(q)
	if copyErr != nil && r.Context().Err() == nil {
		// The engine cut the stream: a clean end would let the Harness take the truncated answer for a whole one.
		// Aborting after the record, so the request is in telemetry.
		slog.Warn("endpoint: engine stream ended early", "deployment", q.Deployment, "request_id", q.RequestID, "err", copyErr)
		panic(http.ErrAbortHandler)
	}
}

// relay streams src to w and flushes after every write, so tokens reach the caller as the engine makes them. observe,
// when not nil, sees every chunk before it is written.
func relay(w http.ResponseWriter, src io.Reader, observe func([]byte)) error {
	ctl := http.NewResponseController(w)
	buf := make([]byte, 32<<10)
	for {
		n, rerr := src.Read(buf)
		if n > 0 {
			if observe != nil {
				observe(buf[:n])
			}
			if _, werr := w.Write(buf[:n]); werr != nil {
				return werr
			}
			_ = ctl.Flush()
		}
		if rerr == io.EOF {
			return nil
		}
		if rerr != nil {
			return rerr
		}
	}
}

// outcome classifies a finished call: cancelled when the client context is done, error for a failed copy or a status
// of 400 or more, otherwise ok.
func outcome(status int, copyErr error, ctx context.Context) string {
	switch {
	case copyErr != nil && ctx.Err() != nil:
		return "cancelled"
	case copyErr != nil:
		return "error"
	case status >= 400:
		return "error"
	case ctx.Err() != nil:
		return "cancelled"
	}
	return "ok"
}

// record writes q to the store and fills its duration. A store failure is logged; the client already has its answer.
func (s *Server) record(q telemetry.Request) {
	q.DurationMS = time.Since(q.At).Milliseconds()
	// Only a request that reached an engine ran on the card; one refused before it never did.
	q.Shared = q.Deployment != "" && s.deps.Manager.SharedDuring(q.At, time.Now())
	if err := s.deps.Store.AddRequest(q); err != nil {
		slog.Error("endpoint: record request", "err", err)
	}
}

// decodeObject parses a JSON object, keeping numbers exact.
func decodeObject(raw []byte) (map[string]any, error) {
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.UseNumber()
	var body map[string]any
	if err := dec.Decode(&body); err != nil {
		return nil, err
	}
	if body == nil {
		return nil, errors.New("not an object")
	}
	return body, nil
}

// callerIP is the address of the party that sent r to the engine: the connection's peer, or for an authenticated peer
// Host the address it forwarded in X-Forwarded-For when that is a single valid IP. Any other caller's header is
// never believed.
func callerIP(r *http.Request, c clients.Client) string {
	if c.Harness == "peer" {
		if ip := net.ParseIP(strings.TrimSpace(r.Header.Get("X-Forwarded-For"))); ip != nil {
			return ip.String()
		}
	}
	host, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil {
		return r.RemoteAddr
	}
	return host
}

// setForwardedFor makes X-Forwarded-For on h the caller's address alone, replacing what the caller sent, and drops
// the other headers that name a client address.
func setForwardedFor(h http.Header, r *http.Request, c clients.Client) {
	h.Del("Forwarded")
	h.Del("X-Real-Ip")
	h.Set("X-Forwarded-For", callerIP(r, c))
}

// hopHeaders are never forwarded in either direction (RFC 9110 §7.6.1). Expect goes too: vesta has already
// answered it.
var hopHeaders = []string{"Connection", "Keep-Alive", "Proxy-Authorization", "Proxy-Connection", "Te", "Trailer",
	"Transfer-Encoding", "Upgrade", "Expect"}

// upstreamHeader copies r's headers for a request to an engine or peer, less the hop-by-hop headers, the caller's
// credentials, the body length and encoding (both are set again by the transport), the session headers of a peer (an
// engine has no use for a folder, and only this Host tells a peer one), and any header in drop.
func upstreamHeader(r *http.Request, drop ...string) http.Header {
	h := r.Header.Clone()
	stripHop(h)
	for _, name := range []string{"Authorization", "x-api-key", "Content-Length", "Accept-Encoding", sessionHeader, cwdHeader} {
		h.Del(name)
	}
	for _, name := range drop {
		h.Del(name)
	}
	return h
}

// stripHop removes the hop-by-hop headers from h, including any that its Connection header names.
func stripHop(h http.Header) {
	for _, v := range h.Values("Connection") {
		for _, name := range strings.Split(v, ",") {
			h.Del(strings.TrimSpace(name))
		}
	}
	for _, name := range hopHeaders {
		h.Del(name)
	}
}

// copyResponseHeaders copies res's headers to w, less the hop-by-hop ones, and writes its status. The request id on w
// stays: an id res carries that differs (the engine's own) is kept as X-Engine-Request-Id.
func copyResponseHeaders(w http.ResponseWriter, res *http.Response) {
	stripHop(res.Header)
	h := w.Header()
	engine := res.Header.Get(requestIDHeader)
	if engine == "" {
		engine = res.Header.Get(anthropicIDHeader)
	}
	res.Header.Del(requestIDHeader)
	res.Header.Del(anthropicIDHeader)
	for k, v := range res.Header {
		h[k] = v
	}
	if engine != "" && engine != h.Get(requestIDHeader) && h.Get(engineRequestIDHeader) == "" {
		h.Set(engineRequestIDHeader, engine)
	}
	w.WriteHeader(res.StatusCode)
}

// stepDropped writes what the step Strategy dropped for a Request record: the members, "?" before them when the Pool
// only records what it would drop, and "none-fit" when it would have dropped every member and kept them all.
func stepDropped(d *roles.StepDecision) string {
	out := strings.Join(d.Dropped, ",")
	if d.NoneFit {
		out = "none-fit"
	}
	if d.Shadow && out != "" {
		out = "?" + out
	}
	return out
}
