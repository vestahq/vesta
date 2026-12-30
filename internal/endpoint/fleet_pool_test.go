package endpoint

import (
	"cmp"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/vestahq/vesta/internal/cookbook"
	"github.com/vestahq/vesta/internal/cookbook/cookbooktest"
	"github.com/vestahq/vesta/internal/deploy"
	"github.com/vestahq/vesta/internal/explain"
)

// fakePeer stands in for vicuna's endpoint: GET /ps reports holds (or fails with psStatus), and a chat request is
// kept and answered 200, or 409 not active when notActive and the request asked If-Active.
type fakePeer struct {
	srv       *httptest.Server
	holds     string        // recipe whose Deployment holds the card; "" for none
	state     deploy.State  // its state; "" is Ready
	psStatus  int           // when not 0, GET /ps answers it
	psDelay   time.Duration // GET /ps waits this long (or until the caller leaves) before it answers
	notActive bool
	refuse    int      // when not 0, a chat request is answered with this status before anything is served
	oldPeer   bool     // the refusal does not carry notStartedHeader, as a vesta that predates it
	lost      []string // PCI bus ids GET /status reports in gpu_lost
	unusable  string   // GET /status's gpu_unusable
	psCalls   atomic.Int32

	explainStatus int                             // when not 0, POST /control/pools/explain answers it
	explainFits   string                          // the Fit failure that route reports for the member asked, "" for a fit
	explained     atomic.Int32                    // POST /control/pools/explain calls
	explainReq    atomic.Pointer[explain.Request] // the last one's body

	chatDelay       time.Duration // a chat request waits this long before it is answered
	silentAfterChat bool          // from the first chat request on, nothing is answered, that one neither
	silent          atomic.Bool

	statusDelay time.Duration // GET /status waits this long (or until the caller leaves) before it answers
	statusCalls atomic.Int32

	mu   sync.Mutex
	reqs []*http.Request
	body []string
}

func newFakePeer(t *testing.T, holds string) *fakePeer {
	t.Helper()
	p := &fakePeer{holds: holds}
	p.srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if p.silent.Load() {
			<-r.Context().Done()
			return
		}
		if r.URL.Path == "/v1/vesta/control/status" {
			p.statusCalls.Add(1)
			if p.statusDelay > 0 {
				select {
				case <-time.After(p.statusDelay):
				case <-r.Context().Done():
					return
				}
			}
			_ = json.NewEncoder(w).Encode(map[string]any{"gpu_lost": append([]string{}, p.lost...), "gpu_unusable": p.unusable})
			return
		}
		if r.URL.Path == "/v1/vesta/control/ps" {
			p.psCalls.Add(1)
			if p.psDelay > 0 {
				select {
				case <-time.After(p.psDelay):
				case <-r.Context().Done():
					return
				}
			}
			if p.psStatus != 0 {
				w.WriteHeader(p.psStatus)
				return
			}
			sts := []deploy.Status{{Name: "old", Recipe: "other-card/old", State: deploy.Stopped}}
			if p.holds != "" {
				st := deploy.Status{Name: "d", Recipe: p.holds, State: cmp.Or(p.state, deploy.Ready)}
				sts = append(sts, st)
			}
			_ = json.NewEncoder(w).Encode(sts)
			return
		}
		if r.URL.Path == "/v1/vesta/control/pools/explain" {
			p.explained.Add(1)
			var req explain.Request
			_ = json.NewDecoder(r.Body).Decode(&req)
			p.explainReq.Store(&req)
			if p.explainStatus != 0 {
				w.WriteHeader(p.explainStatus)
				return
			}
			fits := explain.Check{ID: "fits", Strategy: "Fits", Verdict: "pass", Why: "fits on vicuna"}
			if p.explainFits != "" {
				fits.Verdict, fits.Why = "fail", p.explainFits
			}
			_ = json.NewEncoder(w).Encode(explain.Reply{Members: []explain.Member{{Member: req.Model, Checks: []explain.Check{fits,
				{ID: "loaded", Strategy: "Loaded", Verdict: "prefer", Why: "holds vicuna's card"}}}}})
			return
		}
		b, _ := io.ReadAll(r.Body)
		p.mu.Lock()
		p.reqs, p.body = append(p.reqs, r), append(p.body, string(b))
		p.mu.Unlock()
		if p.silentAfterChat {
			p.silent.Store(true)
			<-r.Context().Done()
			return
		}
		time.Sleep(p.chatDelay)
		if p.refuse != 0 {
			if !p.oldPeer {
				w.Header().Set(notStartedHeader, "1")
			}
			w.WriteHeader(p.refuse)
			_, _ = io.WriteString(w, `{"error":{"message":"refused by the peer"}}`)
			return
		}
		if p.notActive && r.Header.Get(ifActiveHeader) == "1" {
			w.Header().Set(notActiveHeader, "1")
			w.WriteHeader(http.StatusConflict)
			return
		}
		_, _ = io.WriteString(w, `{"choices":[]}`)
	}))
	t.Cleanup(p.srv.Close)
	return p
}

