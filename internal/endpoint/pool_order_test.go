package endpoint

import (
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"

	"github.com/vestahq/vesta/internal/cookbook"
	"github.com/vestahq/vesta/internal/deploy"
	"github.com/vestahq/vesta/internal/explain"
	"github.com/vestahq/vesta/internal/fit"
	"github.com/vestahq/vesta/internal/fleet"
)

// The order Strategy's decision, over what each member's Host says of it.
func TestChooseInOrder(t *testing.T) {
	vision := func(m fleet.Target) fleet.Target { m.Offer.Launch.Vision = true; return m }
	free, loaded := memberSay{known: true, fits: true}, memberSay{known: true, fits: true, holds: true}
	noFit := memberSay{known: true, why: "needs 29.0 GiB, 28.8 free"}
	waits := memberSay{known: true, fits: true, wait: "it took the card at 10:00"}
	old := memberSay{} // an older peer, or one that did not answer
	both := []fleet.Target{member("first", 0, ""), member("later", 0, "")}
	away := []fleet.Target{member("first", 0, "alpaca"), member("later", 0, "alpaca")}
	for _, c := range []struct {
		name    string
		members []fleet.Target
		says    map[string]memberSay
		ready   string // the recipe the peer's /ps says is Ready
		lost    bool   // the peer's cards are down
		n       needs
		want    []string
		order   []bool // which candidates the order asks for, a later one being left
		wantErr error
	}{
		{name: "later member loaded", members: both, says: map[string]memberSay{"first": free, "later": loaded},
			want: []string{"first@ first", "later@ ready"}, order: []bool{true, false}},
		{name: "first already loaded", members: both, says: map[string]memberSay{"first": loaded, "later": free},
			want: []string{"first@ ready", "later@ first"}, order: []bool{true, false}},
		{name: "first loaded but its Fit now says no", members: both,
			says: map[string]memberSay{"first": {known: true, holds: true, why: noFit.why}, "later": free},
			want: []string{"first@ ready", "later@ first"}, order: []bool{true, false}},
		{name: "first does not fit", members: both, says: map[string]memberSay{"first": noFit, "later": loaded},
			want: []string{"later@ ready"}, order: []bool{false}},
		{name: "nothing fits: the start says why", members: both, says: map[string]memberSay{"first": noFit, "later": noFit},
			want: []string{"first@ first", "later@ first"}, order: []bool{true, false}},
		{name: "first switched the card lately", members: both, says: map[string]memberSay{"first": waits, "later": loaded},
			want: []string{"later@ ready"}, order: []bool{false}},
		{name: "first must wait and no other can answer", members: both, says: map[string]memberSay{"first": waits, "later": noFit},
			want: []string{"first@ first"}, order: []bool{false}},
		{name: "context too small", members: []fleet.Target{member("first", 1000, ""), member("later", 9000, "")},
			says: map[string]memberSay{"first": loaded, "later": free}, n: needs{tokens: 5000}, want: []string{"later@ first"}, order: []bool{false}},
		{name: "beyond every context", members: []fleet.Target{member("first", 2000, ""), member("later", 2000, "")},
			says: map[string]memberSay{"first": free, "later": loaded}, n: needs{tokens: 5000}, want: []string{"first@ context", "later@ context"}, order: []bool{true, false}},
		{name: "image", members: []fleet.Target{member("first", 0, ""), vision(member("later", 0, ""))},
			says: map[string]memberSay{"first": loaded, "later": free}, n: needs{images: 1}, want: []string{"later@ first"}, order: []bool{false}},
		{name: "image, nobody sees", members: both, n: needs{images: 1}, wantErr: errNoVision},

		{name: "both on a peer, later loaded there", members: away, says: map[string]memberSay{"first": free, "later": loaded},
			want: []string{"first@alpaca first", "later@alpaca ready"}, order: []bool{true, false}},
		{name: "both on a peer, first does not fit there", members: away, says: map[string]memberSay{"first": noFit, "later": loaded},
			want: []string{"later@alpaca ready"}, order: []bool{false}},
		{name: "both on an older peer: as without the order", members: away, says: map[string]memberSay{"first": old, "later": old}, ready: "later",
			want: []string{"later@alpaca ready ifActive", "first@alpaca first", "later@alpaca first"}, order: []bool{false, false, false}},
		{name: "older peer with nothing loaded", members: away, says: map[string]memberSay{"first": old, "later": old},
			want: []string{"first@alpaca first", "later@alpaca first"}, order: []bool{false, false}},
		{name: "first on a peer, later loaded here", members: []fleet.Target{member("first", 0, "alpaca"), member("later", 0, "")},
			says: map[string]memberSay{"first": free, "later": loaded}, want: []string{"first@alpaca first", "later@ ready"}, order: []bool{true, false}},
		{name: "first on an older peer, later loaded here", members: []fleet.Target{member("first", 0, "alpaca"), member("later", 0, "")},
			says: map[string]memberSay{"first": old, "later": loaded}, want: []string{"later@ ready", "first@alpaca first"}, order: []bool{true, false}},
		{name: "first here, later on a peer", members: []fleet.Target{member("first", 0, ""), member("later", 0, "alpaca")},
			says: map[string]memberSay{"first": noFit, "later": free}, want: []string{"later@alpaca first"}, order: []bool{false}},
		{name: "first's peer lost its card", members: []fleet.Target{member("first", 0, "alpaca"), member("later", 0, "")},
			says: map[string]memberSay{"later": loaded}, lost: true, want: []string{"later@ ready"}, order: []bool{false}},
		{name: "every member on a lost peer", members: away, lost: true, wantErr: deploy.ErrGPULost},
	} {
		t.Run(c.name, func(t *testing.T) {
			run := func(rec *recorder) ([]candidate, error) {
				return chooseInOrder("local-smart", c.members, func(m fleet.Target) memberSay { return c.says[m.Offer.Recipe.ID] },
					func(ms []fleet.Target) map[string]memberSay {
						out := map[string]memberSay{}
						for _, m := range ms {
							out[memberKey(m)] = c.says[m.Offer.Recipe.ID]
						}
						return out
					},
					func([]fleet.Peer) map[string]map[string]bool {
						return map[string]map[string]bool{"alpaca": {c.ready: true}}
					},
					func(ms []fleet.Target) ([]fleet.Target, error) {
						if !c.lost {
							return ms, nil
						}
						return slices.DeleteFunc(slices.Clone(ms), func(m fleet.Target) bool { return m.Peer != nil }), deploy.ErrGPULost
					}, c.n, rec)
			}
			cands, err := run(nil)
			rec := &recorder{}
			explained, err2 := run(rec)
			if !errors.Is(err, c.wantErr) || !errors.Is(err2, c.wantErr) {
				t.Fatalf("errors %v / %v, want %v", err, err2, c.wantErr)
			}
			if !slices.Equal(got(cands), c.want) || !slices.Equal(got(explained), c.want) {
				t.Fatalf("served %q, explained %q, want %q", got(cands), got(explained), c.want)
			}
			order := []bool(nil)
			for _, x := range cands {
				order = append(order, x.inOrder)
			}
			if !slices.Equal(order, c.order) {
				t.Fatalf("inOrder %v, want %v", order, c.order)
			}
		})
	}
}

