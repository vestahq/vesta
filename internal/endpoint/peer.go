package endpoint

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptrace"
	"strings"

	"github.com/vestahq/vesta/internal/clients"
	"github.com/vestahq/vesta/internal/dialect"
	"github.com/vestahq/vesta/internal/fleet"
	"github.com/vestahq/vesta/internal/peerapi"
	"github.com/vestahq/vesta/internal/telemetry"
)

// originHeader names, on a forwarded request, the client the forwarding Host received it from.
const originHeader = "X-Vesta-Origin"

// clientLabel is the client name telemetry records: "<peer client>/<origin>" for a request a peer forwarded with a
// valid origin, the client's own name otherwise.
func clientLabel(c clients.Client, r *http.Request) string {
	if o := r.Header.Get(originHeader); c.Harness == "peer" && clients.ValidName(o) {
		return c.Name + "/" + o
	}
	return c.Name
}

// forwardPeer relays the caller's raw body to peer p and streams the answer back. The serving Host applies the Dialect
// and records the telemetry, so neither happens here (spec decision 5) unless p took no request: q, which holds what
// the Host knows of it, is then recorded as a 503. A peer known to be down is not dialed; one that cannot be dialed
// is marked down, so the next request answers at once; a peer that connected and failed later is not.
func (s *Server) forwardPeer(w http.ResponseWriter, r *http.Request, p fleet.Peer, client clients.Client, raw []byte, q telemetry.Request) {
	if s.peers.Down(p.Name) {
		s.peerUnavailable(w, r, q, p, &peerapi.Error{Host: p.Name, Kind: peerapi.KindDown})
		return
	}
	up, err := s.peerRequest(r, p, client, raw, q, nil)
	if err != nil {
		s.peerUnavailable(w, r, q, p, err)
		return
	}
	res, err := s.peers.HTTP().Do(up)
	if err != nil {
		if r.Context().Err() != nil {
			return // the caller left; nobody reads an answer
		}
		pe := peerapi.DialError(r.Context(), p.Name, r.URL.Path, err)
		s.peers.MarkDownIfDial(p.Name, pe)
		s.peerUnavailable(w, r, q, p, pe)
		return
	}
	relayPeer(w, r, p, res)
}

// peerUnavailable records q as a 503 and answers it: p took no request, for the reason err gives.
func (s *Server) peerUnavailable(w http.ResponseWriter, r *http.Request, q telemetry.Request, p fleet.Peer, err error) {
	msg := err.Error()
	if _, ok := errors.AsType[*peerapi.Error](err); ok {
		msg = fmt.Sprintf("host %s is unreachable: %s", p.Name, peerapi.Reason(err))
	}
	q.Status = http.StatusServiceUnavailable
	q.Outcome = "error"
	s.record(q)
	w.Header().Set("Retry-After", "30")
	writeError(w, r, http.StatusServiceUnavailable, msg)
}

// forwardPool sends the request q of a Pool to the member c on peer p, the body naming the member's Alias so p serves it and
// never resolves the Pool again, with the Pool and reason for p's telemetry, and asking for the member only if it holds
// p's card when c.ifActive (ADR 0012). It reports whether p answered: false when p has no key here, did not take the
// request, answered 409 because the member no longer holds its card, or refused it before serving (notStartedHeader:
// no room, a held card, a Cookbook behind, a shutdown), so the caller goes on to the next candidate. A refusal comes
// back as well, to answer with when no other candidate takes the request. A p that could not be dialed is skipped as
// down for peerapi.DownFor: one already down is not dialed, so a request that lists the same member twice (ready, then
// to load) dials a dead Host once. With c.ahead, one that goes silent before it answers does not keep the request. A p older than the header answers its refusals to the caller, as before.
func (s *Server) forwardPool(w http.ResponseWriter, r *http.Request, c candidate, p fleet.Peer, client clients.Client,
	rb *reqBody, q telemetry.Request) (served bool, refusal *peerRefusal) {
	if s.peers.Down(p.Name) {
		return false, nil
	}
	out, err := rb.rewrite(c.target.Offer.Alias, dialect.Edit{})
	if err != nil {
		return false, nil
	}
	set := map[string]string{poolHeader: q.Pool, poolReasonHeader: c.reason}
	if c.ifActive {
		set[ifActiveHeader] = "1"
	}
	if c.inOrder {
		set[orderHeader] = "1"
	}
	if c.why != "" {
		set[poolWhyHeader] = c.why
	}
	up, err := s.peerRequest(r, p, client, out, q, set)
	if err != nil {
		return false, nil
	}
	if c.ahead {
		ctx, began, cancel := s.whileThere(r.Context(), p)
		defer cancel()
		up = up.WithContext(httptrace.WithClientTrace(ctx, &httptrace.ClientTrace{GotFirstResponseByte: began}))
	}
	res, err := s.peers.HTTP().Do(up)
	if err != nil {
		if r.Context().Err() != nil {
			return true, nil // the caller left; nobody reads an answer
		}
		s.peers.MarkDownIfDial(p.Name, peerapi.DialError(r.Context(), p.Name, r.URL.Path, err))
		return false, nil
	}
	if res.StatusCode == http.StatusConflict && res.Header.Get(notActiveHeader) != "" {
		res.Body.Close()
		return false, nil
	}
	if res.Header.Get(notStartedHeader) != "" {
		defer res.Body.Close()
		body, _ := io.ReadAll(io.LimitReader(res.Body, maxRefusalBody))
		return false, &peerRefusal{status: res.StatusCode, header: res.Header, body: body}
	}
	relayPeer(w, r, p, res)
	return true, nil
}