// forwarded is the one chat request the peer received.
func (p *fakePeer) forwarded(t *testing.T) (*http.Request, map[string]any) {
	t.Helper()
	p.mu.Lock()
	defer p.mu.Unlock()
	if len(p.reqs) != 1 {
		t.Fatalf("peer got %d chat requests, want 1", len(p.reqs))
	}
	var body map[string]any
	if err := json.Unmarshal([]byte(p.body[0]), &body); err != nil {
		t.Fatal(err)
	}
	return p.reqs[0], body
}

// fleetPoolHarness is gpu-a with the Pool "auto" = coder-3d (here: 64k, text), elsewhere (on vicuna: 256k, vision),
// and vicuna as p. active is the recipe holding gpu-a's card, "" for none.
func fleetPoolHarness(t *testing.T, p *fakePeer, active string) *harness {
	t.Helper()
	cat := testCatalog()
	cat.Launches["basalt"] = cookbook.Launch{ID: "basalt", Engine: "basalt", Ctx: 262144, Vision: true}
	cat.Launches["llamacpp-inkling"] = cookbook.Launch{ID: "llamacpp-inkling", Engine: "llama.cpp", Ctx: 65536}
	cat.Pools = cookbooktest.Pools(map[string][]string{"auto": {"coder-3d", "elsewhere"}, "away": {"elsewhere"}})
	h := newHarnessWith("http://127.0.0.1:1", cubeFleet(p.srv.URL, true))
	h.srv.deps.Catalog = cookbook.NewLive(cat)
	if active != "" {
		h.mgr.active = deploy.Status{Name: "d", Recipe: active, State: deploy.Ready}
	}
	return h
}

const imageChat = `{"model":"auto","messages":[{"role":"user","content":[{"type":"image_url","image_url":{"url":"x"}}]}]}`

func TestFleetPoolStaysOnThisHostsActiveMemberWithoutAskingPeers(t *testing.T) {
	p := newFakePeer(t, idOther)
	h := fleetPoolHarness(t, p, idCoder)
	h.do("POST", "/v1/chat/completions", "Bearer key-omp", textChat)
	if got := acquired(t, h); got != idCoder {
		t.Fatalf("acquired %s, want the active %s", got, idCoder)
	}
	if n := p.psCalls.Load(); n != 0 {
		t.Fatalf("asked the peer's /ps %d times; a member holding this Host's card needs no peer", n)
	}
}

func TestFleetPoolForwardsToAPeerMemberHoldingItsCardOnlyIfStillActive(t *testing.T) {
	p := newFakePeer(t, idOther)
	h := fleetPoolHarness(t, p, "")
	rr := h.do("POST", "/v1/chat/completions", "Bearer key-omp", textChat)
	if rr.Code != http.StatusOK || len(h.mgr.calls) != 0 {
		t.Fatalf("code %d, Acquire %v; want the peer's answer and nothing loaded here", rr.Code, h.mgr.calls)
	}
	req, body := p.forwarded(t)
	if body["model"] != "elsewhere" || req.Header.Get(ifActiveHeader) != "1" || req.Header.Get(poolHeader) != "auto" ||
		req.Header.Get(poolReasonHeader) != poolReady || req.Header.Get("Authorization") != "Bearer peer-token" {
		t.Fatalf("peer got model %v, headers %v", body["model"], req.Header)
	}
}

func TestFleetPoolLoadsHereWhenThePeerNoLongerHoldsTheMember(t *testing.T) {
	p := newFakePeer(t, idOther)
	p.notActive = true
	h := fleetPoolHarness(t, p, "")
	h.do("POST", "/v1/chat/completions", "Bearer key-omp", textChat)
	if got := acquired(t, h); got != idCoder {
		t.Fatalf("acquired %s, want %s loaded here after the peer's 409", got, idCoder)
	}
	if _, _, why := lastPool(t, h); why != poolFirst {
		t.Fatalf("reason %q, want first", why)
	}
}

