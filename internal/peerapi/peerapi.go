// Package peerapi is how this Host calls another Host's endpoint: the paths a peer serves under /v1/vesta, one HTTP
// client whose dialing times out, and one GET that sends this Host's key, bounds the wait and says why a call failed.
// It also remembers a peer that did not answer, so the next Fleet-wide read does not wait on it again.
package peerapi

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net"
	"net/http"
	"net/http/httptrace"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"time"

	"github.com/vestahq/vesta/internal/fleet"
)

// The paths a peer's endpoint serves for other Hosts.
const (
	Base = "/v1/vesta"
	// Hello answers who the Host is: Hello.
	Hello = Base + "/hello"
	// Measured answers the Host's measured speeds and room verdicts.
	Measured = Base + "/measured"
	// Choose, Report and Session are the Harness extension's calls.
	Choose  = Base + "/choose"
	Report  = Base + "/report"
	Session = Base + "/session"
	// Weights is where a Host that sets serve_weights serves the verified files of its store: Weights/<org>/<repo>@<revision>/<path>.
	Weights = Base + "/weights"
	// ControlPrefix is where the endpoint serves the web UI's control routes to another Host (Host switcher spec).
	ControlPrefix = Base + "/control"
)

// MeasuredWindow is how far back a Host's measured speeds go: what Measured answers and what the Host's own Models
// view reads for itself.
const MeasuredWindow = 30 * 24 * time.Hour

const (
	// DialTimeout bounds connecting to a peer. A request has no deadline of its own: a cold start there may take
	// minutes. A read says how long it waits.
	DialTimeout = 5 * time.Second
	// DownFor is how long GetUnlessDown, and MarkDown, skip a peer that did not answer.
	DownFor = 30 * time.Second
)

// HelloReply is the body of GET Hello. An older vesta has no such route and answers 404.
type HelloReply struct {
	Host    string `json:"host"`
	Version string `json:"version"`
	Control bool   `json:"control"` // serves ControlPrefix routes; a vesta without them is too old for the web UI
	// Cards are the Host's cards now, so a Host that was fitted with another card shows in its peers' Fleet. An older
	// vesta leaves it out and its peers keep the cards they were told when it joined.
	Cards []string `json:"cards,omitempty"`
	// GPULost and GPUUnusable are what the Host's cards cannot do now (GET /status's gpu_lost and gpu_unusable), so
	// host ls says why a Host that answers cannot load a model. An older vesta leaves them out.
	GPULost     []string `json:"gpu_lost,omitempty"`
	GPUUnusable string   `json:"gpu_unusable,omitempty"`
}

// Kind is why a call to a peer failed.
type Kind int

const (
	KindNoKey       Kind = iota // this Host has no key for the peer
	KindBadKey                  // the peer answered 401 or 403
	KindOutdated                // the peer answered 404: an older vesta without the route
	KindTimeout                 // no answer in time
	KindRefused                 // nothing listens at the address
	KindUnreachable             // no route, no name, or the connection broke
	KindStatus                  // any other HTTP status
	KindBadReply                // an answer that is not the JSON expected
	KindDown                    // not asked: it failed less than DownFor ago
	KindCanceled                // the caller's context ended
)

// Error is a failed call to a peer.
type Error struct {
	Host   string
	Path   string // the route asked, without its query
	Kind   Kind
	Status string // KindStatus: the HTTP status line
	Err    error  // the cause, when there is one
	// Dial is set when the failure was in connecting (refused, no route, no name, dial timeout): the peer took no
	// request. A call that was sent and then timed out, broke or got a bad answer is not one.
	Dial bool
}

func (e *Error) Error() string {
	s := "host " + e.Host + ": GET " + e.Path + ": " + e.Reason()
	if e.Err != nil && e.Kind != KindTimeout && e.Kind != KindRefused {
		s += ": " + e.Err.Error()
	}
	return s
}

func (e *Error) Unwrap() error { return e.Err }

// Reason is the short cause for a table: "timeout", "refused", "bad key".
func (e *Error) Reason() string {
	switch e.Kind {
	case KindNoKey:
		return "no key"
	case KindBadKey:
		return "bad key"
	case KindOutdated:
		return "older vesta"
	case KindTimeout:
		return "timeout"
	case KindRefused:
		return "refused"
	case KindUnreachable:
		return "unreachable"
	case KindStatus:
		return e.Status
	case KindBadReply:
		return "bad reply"
	case KindDown:
		return "down, not asked again yet"
	default:
		return "canceled"
	}
}

// Bucket is what a reader does about a failed call: the peer is down, it needs updating, or its key needs fixing.
type Bucket string

const (
	BucketUnreachable Bucket = "unreachable" // did not answer
	BucketOutdated    Bucket = "outdated"    // answers, but has no such route: an older vesta
	BucketRefused     Bucket = "refused"     // refused this Host's key, or this Host has none for it
)