// orderHarness is poolHarness (coder-3d, then inkling) with the order Strategy on "auto".
func orderHarness(active string) *harness {
	h := poolHarness(active)
	withOrder(h)
	return h
}

func withOrder(h *harness) {
	cat := h.srv.deps.Catalog.Current()
	p := cat.Pools["auto"]
	p.Strategies = []string{cookbook.StrategyOrder}
	cat.Pools["auto"] = p
}

func TestOrderPoolAsksForTheFirstMemberOverTheLoadedOne(t *testing.T) {
	h := orderHarness(idBasalt) // inkling, second in the list, holds the card
	h.do("POST", "/v1/chat/completions", "Bearer key-omp", textChat)
	if len(h.mgr.calls) != 1 || h.mgr.calls[0] != idCoder+" client:omp in order" {
		t.Fatalf("calls %q, want %s in order", h.mgr.calls, idCoder)
	}
	if r, p, why := lastPool(t, h); r != idCoder || p != "auto" || why != poolFirst {
		t.Fatalf("record %s %s %s", r, p, why)
	}
}

// Whatever stops the first member, the next one answers and the Client sees no error.
func TestOrderPoolMovesOnFromAnyFailure(t *testing.T) {
	for _, c := range []struct {
		name string
		err  error
	}{
		{"no room", deploy.ErrNoRoom}, {"not installed", fit.ErrNotInstalled}, {"card lost", deploy.ErrGPULost}, {"kept", deploy.ErrKept},
		{"image refused", deploy.ErrImageRefused}, {"contested card", deploy.NewCardContested(idCoder, "28.8 GiB free")},
		{"the engine fails", errors.New("coder is failed: oom: CUDA out of memory")},
	} {
		t.Run(c.name, func(t *testing.T) {
			h := orderHarness("")
			up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { _, _ = w.Write([]byte(`{"choices":[]}`)) }))
			defer up.Close()
			h.mgr.status.URL = up.URL
			h.mgr.failFirst = []error{c.err}
			rr := h.do("POST", "/v1/chat/completions", "Bearer key-omp", textChat)
			if rr.Code != http.StatusOK || len(h.mgr.calls) != 2 || h.mgr.calls[1] != idBasalt+" client:omp" {
				t.Fatalf("code %d, calls %q; want inkling's answer", rr.Code, h.mgr.calls)
			}
			q := h.rec.reqs[len(h.rec.reqs)-1]
			if q.Recipe != idBasalt || q.PoolWhy == "" || !strings.HasPrefix(c.err.Error(), q.PoolWhy) || len(h.rec.reqs) != 1 {
				t.Fatalf("recorded %d requests, %s for %q", len(h.rec.reqs), q.Recipe, q.PoolWhy)
			}
		})
	}
}

