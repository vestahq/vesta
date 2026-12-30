package endpoint

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/vestahq/vesta/internal/cookbook"
	"github.com/vestahq/vesta/internal/deploy"
	"github.com/vestahq/vesta/internal/explain"
	"github.com/vestahq/vesta/internal/fleet"
)

const idFlash = "rtx-5090-32gb/flash" // no member of the Pool

// twoHosts are two endpoints that are each other's peer, with the Pool "auto" = coder-3d and inkling, which big serves, then
// elsewhere, which small serves. bigHolds and smallHolds are the recipes loaded on them, "" for none.
// finish waits for the requests each has from the other to end, so that what they did can be read.
func twoHosts(t *testing.T, bigHolds, smallHolds string, strategies ...string) (big, small *harness, finish func()) {
	t.Helper()
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { _, _ = w.Write([]byte(`{"choices":[]}`)) }))
	t.Cleanup(up.Close)
	cat := testCatalog()
	cat.Recipes = append(cat.Recipes, cookbook.Recipe{ID: idFlash, Card: "rtx-5090-32gb", Engine: "basalt@0123456789ab"})
	cat.Launches["basalt"] = cookbook.Launch{ID: "basalt", Engine: "basalt", Ctx: 262144, Vision: true}
	cat.Launches["llamacpp-inkling"] = cookbook.Launch{ID: "llamacpp-inkling", Engine: "llama.cpp", Ctx: 262144}
	cat.Pools = map[string]cookbook.Pool{"auto": {Members: []cookbook.PoolMember{{Alias: "coder-3d"}, {Alias: "inkling"}, {Alias: "elsewhere"}}, Strategies: strategies}}
	host := func(card, holds string) *harness {
		h := newHarness(up.URL)
		h.srv.deps.Host.Cards = []string{card}
		h.srv.deps.Catalog = cookbook.NewLive(cat)
		if holds != "" {
			h.mgr.active = deploy.Status{Name: "d", Recipe: holds, State: deploy.Ready}
		}
		return h
	}
	big, small = host("rtx-5090-32gb", bigHolds), host("other-card", smallHolds)
	var servers []*httptest.Server
	see := func(from, to *harness) {
		ts := peerOf(t, to)
		servers = append(servers, ts)
		from.srv.deps.Fleet = fakeFleet{peers: []fleet.Peer{{Name: "vicuna", URL: ts.URL, Cards: to.srv.deps.Host.Cards}},
			tokens: map[string]string{"vicuna": "key-peer"}}
	}
	see(big, small)
	see(small, big)
	return big, small, func() {
		for _, ts := range servers {
			ts.Close()
		}
	}
}

// Every state from both Hosts: which Host answers, with what, and that nothing else is started.
func TestFleetStrategyGoesByTheListAmongTheLoaded(t *testing.T) {
	const fleetOn = cookbook.StrategyFleet
	for _, c := range []struct {
		name             string
		big, small       string // what each has loaded
		strategy         string
		ask              string // "big" or "small": the Host that gets the request
		answers, onModel string
	}{
		{"the first loaded is on the peer", idBasalt, idOther, fleetOn, "small", "big", idBasalt},
		{"the first loaded is here", idBasalt, idOther, fleetOn, "big", "big", idBasalt},
		{"another model has the peer's card", idFlash, idOther, fleetOn, "small", "small", idOther},
		{"another model has this Host's card", idFlash, idOther, fleetOn, "big", "small", idOther},
		{"the peer has nothing loaded", "", idOther, fleetOn, "small", "small", idOther},
		{"only the peer has one loaded", idBasalt, "", fleetOn, "small", "big", idBasalt},
		{"without the Strategy the one here answers", idBasalt, idOther, "", "small", "small", idOther},
	} {
		t.Run(c.name, func(t *testing.T) {
			var strategies []string
			if c.strategy != "" {
				strategies = []string{c.strategy}
			}
			big, small, finish := twoHosts(t, c.big, c.small, strategies...)
			from := map[string]*harness{"big": big, "small": small}
			rep := explainOf(t, from[c.ask], explain.Request{Model: "auto"})
			if len(big.mgr.calls)+len(small.mgr.calls) != 0 {
				t.Fatal("explain started something")
			}
			rr := from[c.ask].do("POST", "/v1/chat/completions", "Bearer key-omp", textChat)
			finish()
			if rr.Code != http.StatusOK {
				t.Fatalf("code %d %s", rr.Code, rr.Body)
			}
			calls := append(append([]string{}, big.mgr.calls...), small.mgr.calls...)
			if len(calls) != 1 || len(from[c.answers].mgr.calls) != 1 || !strings.HasPrefix(calls[0], c.onModel+" ") {
				t.Fatalf("big asked for %q, small for %q; want %s on %s alone", big.mgr.calls, small.mgr.calls, c.onModel, c.answers)
			}
			if _, pool, why := lastPool(t, from[c.answers]); pool != "auto" || why != poolReady {
				t.Fatalf("recorded pool %q, reason %q", pool, why)
			}
			if want := map[string]string{idBasalt: "inkling", idOther: "elsewhere"}[c.onModel]; rep.Endpoint.Winner == nil || rep.Endpoint.Winner.Member != want {
				t.Fatalf("explain says %+v, the request went to %s", rep.Endpoint.Winner, want)
			}
		})
	}
}