// Classify is the one reading of a failed call to a peer: its Bucket and the sentence every surface says for it (the
// forwarded call's 502, the web UI's Host switcher, vesta host ls), which names the peer and what to do. An err that is
// not an *Error is a peer that did not answer.
func Classify(err error) (Bucket, string) {
	pe, ok := errors.AsType[*Error](err)
	if !ok {
		return BucketUnreachable, "did not answer: " + err.Error()
	}
	switch pe.Kind {
	case KindNoKey:
		return BucketRefused, "no key for " + pe.Host + "; run vesta host add again"
	case KindBadKey:
		return BucketRefused, pe.Host + " refused this Host's key; run vesta host add again"
	case KindOutdated:
		return BucketOutdated, pe.Host + " runs an older vesta without this route; update it"
	}
	why := pe.Reason()
	if pe.Err != nil {
		why = pe.Err.Error()
	}
	return BucketUnreachable, pe.Host + " did not answer: " + why
}

// Reason is err's short cause when it is an *Error, and its text otherwise.
func Reason(err error) string {
	if pe, ok := errors.AsType[*Error](err); ok {
		return pe.Reason()
	}
	return err.Error()
}

// Client calls peers. The zero value and a nil *Client work: they use one shared transport and remember nothing about
// down peers. Use New for a Client that remembers (GetUnlessDown).
type Client struct {
	hc *http.Client

	mu   sync.Mutex
	down map[string]time.Time // peer name -> until when GetUnlessDown does not ask it
	now  func() time.Time
}

// New returns a Client with its own transport and an empty memory of down peers.
func New() *Client {
	return &Client{hc: newHTTP(), down: map[string]time.Time{}, now: time.Now}
}

func newHTTP() *http.Client {
	tr := http.DefaultTransport.(*http.Transport).Clone()
	tr.DialContext = (&net.Dialer{Timeout: DialTimeout, KeepAlive: 30 * time.Second}).DialContext
	return &http.Client{Transport: tr}
}

var (
	sharedOnce sync.Once
	shared     *http.Client
)

// HTTP is the client to send a request to a peer with no deadline of its own (a forwarded call, a stream): dialing
// times out, the request does not.
func (c *Client) HTTP() *http.Client {
	if c == nil || c.hc == nil {
		sharedOnce.Do(func() { shared = newHTTP() })
		return shared
	}
	return c.hc
}

// Get decodes the JSON that peer p answers GET path (the whole path, such as Hello) into v, sending the key token
// gives for p and waiting at most timeout. It returns an *Error saying why when it cannot.
func (c *Client) Get(ctx context.Context, p fleet.Peer, token func(name string) (string, bool), path string, timeout time.Duration, v any) error {
	return c.call(ctx, p, token, http.MethodGet, path, nil, timeout, v)
}

// PostJSON is Get for a POST of body, which it encodes as JSON: it decodes the JSON the peer answers into v. Like Get
// it neither remembers a peer as down nor skips one that is.
func (c *Client) PostJSON(ctx context.Context, p fleet.Peer, token func(name string) (string, bool), path string, body any, timeout time.Duration, v any) error {
	b, err := json.Marshal(body)
	if err != nil {
		return &Error{Host: p.Name, Path: path, Kind: KindBadReply, Err: err}
	}
	return c.call(ctx, p, token, http.MethodPost, path, b, timeout, v)
}

func (c *Client) call(ctx context.Context, p fleet.Peer, token func(name string) (string, bool), method, path string, body []byte, timeout time.Duration, v any) error {
	route, _, _ := strings.Cut(path, "?")
	fail := func(k Kind, err error) error { return &Error{Host: p.Name, Path: route, Kind: k, Err: err} }
	key, ok := token(p.Name)
	if !ok {
		return fail(KindNoKey, nil)
	}
	callerCtx := ctx
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, method, strings.TrimSuffix(p.URL, "/")+path, bytes.NewReader(body))
	if err != nil {
		return fail(KindUnreachable, err)
	}
	req.Header.Set("Authorization", "Bearer "+key)
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	// A timeout shorter than DialTimeout ends an unanswered dial with a bare context error, not a *net.OpError: only
	// a connection that was never obtained says the peer took no request.
	var connected atomic.Bool
	req = req.WithContext(httptrace.WithClientTrace(ctx, &httptrace.ClientTrace{
		GotConn: func(httptrace.GotConnInfo) { connected.Store(true) },
	}))
	res, err := c.HTTP().Do(req)
	if err != nil {
		pe := DialError(callerCtx, p.Name, route, err)
		if !connected.Load() && callerCtx.Err() == nil {
			pe.Dial = true
		}
		return pe
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusOK {
		return statusError(p.Name, route, res)
	}
	if err := json.NewDecoder(res.Body).Decode(v); err != nil {
		if callerCtx.Err() == nil && (errors.Is(err, context.DeadlineExceeded) || isTimeout(err)) {
			return fail(KindTimeout, err) // the body stalled
		}
		return fail(KindBadReply, err)
	}
	return nil
}

