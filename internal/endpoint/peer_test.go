package endpoint

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/vestahq/vesta/internal/cookbook"
	"github.com/vestahq/vesta/internal/cookbook/cookbooktest"
	"github.com/vestahq/vesta/internal/fleet"
)

type fakeFleet struct {
	peers  []fleet.Peer
	tokens map[string]string
}

func (f fakeFleet) Peers() []fleet.Peer { return f.peers }

func (f fakeFleet) Token(name string) (string, bool) {
	t, ok := f.tokens[name]
	return t, ok
}

// cubeFleet has one peer, vicuna at url, holding "other-card": the card of testCatalog's "elsewhere" alias.
func cubeFleet(url string, withToken bool) fakeFleet {
	f := fakeFleet{
		peers:  []fleet.Peer{{Name: "vicuna", URL: url, Cards: []string{"other-card"}}},
		tokens: map[string]string{},
	}
	if withToken {
		f.tokens["vicuna"] = "peer-token"
	}
	return f
}

// peerReq is what vicuna's endpoint received.
type peerReq struct {
	auth, apiKey, origin, path, body, forwardedFor, session, cwd string
}

// peerEndpoint stands in for vicuna's endpoint: it sends what it received on the channel, then calls reply.
func peerEndpoint(t *testing.T, reply func(w http.ResponseWriter)) (*httptest.Server, <-chan peerReq) {
	t.Helper()
	got := make(chan peerReq, 8)
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/v1/vesta/control/status" { // the lost-card check before an Alias is forwarded
			_, _ = io.WriteString(w, `{"gpu_lost":[]}`)
			return
		}
		b, _ := io.ReadAll(r.Body)
		got <- peerReq{
			auth:         r.Header.Get("Authorization"),
			apiKey:       r.Header.Get("x-api-key"),
			origin:       r.Header.Get(originHeader),
			forwardedFor: r.Header.Get("X-Forwarded-For"),
			path:         r.URL.Path,
			body:         string(b),
			session:      r.Header.Get(sessionHeader),
			cwd:          r.Header.Get(cwdHeader),
		}
		reply(w)
	}))
	t.Cleanup(ts.Close)
	return ts, got
}

func TestPeerModelIsRelayedUnchangedWithThePeerKey(t *testing.T) {
	ts, got := peerEndpoint(t, func(w http.ResponseWriter) {
		w.Header().Set("Content-Type", "application/json")
		w.Header().Set("X-Vesta-Effort", "low")
		_, _ = io.WriteString(w, `{"choices":[]}`)
	})
	h := newHarnessWith("http://unused", cubeFleet(ts.URL, true))
	body := `{"model":"elsewhere","reasoning_effort":"minimal","messages":[]}`
	req := httptest.NewRequest(http.MethodPost, "/v1/chat/completions", strings.NewReader(body))
	req.Header.Set("x-api-key", "key-omp")
	rr := httptest.NewRecorder()
	h.srv.Handler().ServeHTTP(rr, req)

	if rr.Code != http.StatusOK || rr.Body.String() != `{"choices":[]}` {
		t.Fatalf("code %d body %s", rr.Code, rr.Body)
	}
	if rr.Header().Get("X-Vesta-Effort") != "low" {
		t.Fatalf("X-Vesta-Effort = %q, want the serving Host's low", rr.Header().Get("X-Vesta-Effort"))
	}
	p := <-got
	if p.auth != "Bearer peer-token" || p.apiKey != "" || p.origin != "omp" || p.path != "/v1/chat/completions" {
		t.Fatalf("peer saw %+v", p)
	}
	if p.body != body {
		t.Fatalf("peer saw body %s, want the caller's unchanged (no Dialect here)", p.body)
	}
	if len(h.mgr.calls) != 0 || len(h.rec.reqs) != 0 {
		t.Fatalf("forwarding Host ensured %v and recorded %d requests, want neither", h.mgr.calls, len(h.rec.reqs))
	}
}

func TestPeerStreamArrivesWholeAndInOrder(t *testing.T) {
	events := []string{"data: {\"n\":1}\n\n", "data: {\"n\":2}\n\n", "data: [DONE]\n\n"}
	ts, _ := peerEndpoint(t, func(w http.ResponseWriter) {
		w.Header().Set("Content-Type", "text/event-stream")
		for _, e := range events {
			_, _ = io.WriteString(w, e)
			w.(http.Flusher).Flush()
		}
	})
	h := newHarnessWith("http://unused", cubeFleet(ts.URL, true))
	rr := h.do(http.MethodPost, "/v1/chat/completions", "Bearer key-omp", `{"model":"elsewhere","stream":true,"messages":[]}`)
	if rr.Code != http.StatusOK || rr.Body.String() != strings.Join(events, "") {
		t.Fatalf("code %d body %q", rr.Code, rr.Body)
	}
}