// With vesta free on, no member here can start: the answer is the one any Pool gives.
func TestOrderPoolAnswers409WhenTheCardsAreHeld(t *testing.T) {
	h := orderHarness("")
	h.mgr.err = deploy.ErrHeld
	if rr := h.do("POST", "/v1/chat/completions", "Bearer key-omp", textChat); rr.Code != http.StatusConflict || len(h.mgr.calls) != 1 {
		t.Fatalf("code %d, calls %q", rr.Code, h.mgr.calls)
	}
}

func TestOrderPoolDecidesOnFitAndTheManagersLimits(t *testing.T) {
	for _, c := range []struct {
		name  string
		setup func(*harness)
		body  string
		want  string
		drop  string // the check that drops coder-3d in explain
	}{
		{"first does not fit", func(h *harness) {
			h.srv.deps.RecipeFit = func(r cookbook.Recipe) (bool, string) {
				return r.ID != idCoder, map[bool]string{true: "28.8 GiB free"}[r.ID == idCoder]
			}
		}, textChat, idBasalt, "fits"},
		{"first is not installed", func(h *harness) {
			h.srv.deps.RecipeFit = func(r cookbook.Recipe) (bool, string) {
				return true, map[bool]string{true: "not installed"}[r.ID == idCoder]
			}
		}, textChat, idBasalt, "fits"},
		{"first may not switch now", func(h *harness) { h.mgr.orderWait = map[string]string{idCoder: "it took the card at 10:00"} }, textChat, idBasalt, "order"},
		{"context", func(*harness) {}, chatOf(3 * 100_000), idBasalt, "context"},
		{"image", func(*harness) {}, imageChat, idBasalt, "vision"},
	} {
		t.Run(c.name, func(t *testing.T) {
			h := orderHarness(idBasalt)
			c.setup(h)
			h.do("POST", "/v1/chat/completions", "Bearer key-omp", c.body)
			if got := acquired(t, h); got != c.want {
				t.Fatalf("acquired %s, want %s", got, c.want)
			}
			rb, _ := parseRequest([]byte(c.body))
			n := needsOf(rb.object())
			rep := explainOf(t, h, explain.Request{Model: "auto", Shape: explain.Shape{PromptTokens: n.tokens, Images: n.images}})
			m := memberOf(t, rep, "coder-3d")
			if rep.Endpoint.Winner.Member != "inkling" || m.Standing != explain.StandingDropped || m.DroppedBy != c.drop {
				t.Fatalf("winner %+v, coder-3d %s by %q; want inkling, dropped by %s", rep.Endpoint.Winner, m.Standing, m.DroppedBy, c.drop)
			}
		})
	}
}