// maxRefusalBody bounds the body kept of a peer's refusal: an error message, never a stream.
const maxRefusalBody = 64 << 10

// peerRefusal is a peer's answer to a request it refused before serving, kept to answer the client with if no other
// member of the Pool takes the request.
type peerRefusal struct {
	status int
	header http.Header
	body   []byte
}

// write answers w as the peer did: its status and body, with the headers a client acts on.
func (f *peerRefusal) write(w http.ResponseWriter) {
	for _, k := range []string{"Content-Type", "Retry-After", "x-should-retry"} {
		if v := f.header.Get(k); v != "" {
			w.Header().Set(k, v)
		}
	}
	w.WriteHeader(f.status)
	_, _ = w.Write(f.body)
}

// notStarted marks the answer to a peer's request as a refusal before anything was served or loaded, so the Host that
// forwarded a Pool's request goes on to its next member. Anyone else's request gets no header.
func notStarted(w http.ResponseWriter, r *http.Request) {
	if clientFrom(r.Context()).Harness == "peer" {
		w.Header().Set(notStartedHeader, "1")
	}
}

// peerRequest builds the request that forwards r, with body, to peer p under this Host's key for p: the caller's
// headers less its credentials, hop headers and any Pool header (only this Host may send those), then the session and
// folder q was made in, then set. The caller's address goes in X-Forwarded-For for the peer's engine leg.
func (s *Server) peerRequest(r *http.Request, p fleet.Peer, client clients.Client, body []byte, q telemetry.Request, set map[string]string) (*http.Request, error) {
	token, ok := s.deps.Fleet.Token(p.Name)
	if !ok {
		return nil, fmt.Errorf("no key for host %s; run vesta host add again", p.Name)
	}
	up, err := http.NewRequestWithContext(r.Context(), r.Method, strings.TrimSuffix(p.URL, "/")+r.URL.Path, bytes.NewReader(body))
	if err != nil {
		return nil, fmt.Errorf("build peer request: %w", err)
	}
	up.Header = upstreamHeader(r, originHeader, poolHeader, poolReasonHeader, ifActiveHeader, orderHeader)
	up.Header.Set("Authorization", "Bearer "+token)
	up.Header.Set(originHeader, client.Name)
	setForwardedFor(up.Header, r, client)
	setBodyType(up.Header, r.URL.Path)
	setRequestID(up.Header, requestIDFrom(r.Context()))
	setSession(up.Header, q)
	for k, v := range set {
		up.Header.Set(k, v)
	}
	return up, nil
}

// relayPeer streams peer p's answer res back to the caller. When the stream breaks and the caller is still there, it
// aborts the caller's connection: a clean end would let the Harness take the truncated answer for a whole one.
func relayPeer(w http.ResponseWriter, r *http.Request, p fleet.Peer, res *http.Response) {
	defer res.Body.Close()
	copyResponseHeaders(w, res)
	if err := relay(w, res.Body, nil); err != nil && r.Context().Err() == nil {
		slog.Warn("endpoint: peer stream ended early", "host", p.Name, "request_id", requestIDFrom(r.Context()), "err", err)
		panic(http.ErrAbortHandler)
	}
}