// A loaded member stays loaded when other programs take the room a start of it would need: it answers all the same, from
// either Host.
func TestFleetStrategyKeepsALoadedMemberThatCouldNotStartNow(t *testing.T) {
	for _, ask := range []string{"big", "small"} {
		big, small, finish := twoHosts(t, idBasalt, idOther, cookbook.StrategyFleet)
		for _, h := range []*harness{big, small} {
			h.srv.deps.RecipeFit = func(cookbook.Recipe) (bool, string) { return false, "card contested" }
		}
		rr := map[string]*harness{"big": big, "small": small}[ask].do("POST", "/v1/chat/completions", "Bearer key-omp", textChat)
		finish()
		if rr.Code != http.StatusOK || len(small.mgr.calls) != 0 || len(big.mgr.calls) != 1 || !strings.HasPrefix(big.mgr.calls[0], idBasalt+" ") {
			t.Errorf("asked on %s: code %d, big asked for %q, small for %q", ask, rr.Code, big.mgr.calls, small.mgr.calls)
		}
	}
}

// fleetStrategyHarness has elsewhere on the peer p listed before coder-3d, which is loaded here.
func fleetStrategyHarness(t *testing.T, p *fakePeer) *harness {
	t.Helper()
	h := fleetPoolHarness(t, p, idCoder)
	h.srv.deps.Catalog.Current().Pools["auto"] = cookbook.Pool{Members: []cookbook.PoolMember{{Alias: "elsewhere"}, {Alias: "coder-3d"}}, Strategies: []string{cookbook.StrategyFleet}}
	return h
}

// Whatever is wrong with the peer, the member loaded here answers, and soon.
func TestFleetStrategyFallsBackToTheMemberLoadedHere(t *testing.T) {
	for name, c := range map[string]struct {
		breakIt func(*fakePeer)
		within  time.Duration
		reached bool // the peer got the chat request first
	}{
		"off":                       {func(p *fakePeer) { p.srv.Close() }, aheadTimeout + 200*time.Millisecond, false},
		"slow to say what it holds": {func(p *fakePeer) { p.psDelay = 5 * time.Second }, aheadTimeout + 200*time.Millisecond, false},
		"slow to say its cards work, so it is taken as working": {func(p *fakePeer) { p.statusDelay = 5 * time.Second; p.notActive = true }, aheadTimeout + 200*time.Millisecond, true},
		"no longer has it loaded":                               {func(p *fakePeer) { p.notActive = true }, time.Second, true},
		"refuses before serving":                                {func(p *fakePeer) { p.refuse = http.StatusServiceUnavailable }, time.Second, true},
		"still loading it":                                      {func(p *fakePeer) { p.state = deploy.Starting }, time.Second, false},
		"lost its card":                                         {func(p *fakePeer) { p.lost = []string{"0000:01:00.0"} }, time.Second, false},
		"goes silent with the request":                          {func(p *fakePeer) { p.silentAfterChat = true }, 3 * time.Second, true},
	} {
		t.Run(name, func(t *testing.T) {
			p := newFakePeer(t, idOther)
			c.breakIt(p)
			h := fleetStrategyHarness(t, p)
			h.srv.watchEvery = 50 * time.Millisecond
			start := time.Now()
			h.do("POST", "/v1/chat/completions", "Bearer key-omp", textChat)
			if d := time.Since(start); d > c.within {
				t.Errorf("took %v, want at most %v", d, c.within)
			}
			if got := acquired(t, h); got != idCoder || len(h.mgr.calls) != 1 {
				t.Fatalf("calls %q, want the loaded %s alone", h.mgr.calls, idCoder)
			}
			p.mu.Lock()
			defer p.mu.Unlock()
			if (len(p.reqs) > 0) != c.reached || len(p.reqs) > 1 {
				t.Fatalf("the peer got %d chat requests, reached wanted %v", len(p.reqs), c.reached)
			}
		})
	}
}