func TestExplainShowsTheOrder(t *testing.T) {
	h := orderHarness(idBasalt)
	rep := explainOf(t, h, explain.Request{Model: "auto"})
	if w := rep.Endpoint.Winner; w.Member != "coder-3d" || !w.Load {
		t.Fatalf("winner %+v, want coder-3d to load", w)
	}
	if c := checkOf(t, memberOf(t, rep, "coder-3d"), "order"); c.Verdict != explain.VerdictPrefer || !strings.Contains(c.Why, "ahead of the one that is loaded") {
		t.Fatalf("coder-3d order %+v", c)
	}
	if c := checkOf(t, memberOf(t, rep, "inkling"), "loaded"); c.Verdict != explain.VerdictPass {
		t.Fatalf("inkling loaded %+v: holding the card does not make it go first", c)
	}
	// A Pool as edited and not saved, without the Strategy, is decided as ever, and has no such check.
	plain := cookbook.Pool{Members: []cookbook.PoolMember{{Alias: "coder-3d"}, {Alias: "inkling"}}}
	rep = explainOf(t, h, explain.Request{Model: "auto", Pool: &plain})
	if rep.Endpoint.Winner.Member != "inkling" || slices.ContainsFunc(memberOf(t, rep, "coder-3d").Checks, func(c explain.Check) bool { return c.ID == "order" }) {
		t.Fatalf("without the Strategy: %+v", rep)
	}
}

// peerOf serves srv's endpoint as Host vicuna: h's own control routes are its explain, as in production.
func peerOf(t *testing.T, peer *harness) *httptest.Server {
	t.Helper()
	peer.srv.deps.Control = http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/pools/explain":
			var req explain.Request
			_ = json.NewDecoder(r.Body).Decode(&req)
			rep, err := peer.srv.Explain(r.Context(), req, true)
			if err != nil {
				http.Error(w, err.Error(), http.StatusBadRequest)
				return
			}
			_ = json.NewEncoder(w).Encode(rep)
		case "/ps":
			_ = json.NewEncoder(w).Encode(peer.mgr.Loaded())
		default:
			_, _ = w.Write([]byte(`{}`))
		}
	})
	ts := httptest.NewServer(peer.srv.Handler())
	t.Cleanup(ts.Close)
	return ts
}

// Both members on a peer: this Host asks for the first by order, the peer applies its own limits, and when the first
// fails there the request goes on to the second with no error for the Client.
func TestOrderPoolWithBothMembersOnAPeer(t *testing.T) {
	setup := func(t *testing.T) (here, there *harness) {
		up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { _, _ = w.Write([]byte(`{"choices":[]}`)) }))
		t.Cleanup(up.Close)
		there = poolHarness(idBasalt)
		there.mgr.status.URL = up.URL
		ts := peerOf(t, there)
		here = newHarnessWith("http://127.0.0.1:1", fakeFleet{
			peers:  []fleet.Peer{{Name: "vicuna", URL: ts.URL, Cards: []string{"rtx-5090-32gb"}}},
			tokens: map[string]string{"vicuna": "key-peer"}})
		here.srv.deps.Host.Cards = []string{"other-card"}
		here.srv.deps.Catalog = cookbook.NewLive(there.srv.deps.Catalog.Current())
		cat := *there.srv.deps.Catalog.Current()
		cat.Pools = map[string]cookbook.Pool{"auto": {Members: []cookbook.PoolMember{{Alias: "coder-3d"}, {Alias: "inkling"}}, Strategies: []string{"order"}}}
		here.srv.deps.Catalog = cookbook.NewLive(&cat)
		return here, there
	}
	t.Run("switches there", func(t *testing.T) {
		here, there := setup(t)
		rr := here.do("POST", "/v1/chat/completions", "Bearer key-omp", textChat)
		if rr.Code != http.StatusOK || len(there.mgr.calls) != 1 || there.mgr.calls[0] != idCoder+" client:peer-vicuna/omp in order" {
			t.Fatalf("code %d, the peer's calls %q", rr.Code, there.mgr.calls)
		}
	})
	t.Run("the first fails there", func(t *testing.T) {
		here, there := setup(t)
		there.mgr.failFirst = []error{errors.New("coder is failed: oom")}
		rr := here.do("POST", "/v1/chat/completions", "Bearer key-omp", textChat)
		if rr.Code != http.StatusOK || len(there.mgr.calls) != 2 || there.mgr.calls[1] != idBasalt+" client:peer-vicuna/omp" {
			t.Fatalf("code %d, the peer's calls %q", rr.Code, there.mgr.calls)
		}
	})
	t.Run("the peer's limits decide, for the request and for explain", func(t *testing.T) {
		here, there := setup(t)
		there.mgr.orderWait = map[string]string{idCoder: "it took the card at 10:00"}
		rep := explainOf(t, here, explain.Request{Model: "auto"})
		if m := memberOf(t, rep, "coder-3d"); rep.Endpoint.Winner.Member != "inkling" || m.DroppedBy != "order" || !strings.Contains(checkOf(t, m, "order").Why, "vicuna: it took the card") {
			t.Fatalf("explain %+v", rep)
		}
		here.do("POST", "/v1/chat/completions", "Bearer key-omp", textChat)
		if len(there.mgr.calls) != 1 || there.mgr.calls[0] != idBasalt+" client:peer-vicuna/omp" {
			t.Fatalf("the peer's calls %q, want inkling alone", there.mgr.calls)
		}
	})
	t.Run("neither can start there: the last one says why", func(t *testing.T) {
		here, there := setup(t)
		there.mgr.failFirst = []error{errors.New("first refusal")}
		there.mgr.err = deploy.ErrHeld
		rr := here.do("POST", "/v1/chat/completions", "Bearer key-omp", textChat)
		if rr.Code != http.StatusConflict || !strings.Contains(rr.Body.String(), "vesta free --release") {
			t.Fatalf("code %d %s, want the hold's own 409", rr.Code, rr.Body)
		}
	})
	t.Run("a member that is not installed there", func(t *testing.T) {
		here, there := setup(t)
		there.srv.deps.RecipeFit = func(r cookbook.Recipe) (bool, string) {
			return true, map[bool]string{true: "not installed on vicuna"}[r.ID == idCoder]
		}
		here.do("POST", "/v1/chat/completions", "Bearer key-omp", textChat)
		if len(there.mgr.calls) != 1 || !strings.HasPrefix(there.mgr.calls[0], idBasalt) {
			t.Fatalf("the peer's calls %q, want inkling alone", there.mgr.calls)
		}
	})
}