func TestUnreachablePeerIs503NamingTheHost(t *testing.T) {
	ts := httptest.NewServer(http.NotFoundHandler())
	url := ts.URL
	ts.Close() // nothing listens there any more
	h := newHarnessWith("http://unused", cubeFleet(url, true))
	rr := h.do(http.MethodPost, "/v1/chat/completions", "Bearer key-omp", `{"model":"elsewhere","messages":[]}`)
	if rr.Code != http.StatusServiceUnavailable || rr.Header().Get("Retry-After") != "30" ||
		!strings.Contains(rr.Body.String(), "host vicuna is unreachable") {
		t.Fatalf("code %d retry %q body %s", rr.Code, rr.Header().Get("Retry-After"), rr.Body)
	}
}

func TestPeerWithoutTokenIs503(t *testing.T) {
	h := newHarnessWith("http://unused", cubeFleet("http://127.0.0.1:1", false))
	rr := h.do(http.MethodPost, "/v1/chat/completions", "Bearer key-omp", `{"model":"elsewhere","messages":[]}`)
	if rr.Code != http.StatusServiceUnavailable || !strings.Contains(rr.Body.String(), "no key for host vicuna") {
		t.Fatalf("code %d body %s", rr.Code, rr.Body)
	}
}

func TestPeerCallerIsNeverForwardedAgain(t *testing.T) {
	ts, got := peerEndpoint(t, func(w http.ResponseWriter) {})
	h := newHarnessWith("http://unused", cubeFleet(ts.URL, true))
	rr := h.do(http.MethodPost, "/v1/chat/completions", "Bearer key-peer", `{"model":"elsewhere","messages":[]}`)
	if rr.Code != http.StatusNotFound ||
		!strings.Contains(rr.Body.String(), "is not served by gpu-a (its Cookbook may be behind vicuna's)") {
		t.Fatalf("code %d body %s", rr.Code, rr.Body)
	}
	if len(got) != 0 {
		t.Fatal("a peer's request was forwarded again")
	}
}

func TestPeerCallerIsRecordedWithItsOrigin(t *testing.T) {
	var seen map[string]any
	ts := upstreamEngine(t, oaiReply, &seen)
	h := newHarnessWith(ts.URL, nil)
	req := httptest.NewRequest(http.MethodPost, "/v1/chat/completions", strings.NewReader(`{"model":"inkling","messages":[]}`))
	req.Header.Set("Authorization", "Bearer key-peer")
	req.Header.Set(originHeader, "omp")
	rr := httptest.NewRecorder()
	h.srv.Handler().ServeHTTP(rr, req)
	if rr.Code != http.StatusOK {
		t.Fatalf("code %d body %s", rr.Code, rr.Body)
	}
	if h.rec.reqs[0].Client != "peer-vicuna/omp" || h.mgr.calls[0] != idBasalt+" client:peer-vicuna/omp" {
		t.Fatalf("client %q, ensure %q", h.rec.reqs[0].Client, h.mgr.calls[0])
	}
}

func TestOriginHeaderIsIgnoredForOtherClients(t *testing.T) {
	var seen map[string]any
	ts := upstreamEngine(t, oaiReply, &seen)
	h := newHarnessWith(ts.URL, nil)
	req := httptest.NewRequest(http.MethodPost, "/v1/chat/completions", strings.NewReader(`{"model":"inkling","messages":[]}`))
	req.Header.Set("Authorization", "Bearer key-omp")
	req.Header.Set(originHeader, "someone-else")
	rr := httptest.NewRecorder()
	h.srv.Handler().ServeHTTP(rr, req)
	if h.rec.reqs[0].Client != "omp" {
		t.Fatalf("client %q, want omp", h.rec.reqs[0].Client)
	}
}

func TestModelsListsTheFleetWithOwners(t *testing.T) {
	h := newHarnessWith("http://unused", cubeFleet("http://c:7700", true))
	rr := h.do(http.MethodGet, "/v1/models", "Bearer key-omp", "")
	var got struct {
		Data []struct {
			ID      string `json:"id"`
			OwnedBy string `json:"owned_by"`
		} `json:"data"`
	}
	if err := json.Unmarshal(rr.Body.Bytes(), &got); err != nil {
		t.Fatalf("decode %s: %v", rr.Body, err)
	}
	var pairs []string
	for _, m := range got.Data {
		pairs = append(pairs, m.ID+"@"+m.OwnedBy)
	}
	if want := []string{"coder-3d@gpu-a", "elsewhere@vicuna", "inkling@gpu-a"}; !reflect.DeepEqual(pairs, want) {
		t.Fatalf("models = %v, want %v", pairs, want)
	}
}