func TestFleetPoolLoadsHereRatherThanWaitForAPeerMemberStillLoading(t *testing.T) {
	p := newFakePeer(t, idOther)
	p.state = deploy.Starting // vLLM may take minutes; a load here takes seconds
	h := fleetPoolHarness(t, p, "")
	h.do("POST", "/v1/chat/completions", "Bearer key-omp", textChat)
	if got := acquired(t, h); got != idCoder {
		t.Fatalf("acquired %s, want %s loaded here", got, idCoder)
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	if len(p.reqs) != 0 {
		t.Fatalf("forwarded %d requests to the peer, want none", len(p.reqs))
	}
}

// A peer whose /ps fails is left out of that read only: it connected, so it is not marked down.
func TestFleetPoolDoesNotMarkAPeerDownForAFailingPS(t *testing.T) {
	p := newFakePeer(t, idOther)
	p.psStatus = http.StatusBadGateway
	h := fleetPoolHarness(t, p, "")
	for range 2 {
		h.mgr.calls = nil
		h.do("POST", "/v1/chat/completions", "Bearer key-omp", textChat)
		if got := acquired(t, h); got != idCoder {
			t.Fatalf("acquired %s, want %s loaded here", got, idCoder)
		}
	}
	if h.srv.peers.Down("vicuna") {
		t.Fatal("a peer that answered 502 was marked down")
	}
}

// A peer whose /ps is slower than peerStateTimeout costs one wait per peerPSTTL, not one per Pool request: the
// second request reuses the unanswered read and loads here at once.
func TestFleetPoolAsksASlowPeerPSOncePerTTL(t *testing.T) {
	p := newFakePeer(t, idOther)
	p.psDelay = peerStateTimeout + 2*time.Second
	h := fleetPoolHarness(t, p, "")
	h.do("POST", "/v1/chat/completions", "Bearer key-omp", textChat)
	if got := acquired(t, h); got != idCoder {
		t.Fatalf("first request acquired %s, want %s loaded here", got, idCoder)
	}
	start := time.Now()
	h.mgr.calls = nil
	h.do("POST", "/v1/chat/completions", "Bearer key-omp", textChat)
	if d := time.Since(start); d > peerStateTimeout/2 {
		t.Fatalf("the second request waited %v for a /ps already known to be slow", d)
	}
	if got := acquired(t, h); got != idCoder {
		t.Fatalf("acquired %s, want %s loaded here", got, idCoder)
	}
	if n := p.psCalls.Load(); n != 1 {
		t.Fatalf("%d GET /ps within the TTL, want 1", n)
	}
	if h.srv.peers.Down("vicuna") {
		t.Fatal("a slow /ps marked the peer down")
	}
}

// Callers that ask a peer's /ps while a read is under way wait for it: one GET, one answer for all.
func TestPeerPSIsSingleFlightPerPeer(t *testing.T) {
	p := newFakePeer(t, idOther)
	p.psDelay = 200 * time.Millisecond
	h := fleetPoolHarness(t, p, "")
	peer := h.srv.deps.Fleet.Peers()[0]
	var wg sync.WaitGroup
	for range 4 {
		wg.Go(func() {
			held, err := h.srv.peerPS(context.Background(), peer)
			if err != nil || !held[idOther] {
				t.Errorf("held %v err %v, want %s Ready", held, err, idOther)
			}
		})
	}
	wg.Wait()
	if n := p.psCalls.Load(); n != 1 {
		t.Fatalf("%d GET /ps for 4 concurrent callers, want 1", n)
	}
}

func TestFleetPoolLoadsOnAPeerOnlyWhenNoMemberHereTakesTheRequest(t *testing.T) {
	p := newFakePeer(t, "") // the peer holds nothing; coder-3d here takes no images
	h := fleetPoolHarness(t, p, idCoder)
	h.do("POST", "/v1/chat/completions", "Bearer key-omp", imageChat)
	if len(h.mgr.calls) != 0 {
		t.Fatalf("Acquire %v; an image must not load the text-only member here", h.mgr.calls)
	}
	req, body := p.forwarded(t)
	if body["model"] != "elsewhere" || req.Header.Get(ifActiveHeader) != "" || req.Header.Get(poolReasonHeader) != poolFirst {
		t.Fatalf("peer got model %v, If-Active %q, reason %q; want an unconditional load of elsewhere", body["model"],
			req.Header.Get(ifActiveHeader), req.Header.Get(poolReasonHeader))
	}
}

func TestPeerAskingIfActiveGets409WithoutALoad(t *testing.T) {
	h := newHarness("http://127.0.0.1:1")
	h.mgr.active = deploy.Status{Name: "c", Recipe: idCoder, State: deploy.Ready}
	req := httptest.NewRequest("POST", "/v1/chat/completions", strings.NewReader(`{"model":"inkling","messages":[]}`))
	req.Header.Set("Authorization", "Bearer key-peer")
	req.Header.Set(ifActiveHeader, "1")
	rr := httptest.NewRecorder()
	h.srv.Handler().ServeHTTP(rr, req)
	if rr.Code != http.StatusConflict || rr.Header().Get(notActiveHeader) != "1" || len(h.mgr.calls) != 0 {
		t.Fatalf("code %d, header %q, Acquire %v; want 409 not active and nothing loaded", rr.Code,
			rr.Header().Get(notActiveHeader), h.mgr.calls)
	}
}

func TestPeersPoolHeadersAreRecordedAndOthersIgnored(t *testing.T) {
	for _, c := range []struct {
		key, wantPool string
	}{{"Bearer key-peer", "auto"}, {"Bearer key-omp", ""}} {
		h := newHarness("http://127.0.0.1:1")
		h.mgr.active = deploy.Status{Name: "i", Recipe: idBasalt, State: deploy.Ready}
		req := httptest.NewRequest("POST", "/v1/chat/completions", strings.NewReader(`{"model":"inkling","messages":[]}`))
		req.Header.Set("Authorization", c.key)
		req.Header.Set(poolHeader, "auto")
		req.Header.Set(poolReasonHeader, poolReady)
		req.Header.Set(ifActiveHeader, "1")
		h.srv.Handler().ServeHTTP(httptest.NewRecorder(), req)
		if _, pool, _ := lastPool(t, h); pool != c.wantPool {
			t.Errorf("%s: recorded pool %q, want %q", c.key, pool, c.wantPool)
		}
	}
}

func TestForwardDropsPoolHeadersAClientSent(t *testing.T) {
	p := newFakePeer(t, "")
	h := fleetPoolHarness(t, p, "")
	req := httptest.NewRequest("POST", "/v1/chat/completions", strings.NewReader(`{"model":"elsewhere","messages":[]}`))
	req.Header.Set("Authorization", "Bearer key-omp")
	req.Header.Set(poolHeader, "forged")
	req.Header.Set(ifActiveHeader, "1")
	h.srv.Handler().ServeHTTP(httptest.NewRecorder(), req)
	fwd, _ := p.forwarded(t)
	if fwd.Header.Get(poolHeader) != "" || fwd.Header.Get(ifActiveHeader) != "" {
		t.Fatalf("peer got %v; a client's Pool headers must not reach it under this Host's key", fwd.Header)
	}
}

func TestModelsListsAPoolWhoseMembersAllRunOnPeers(t *testing.T) {
	p := newFakePeer(t, "")
	h := fleetPoolHarness(t, p, "")
	rr := h.do("GET", "/v1/models", "Bearer key-omp", "")
	var got struct {
		Data []struct {
			ID      string `json:"id"`
			OwnedBy string `json:"owned_by"`
		} `json:"data"`
	}
	if err := json.Unmarshal(rr.Body.Bytes(), &got); err != nil {
		t.Fatalf("decode %s: %v", rr.Body, err)
	}
	for _, m := range got.Data {
		if m.ID == "away" && m.OwnedBy == "gpu-a" {
			return
		}
	}
	t.Fatalf("models %s; want away owned by gpu-a, whose member runs on vicuna", rr.Body)
}

// A Pool skips the members on a peer whose card fell off the bus, and loads here instead of forwarding to it.
func TestFleetPoolSkipsMembersOnAPeerWithALostCard(t *testing.T) {
	p := newFakePeer(t, idOther) // vicuna holds "elsewhere" Ready, which would win were its card not lost
	p.lost = []string{"0000:01:00.0"}
	h := fleetPoolHarness(t, p, "")
	rr := h.do("POST", "/v1/chat/completions", "Bearer key-omp", textChat)
	if len(h.mgr.calls) != 1 || acquired(t, h) != idCoder { // the engine URL is a dead port: only the choice matters
		t.Fatalf("code %d, Acquire %v; want coder-3d loaded here", rr.Code, h.mgr.calls)
	}
	p.mu.Lock()
	n := len(p.reqs)
	p.mu.Unlock()
	if n != 0 {
		t.Fatalf("%d chat requests reached the peer with the lost card, want none", n)
	}
}

// A Pool whose only members sit on a lost card answers with the cause rather than "no Host took it".
func TestFleetPoolOnlyOnALostCardFailsWithGPULost(t *testing.T) {
	p := newFakePeer(t, idOther)
	p.lost = []string{"0000:01:00.0"}
	h := fleetPoolHarness(t, p, "")
	rr := h.do("POST", "/v1/chat/completions", "Bearer key-omp", `{"model":"away","messages":[{"role":"user","content":"hi"}]}`)
	if rr.Code != http.StatusServiceUnavailable || !strings.Contains(rr.Body.String(), "fell off the bus") {
		t.Fatalf("code %d body %s; want 503 naming the lost GPU", rr.Code, rr.Body)
	}
	if len(h.mgr.calls) != 0 {
		t.Fatalf("Acquire %v, want nothing loaded", h.mgr.calls)
	}
}

// A peer whose driver does not work (NVML cannot start) is out of the Pool's choice like one with a lost card, and a Pool
// with nothing else answers with the cause.
func TestFleetPoolSkipsAndNamesAPeerWithAnUnusableDriver(t *testing.T) {
	p := newFakePeer(t, idOther)
	p.unusable = "the driver and its libraries are two versions (kernel module 620.70, libraries 620.85): reboot, or reload the nvidia module"
	h := fleetPoolHarness(t, p, "")
	h.do("POST", "/v1/chat/completions", "Bearer key-omp", textChat)
	if acquired(t, h) != idCoder {
		t.Fatalf("Acquire %v; want coder-3d loaded here, the peer skipped", h.mgr.calls)
	}
	p.mu.Lock()
	n := len(p.reqs)
	p.mu.Unlock()
	if n != 0 {
		t.Fatalf("%d chat requests reached the peer with the unusable driver, want none", n)
	}

	h = fleetPoolHarness(t, p, "")
	rr := h.do("POST", "/v1/chat/completions", "Bearer key-omp", `{"model":"away","messages":[{"role":"user","content":"hi"}]}`)
	if rr.Code != http.StatusServiceUnavailable || !strings.Contains(rr.Body.String(), "vicuna") || !strings.Contains(rr.Body.String(), "kernel module 620.70, libraries 620.85") {
		t.Fatalf("code %d body %s; want 503 naming vicuna and both versions", rr.Code, rr.Body)
	}
	rr = h.do("POST", "/v1/chat/completions", "Bearer key-omp", `{"model":"elsewhere","messages":[]}`)
	if rr.Code != http.StatusServiceUnavailable || !strings.Contains(rr.Body.String(), "runs on vicuna") {
		t.Fatalf("Alias: code %d body %s; want 503 naming vicuna", rr.Code, rr.Body)
	}
}

// An Alias pinned to the lost card fails fast with the cause; once the peer's card is back it is forwarded again.
func TestAliasOnAPeerWithALostCardFailsFast(t *testing.T) {
	p := newFakePeer(t, "")
	p.lost = []string{"0000:01:00.0"}
	h := fleetPoolHarness(t, p, "")
	rr := h.do("POST", "/v1/chat/completions", "Bearer key-omp", `{"model":"elsewhere","messages":[]}`)
	if rr.Code != http.StatusServiceUnavailable || !strings.Contains(rr.Body.String(), "vicuna") ||
		!strings.Contains(rr.Body.String(), "0000:01:00.0") {
		t.Fatalf("code %d body %s; want 503 naming vicuna and the bus id", rr.Code, rr.Body)
	}
	p.mu.Lock()
	n := len(p.reqs)
	p.mu.Unlock()
	if n != 0 {
		t.Fatalf("%d chat requests reached the peer, want none", n)
	}
}

// A Pool's request reaches the peer's member as the caller wrote it, with only the model replaced by the member's Alias.
func TestFleetPoolForwardsTheCallersBytesWithOnlyTheModelReplaced(t *testing.T) {
	p := newFakePeer(t, idOther)
	h := fleetPoolHarness(t, p, "")
	body := "{ \"messages\":[{\"role\":\"user\",\"content\":\"<hi> é\"}],\n \"seed\":12345678901234567890123, \"model\" : \"auto\" }"
	if rr := h.do("POST", "/v1/chat/completions", "Bearer key-omp", body); rr.Code != http.StatusOK {
		t.Fatalf("code %d body %s", rr.Code, rr.Body)
	}
	p.forwarded(t)
	want := strings.Replace(body, `"auto"`, `"elsewhere"`, 1)
	if p.body[0] != want {
		t.Fatalf("peer got %q, want %q", p.body[0], want)
	}
}

// brokenPeer stands in for a vicuna that holds idOther Ready but drops every chat request without answering: it
// counts the chat requests it was dialed for.
func brokenPeer(t *testing.T) (*httptest.Server, *atomic.Int32) {
	t.Helper()
	var chats atomic.Int32
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/v1/vesta/control/status":
			_, _ = io.WriteString(w, `{"gpu_lost":[]}`)
		case "/v1/vesta/control/ps":
			_ = json.NewEncoder(w).Encode([]deploy.Status{{Name: "d", Recipe: idOther, State: deploy.Ready}})
		default:
			chats.Add(1)
			conn, _, err := w.(http.Hijacker).Hijack()
			if err == nil {
				conn.Close()
			}
		}
	}))
	t.Cleanup(ts.Close)
	return ts, &chats
}