// Open sends GET path to peer p with header and returns the answer when it is a 200 or 206, for the caller to read and
// close; the request has no deadline but ctx's. Any other answer or failure is an *Error, and a peer that could not be
// dialed is marked down. A 404 is KindOutdated: the peer has no such route or no such file.
func (c *Client) Open(ctx context.Context, p fleet.Peer, token func(name string) (string, bool), path string, header http.Header) (*http.Response, error) {
	if c.Down(p.Name) {
		return nil, &Error{Host: p.Name, Path: path, Kind: KindDown}
	}
	key, ok := token(p.Name)
	if !ok {
		return nil, &Error{Host: p.Name, Path: path, Kind: KindNoKey}
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, strings.TrimSuffix(p.URL, "/")+path, nil)
	if err != nil {
		return nil, &Error{Host: p.Name, Path: path, Kind: KindUnreachable, Err: err}
	}
	for k, v := range header {
		req.Header[k] = v
	}
	req.Header.Set("Authorization", "Bearer "+key)
	res, err := c.HTTP().Do(req)
	if err != nil {
		pe := DialError(ctx, p.Name, path, err)
		c.MarkDownIfDial(p.Name, pe)
		return nil, pe
	}
	switch res.StatusCode {
	case http.StatusOK, http.StatusPartialContent:
		return res, nil
	}
	res.Body.Close()
	return nil, statusError(p.Name, path, res)
}

// statusError is the *Error for an answer from peer host on route that is not a success: a refused key, a missing
// route or file (KindOutdated), or any other status.
func statusError(host, route string, res *http.Response) *Error {
	switch res.StatusCode {
	case http.StatusUnauthorized, http.StatusForbidden:
		return &Error{Host: host, Path: route, Kind: KindBadKey}
	case http.StatusNotFound:
		return &Error{Host: host, Path: route, Kind: KindOutdated}
	}
	return &Error{Host: host, Path: route, Kind: KindStatus, Status: res.Status}
}

func isTimeout(err error) bool {
	ne, ok := errors.AsType[net.Error](err)
	return ok && ne.Timeout()
}

// DialError is the *Error for err, what HTTP().Do returned for a call to peer host on route: canceled when ctx, the
// caller's context, has ended, otherwise a timeout, a refusal or unreachable. Its Dial says whether the failure was in
// connecting.
func DialError(ctx context.Context, host, route string, err error) *Error {
	op, isOp := errors.AsType[*net.OpError](err)
	dial := isOp && op.Op == "dial" && ctx.Err() == nil
	k := KindUnreachable
	switch {
	case ctx.Err() != nil:
		k = KindCanceled
	case errors.Is(err, context.DeadlineExceeded) || isTimeout(err):
		k = KindTimeout
	case errors.Is(err, syscall.ECONNREFUSED):
		k = KindRefused
	}
	return &Error{Host: host, Path: route, Kind: k, Err: err, Dial: dial}
}

// GetUnlessDown is Get for reads that go to the whole Fleet: a peer that could not be dialed is not asked again for
// DownFor (KindDown at once). Only a failure to connect (refused, unreachable, dial timeout) marks a peer down: one
// that connected and was slow, answered 5xx, a refused key, a missing route or a bad reply is up, and its
// other routes (a chat completion) may work.
func (c *Client) GetUnlessDown(ctx context.Context, p fleet.Peer, token func(name string) (string, bool), path string, timeout time.Duration, v any) error {
	if c.Down(p.Name) {
		route, _, _ := strings.Cut(path, "?")
		return &Error{Host: p.Name, Path: route, Kind: KindDown}
	}
	err := c.Get(ctx, p, token, path, timeout, v)
	c.MarkDownIfDial(p.Name, err)
	return err
}

// MarkDownIfDial starts skipping peer name when err says it could not be dialed (Error.Dial), and does nothing for any
// other error: a peer that took the connection is not down.
func (c *Client) MarkDownIfDial(name string, err error) {
	if pe, ok := errors.AsType[*Error](err); ok && pe.Dial {
		c.MarkDown(name)
	}
}

// Down reports whether peer name is being skipped.
func (c *Client) Down(name string) bool {
	if c == nil || c.down == nil {
		return false
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	until, ok := c.down[name]
	if ok && !c.now().Before(until) {
		delete(c.down, name)
		return false
	}
	return ok
}

// MarkDown starts skipping peer name for DownFor.
func (c *Client) MarkDown(name string) {
	if c == nil || c.down == nil {
		return
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	c.down[name] = c.now().Add(DownFor)
}