// A peer older than the Strategy is never asked to switch for it: the request goes to the member it has loaded.
func TestOrderPoolLeavesAnOlderPeersCardAlone(t *testing.T) {
	p := newFakePeer(t, idOther) // its explain has no order check
	h := fleetPoolHarness(t, p, "")
	cat := h.srv.deps.Catalog.Current()
	cat.Recipes = append(cat.Recipes, cookbook.Recipe{ID: "other-card/first", Card: "other-card", Engine: "basalt@0123456789ab"})
	cat.Aliases["first"] = "other-card/first"
	cat.Pools["auto"] = cookbook.Pool{Members: []cookbook.PoolMember{{Alias: "first"}, {Alias: "elsewhere"}}, Strategies: []string{"order"}}
	rep := explainOf(t, h, explain.Request{Model: "auto"})
	if c := checkOf(t, memberOf(t, rep, "first"), "order"); rep.Endpoint.Winner.Member != "elsewhere" || !strings.Contains(c.Why, "older than the order Strategy") || !rep.Peers[0].Answered {
		t.Fatalf("winner %+v, first's order %+v, peers %+v", rep.Endpoint.Winner, c, rep.Peers)
	}
	h.do("POST", "/v1/chat/completions", "Bearer key-omp", textChat)
	req, body := p.forwarded(t)
	if body["model"] != "elsewhere" || req.Header.Get(ifActiveHeader) != "1" || req.Header.Get(orderHeader) != "" {
		t.Fatalf("the peer got %v, If-Active %q, order %q", body["model"], req.Header.Get(ifActiveHeader), req.Header.Get(orderHeader))
	}
}

// Only a peer Host may ask by order: the header of any other Client does nothing.
func TestOrderHeaderIsForPeers(t *testing.T) {
	for key, want := range map[string]string{"Bearer key-peer": idBasalt + " client:peer-vicuna in order", "Bearer key-omp": idBasalt + " client:omp"} {
		h := newHarness("http://127.0.0.1:1")
		req := httptest.NewRequest("POST", "/v1/chat/completions", strings.NewReader(`{"model":"inkling","messages":[]}`))
		req.Header.Set("Authorization", key)
		req.Header.Set(orderHeader, "1")
		h.srv.Handler().ServeHTTP(httptest.NewRecorder(), req)
		if len(h.mgr.calls) != 1 || h.mgr.calls[0] != want {
			t.Errorf("%s: calls %q, want %q", key, h.mgr.calls, want)
		}
	}
}