// A Pool's first candidate is a peer member that drops the request: the Pool goes on to the next member, this
// Host's. The peer connected, so it is not marked down: the next request asks it again.
func TestFleetPoolFallsThroughAPeerThatDropsTheRequest(t *testing.T) {
	ts, chats := brokenPeer(t)
	h := newHarnessWith("http://127.0.0.1:1", cubeFleet(ts.URL, true))
	cat := testCatalog()
	cat.Launches["basalt"] = cookbook.Launch{ID: "basalt", Engine: "basalt", Ctx: 262144}
	cat.Launches["llamacpp-inkling"] = cookbook.Launch{ID: "llamacpp-inkling", Engine: "llama.cpp", Ctx: 65536}
	cat.Pools = cookbooktest.Pools(map[string][]string{"auto": {"elsewhere", "coder-3d"}})
	h.srv.deps.Catalog = cookbook.NewLive(cat)

	h.do("POST", "/v1/chat/completions", "Bearer key-omp", textChat)
	if got := chats.Load(); got != 1 {
		t.Fatalf("the peer was dialed for %d chat requests, want 1: its Ready member comes first", got)
	}
	if got := acquired(t, h); got != idCoder {
		t.Fatalf("acquired %s, want %s: the Pool moves on to this Host's member", got, idCoder)
	}
	if h.srv.peers.Down("vicuna") {
		t.Fatal("a peer that dropped the request was marked down")
	}

	h.mgr.calls = nil
	h.do("POST", "/v1/chat/completions", "Bearer key-omp", textChat)
	if got := chats.Load(); got != 2 {
		t.Fatalf("the peer that only dropped a request was not asked again (%d chat requests)", got)
	}
	if got := acquired(t, h); got != idCoder {
		t.Fatalf("second request acquired %s, want %s", got, idCoder)
	}
}