// A slow peer costs the wait once per TTL, not at every request.
func TestFleetStrategyWaitsForASlowPeerOnce(t *testing.T) {
	p := newFakePeer(t, idOther)
	p.psDelay = 5 * time.Second
	h := fleetStrategyHarness(t, p)
	h.do("POST", "/v1/chat/completions", "Bearer key-omp", textChat)
	time.Sleep(peerStateTimeout) // the read left behind ends, and is remembered as unanswered
	start := time.Now()
	h.do("POST", "/v1/chat/completions", "Bearer key-omp", textChat)
	if d := time.Since(start); d > aheadTimeout/2 || p.psCalls.Load() != 1 {
		t.Fatalf("the second request took %v and /ps was asked %d times", d, p.psCalls.Load())
	}
}

// A peer that is slow to begin its answer, as with a long prompt, keeps the request while it answers its /ps.
func TestFleetStrategyLeavesALongPromptWithThePeer(t *testing.T) {
	p := newFakePeer(t, idOther)
	p.chatDelay = 600 * time.Millisecond
	h := fleetStrategyHarness(t, p)
	h.srv.watchEvery = 50 * time.Millisecond
	rr := h.do("POST", "/v1/chat/completions", "Bearer key-omp", textChat)
	if rr.Code != http.StatusOK || len(h.mgr.calls) != 0 {
		t.Fatalf("code %d, calls here %q", rr.Code, h.mgr.calls)
	}
	p.forwarded(t)
}

// No peer is asked when the list has nothing of theirs before the member loaded here, nor in a Pool without the Strategy.
func TestFleetStrategyAsksNoPeerItDoesNotNeed(t *testing.T) {
	p := newFakePeer(t, idOther)
	h := fleetPoolHarness(t, p, idCoder) // coder-3d, here, is listed first
	pool := h.srv.deps.Catalog.Current().Pools["auto"]
	pool.Strategies = []string{cookbook.StrategyFleet}
	h.srv.deps.Catalog.Current().Pools["auto"] = pool
	h.do("POST", "/v1/chat/completions", "Bearer key-omp", textChat)
	if got := acquired(t, h); got != idCoder || p.psCalls.Load() != 0 {
		t.Fatalf("acquired %s, asked /ps %d times", got, p.psCalls.Load())
	}
}

func TestExplainShowsTheFleetStrategy(t *testing.T) {
	p := newFakePeer(t, idOther)
	h := fleetStrategyHarness(t, p)
	rep := explainOf(t, h, explain.Request{Model: "auto"})
	here, there := memberOf(t, rep, "coder-3d"), memberOf(t, rep, "elsewhere")
	if c := checkOf(t, here, checkLoaded); c.Verdict != verdictPass || !strings.Contains(c.Why, "elsewhere, before it in the Pool's order, is Ready on vicuna") {
		t.Errorf("the member loaded here: %+v", c)
	}
	if c := checkOf(t, there, checkReadyOnPeer); c.Verdict != verdictPrefer || rep.Endpoint.Winner.Member != "elsewhere" {
		t.Errorf("the peer's: %+v, winner %+v", c, rep.Endpoint.Winner)
	}
	if got := orderOf(rep); len(got) < 2 || !strings.Contains(got[1], "coder-3d") {
		t.Errorf("order %q, want the one loaded here next", got)
	}
}