func TestPeerResponsesIsRelayed(t *testing.T) {
	ts, got := peerEndpoint(t, func(w http.ResponseWriter) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, `{"object":"response"}`)
	})
	h := newHarnessWith("http://unused", cubeFleet(ts.URL, true))
	body := `{"model":"elsewhere","reasoning":{"effort":"high"},"input":"hi"}`
	rr := h.do("POST", "/v1/responses", "Bearer key-omp", body)
	if rr.Code != http.StatusOK || rr.Body.String() != `{"object":"response"}` {
		t.Fatalf("code %d body %s", rr.Code, rr.Body)
	}
	if p := <-got; p.path != "/v1/responses" || p.body != body {
		t.Fatalf("peer saw %+v, want the caller's body unchanged at /v1/responses", p)
	}
}

// A peer that cannot be dialed is marked down and the request is recorded as a 503, so the Host's telemetry shows it
// and the next request answers at once.
func TestDialFailureMarksThePeerDownAndRecordsA503(t *testing.T) {
	ts := httptest.NewServer(http.NotFoundHandler())
	url := ts.URL
	ts.Close()
	h := newHarnessWith("http://unused", cubeFleet(url, true))
	if h.srv.peers.Down("vicuna") {
		t.Fatal("peer is down before any request")
	}
	for i := 1; i <= 2; i++ {
		rr := h.do(http.MethodPost, "/v1/chat/completions", "Bearer key-omp", `{"model":"elsewhere","messages":[]}`)
		if rr.Code != http.StatusServiceUnavailable || rr.Header().Get("Retry-After") != "30" {
			t.Fatalf("request %d: code %d retry %q body %s", i, rr.Code, rr.Header().Get("Retry-After"), rr.Body)
		}
		if !h.srv.peers.Down("vicuna") {
			t.Fatalf("request %d: a failed dial did not mark vicuna down", i)
		}
		if len(h.rec.reqs) != i {
			t.Fatalf("request %d: %d requests recorded, want %d", i, len(h.rec.reqs), i)
		}
		if q := h.rec.reqs[i-1]; q.Status != http.StatusServiceUnavailable || q.Outcome != "error" || q.Client != "omp" {
			t.Fatalf("request %d recorded status %d outcome %q client %q, want 503 error omp", i, q.Status, q.Outcome, q.Client)
		}
	}
}

// A peer whose /status is slower than the lost-card check's timeout is still up: its chat completions answer, so the
// Alias stays reachable on the first request (the check gave up) and on the second (nothing marked the peer down).
func TestSlowPeerStatusDoesNotCutItsAliases(t *testing.T) {
	var chats atomic.Int32
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/v1/vesta/control/status" {
			select {
			case <-time.After(peerStateTimeout + 2*time.Second):
			case <-r.Context().Done():
			}
			return
		}
		if r.URL.Path == "/v1/chat/completions" {
			chats.Add(1)
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, `{"choices":[]}`)
	}))
	t.Cleanup(ts.Close)
	h := newHarnessWith("http://unused", cubeFleet(ts.URL, true))
	cat := testCatalog()
	cat.Pools = cookbooktest.Pools(map[string][]string{"auto": {"elsewhere"}})
	h.srv.deps.Catalog = cookbook.NewLive(cat)
	for i := 1; i <= 2; i++ {
		for _, model := range []string{"elsewhere", "auto"} {
			rr := h.do(http.MethodPost, "/v1/chat/completions", "Bearer key-omp", `{"model":"`+model+`","messages":[]}`)
			if rr.Code != http.StatusOK {
				t.Fatalf("request %d for %s: code %d body %s", i, model, rr.Code, rr.Body)
			}
		}
		if h.srv.peers.Down("vicuna") {
			t.Fatalf("request %d: a slow /status marked vicuna down", i)
		}
	}
	if got := chats.Load(); got != 4 {
		t.Fatalf("the peer served %d chat requests, want 4", got)
	}
}

// A peer already marked down is not dialed: a request answers 503 without reaching it.
func TestDownPeerIsNotDialed(t *testing.T) {
	ts, got := peerEndpoint(t, func(w http.ResponseWriter) {})
	h := newHarnessWith("http://unused", cubeFleet(ts.URL, true))
	h.srv.peers.MarkDown("vicuna")
	rr := h.do(http.MethodPost, "/v1/chat/completions", "Bearer key-omp", `{"model":"elsewhere","messages":[]}`)
	if rr.Code != http.StatusServiceUnavailable || rr.Header().Get("Retry-After") != "30" ||
		!strings.Contains(rr.Body.String(), "host vicuna is unreachable") {
		t.Fatalf("code %d retry %q body %s", rr.Code, rr.Header().Get("Retry-After"), rr.Body)
	}
	if len(got) != 0 {
		t.Fatal("a peer marked down was dialed")
	}
	if len(h.rec.reqs) != 1 || h.rec.reqs[0].Status != http.StatusServiceUnavailable {
		t.Fatalf("recorded %+v, want one 503", h.rec.reqs)
	}
}