// A Pool whose members are all on peers that took no request answers 503 with Retry-After 30; a peer that cannot be
// dialed is marked down, so the next request does not dial it again.
func TestFleetPoolOfOnlyDeadPeersAnswers503(t *testing.T) {
	gone := httptest.NewServer(http.NotFoundHandler())
	url := gone.URL
	gone.Close() // nothing listens there any more
	h := newHarnessWith("http://127.0.0.1:1", cubeFleet(url, true))
	cat := testCatalog()
	cat.Pools = cookbooktest.Pools(map[string][]string{"away": {"elsewhere"}})
	h.srv.deps.Catalog = cookbook.NewLive(cat)

	for i := 1; i <= 2; i++ {
		rr := h.do("POST", "/v1/chat/completions", "Bearer key-omp", `{"model":"away","messages":[{"role":"user","content":"hi"}]}`)
		if rr.Code != http.StatusServiceUnavailable || rr.Header().Get("Retry-After") != "30" ||
			!strings.Contains(rr.Body.String(), `no Host of the Fleet took pool \"away\"`) {
			t.Fatalf("request %d: code %d retry %q body %s", i, rr.Code, rr.Header().Get("Retry-After"), rr.Body)
		}
		if !h.srv.peers.Down("vicuna") {
			t.Fatalf("request %d: a peer that cannot be dialed was not marked down", i)
		}
		if len(h.rec.reqs) != i || h.rec.reqs[i-1].Status != http.StatusServiceUnavailable || h.rec.reqs[i-1].Pool != "away" {
			t.Fatalf("request %d: records %+v, want one 503 for pool away each", i, h.rec.reqs)
		}
	}
	if len(h.mgr.calls) != 0 {
		t.Fatalf("Acquire %v: nothing may load here", h.mgr.calls)
	}
}
