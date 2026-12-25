package endpoint

import (
	"context"
	"net/http"
	"slices"
	"strings"
	"testing"

	"github.com/vestahq/vesta/internal/cookbook"
	"github.com/vestahq/vesta/internal/cookbook/cookbooktest"
	"github.com/vestahq/vesta/internal/explain"
	"github.com/vestahq/vesta/internal/quota"
)

func explainOf(t *testing.T, h *harness, req explain.Request) explain.Reply {
	t.Helper()
	rep, err := h.srv.Explain(context.Background(), req, false)
	if err != nil {
		t.Fatalf("explain %+v: %v", req, err)
	}
	return rep
}

// order is the Reply's candidates as "member@host reason".
func orderOf(rep explain.Reply) []string {
	out := []string{}
	for _, s := range rep.Endpoint.Order {
		out = append(out, s.Member+"@"+s.Host+" "+s.Reason)
	}
	return out
}

func memberOf(t *testing.T, rep explain.Reply, name string) explain.Member {
	t.Helper()
	for _, m := range rep.Members {
		if m.Member == name {
			return m
		}
	}
	t.Fatalf("no member %q in %+v", name, rep.Members)
	return explain.Member{}
}

func checkOf(t *testing.T, m explain.Member, id string) explain.Check {
	t.Helper()
	for _, c := range m.Checks {
		if c.ID == id {
			return c
		}
	}
	t.Fatalf("member %s has no %q check: %+v", m.Member, id, m.Checks)
	return explain.Check{}
}

// Explain reads state and decides; nothing it does reaches a Deployment, the Store or a peer's engine. The Manager and
// the Store record every call a request would make, and the peer records every request it gets that is not a read.
func TestExplainChangesNothing(t *testing.T) {
	p := newFakePeer(t, idOther)
	h := fleetPoolHarness(t, p, idCoder)
	yes, no := true, false
	for _, req := range []explain.Request{
		{Model: "auto"},
		{Model: "auto", Fresh: true, Shape: explain.Shape{PromptTokens: 100_000, Tools: true, Effort: "high"}},
		{Model: "auto", Shape: explain.Shape{Images: 1}},
		{Model: "auto", WhatIf: &explain.WhatIf{CardTaken: true, Members: map[string]explain.MemberState{
			"coder-3d": {Loaded: &no}, "elsewhere": {Loaded: &yes, HostDown: true}}}},
		{Model: "auto", Pool: &cookbook.Pool{Members: []cookbook.PoolMember{{Alias: "elsewhere"}}, Strategies: []string{"step"}}},
		{Model: "elsewhere"},
		{Model: "coder-3d"},
		{Model: "nope"},
	} {
		explainOf(t, h, req)
	}
	if len(h.mgr.calls) != 0 || len(h.rec.reqs) != 0 || len(h.rec.steps) != 0 {
		t.Fatalf("explain acquired %v, recorded requests %v and steps %v", h.mgr.calls, h.rec.reqs, h.rec.steps)
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	if len(p.reqs) != 0 {
		t.Fatalf("explain sent the peer %d inference requests", len(p.reqs))
	}
}

// What explain says of a request is what resolve decides for it, in the same state: the same order and winner, or the
// same refusal.
func TestExplainOrderAndWinnerEqualResolve(t *testing.T) {
	bodies := map[string]string{
		"short":   textChat,
		"100k":    chatOf(3 * 100_000),
		"300k":    chatOf(3 * 300_000),
		"image":   imageChat,
		"tools":   `{"model":"auto","max_tokens":64,"tools":[{"type":"function"}],"messages":[{"role":"user","content":"hi"}]}`,
		"no tool": `{"model":"auto","max_tokens":4096,"messages":[{"role":"user","content":"hi"}]}`,
	}
	for _, setup := range []struct {
		name string
		h    func(t *testing.T, active string) *harness
	}{
		{"local", func(_ *testing.T, active string) *harness { return poolHarness(active) }},
		{"peer ready", func(t *testing.T, active string) *harness {
			return fleetPoolHarness(t, newFakePeer(t, idOther), active)
		}},
		{"peer idle", func(t *testing.T, active string) *harness { return fleetPoolHarness(t, newFakePeer(t, ""), active) }},
		{"peer lost card", func(t *testing.T, active string) *harness {
			p := newFakePeer(t, idOther)
			p.lost = []string{"0000:01:00.0"}
			return fleetPoolHarness(t, p, active)
		}},
	} {
		for _, active := range []string{"", idCoder, idBasalt, idOther} {
			for name, body := range bodies {
				t.Run(setup.name+"/"+active+"/"+name, func(t *testing.T) {
					h := setup.h(t, active)
					rb, err := parseRequest([]byte(body))
					if err != nil {
						t.Fatal(err)
					}
					cands, pool, _, _, rerr := h.srv.resolve(context.Background(), clientFrom(context.Background()), "auto", rb)
					n := needsOf(rb.object())
					// A fresh server: the peers' caches of the first must not answer the second.
					h2 := setup.h(t, active)
					rep := explainOf(t, h2, explain.Request{Model: "auto", Shape: explain.Shape{PromptTokens: n.tokens, Images: n.images, Tools: n.tools}})
					if (rerr != nil) != (rep.Endpoint.Error != nil) {
						t.Fatalf("resolve error %v, explain error %+v", rerr, rep.Endpoint.Error)
					}
					want := []string{}
					for _, c := range cands {
						want = append(want, memberName(c.target)+"@"+h.srv.explainStep(c, h.mgr).Host+" "+c.reason)
					}
					if got := orderOf(rep); !slices.Equal(got, want) {
						t.Fatalf("explain order %q, resolve %q", got, want)
					}
					if pool != "" && rerr == nil && (rep.Endpoint.Winner == nil || rep.Endpoint.Winner.Member+"@"+rep.Endpoint.Winner.Host+" "+rep.Endpoint.Winner.Reason != want[0]) {
						t.Fatalf("winner %+v, want %q", rep.Endpoint.Winner, want[0])
					}
				})
			}
		}
	}
}

// A request the Pool would refuse is a reply with the error it would get, not a failure of explain.
func TestExplainReportsTheRefusalARequestWouldGet(t *testing.T) {
	h := poolHarness("")
	h.srv.deps.Catalog.Current().Pools = cookbooktest.Pools(map[string][]string{"auto": {"coder-3d"}})
	rep := explainOf(t, h, explain.Request{Model: "auto", Shape: explain.Shape{Images: 1}})
	if e := rep.Endpoint.Error; e == nil || e.Status != http.StatusBadRequest || !strings.Contains(e.Text, "takes no images") || rep.Endpoint.Winner != nil {
		t.Fatalf("endpoint %+v, want a 400 naming images and no winner", rep.Endpoint)
	}
	m := memberOf(t, rep, "coder-3d")
	if m.Standing != explain.StandingDropped || m.DroppedBy != "vision" {
		t.Fatalf("coder-3d %+v, want dropped by vision", m)
	}
	if rep := explainOf(t, h, explain.Request{Model: "nope"}); rep.Endpoint.Error == nil || rep.Endpoint.Error.Status != http.StatusNotFound {
		t.Fatalf("an unknown model: %+v, want a 404 in the reply", rep.Endpoint)
	}
}

func TestExplainMembersAndTheirChecks(t *testing.T) {
	h := poolHarness(idBasalt) // inkling (256k, vision) holds the card; coder-3d is 64k
	rep := explainOf(t, h, explain.Request{Model: "auto", Shape: explain.Shape{PromptTokens: 100_000}})
	if rep.Kind != "pool" || rep.Needs.Tokens != 100_000 || rep.Endpoint.Winner.Member != "inkling" || rep.Endpoint.Winner.Reason != poolReady || rep.Endpoint.Winner.Load {
		t.Fatalf("reply %+v", rep)
	}
	ink, coder := memberOf(t, rep, "inkling"), memberOf(t, rep, "coder-3d")
	if ink.Standing != explain.StandingWinner || coder.Standing != explain.StandingDropped || coder.DroppedBy != "context" {
		t.Fatalf("inkling %s, coder-3d %s by %q", ink.Standing, coder.Standing, coder.DroppedBy)
	}
	if c := checkOf(t, ink, "loaded"); c.Verdict != explain.VerdictPrefer {
		t.Fatalf("inkling loaded: %+v", c)
	}
	if c := checkOf(t, coder, "context"); c.Verdict != explain.VerdictFail || !c.NeedsRequest {
		t.Fatalf("coder-3d context: %+v", c)
	}
	if rep.Unused == nil || len(rep.Unused) != 0 {
		t.Fatalf("unused %v, want none without an effort", rep.Unused)
	}
	if rep := explainOf(t, h, explain.Request{Model: "auto", Shape: explain.Shape{Effort: "high"}}); !slices.Equal(rep.Unused, []string{"effort"}) {
		t.Fatalf("unused %v, want effort", rep.Unused)
	}
}

// A member in a Group says which recipes load with it, so a client knows a "Group partner loaded" what-if means something
// for it; a member in none says nothing.
func TestExplainNamesTheGroupOfAMember(t *testing.T) {
	h := poolHarness(idBasalt)
	pool := func(groups map[string]cookbook.Group) explain.Reply {
		cat := testCatalog()
		cat.Launches["basalt"] = cookbook.Launch{ID: "basalt", Engine: "basalt", Ctx: 262144, Vision: true}
		cat.Launches["llamacpp-inkling"] = cookbook.Launch{ID: "llamacpp-inkling", Engine: "llama.cpp", Ctx: 65536}
		cat.Pools = cookbooktest.Pools(map[string][]string{"auto": {"coder-3d", "inkling"}})
		cat.Groups = groups
		h.srv.deps.Catalog = cookbook.NewLive(cat)
		return explainOf(t, h, explain.Request{Model: "auto"})
	}
	rep := pool(map[string]cookbook.Group{"pair": {Members: []string{"inkling", "coder-3d"}}})
	if ink, coder := memberOf(t, rep, "inkling"), memberOf(t, rep, "coder-3d"); !slices.Equal(ink.Group, []string{idCoder}) || !slices.Equal(coder.Group, []string{idBasalt}) {
		t.Fatalf("inkling's Group %v, coder-3d's %v", ink.Group, coder.Group)
	}
	if g := memberOf(t, pool(nil), "inkling").Group; len(g) != 0 {
		t.Fatalf("a member in no Group lists %v", g)
	}
}

// An Alias and a recipe are one candidate with their checks.
func TestExplainAnAliasIsOneCandidate(t *testing.T) {
	h := poolHarness(idCoder)
	rep := explainOf(t, h, explain.Request{Model: "inkling"})
	if rep.Kind != "alias" || len(rep.Members) != 1 || len(rep.Endpoint.Order) != 1 {
		t.Fatalf("reply %+v", rep)
	}
	m := rep.Members[0]
	if m.Recipe != idBasalt || !rep.Endpoint.Winner.Load || checkOf(t, m, "served").Verdict != explain.VerdictPass || checkOf(t, m, "loaded").Verdict != explain.VerdictInfo {
		t.Fatalf("member %+v winner %+v", m, rep.Endpoint.Winner)
	}
	if rep := explainOf(t, h, explain.Request{Model: idBasalt}); rep.Kind != "recipe" {
		t.Fatalf("kind %q, want recipe", rep.Kind)
	}
}

// pool replaces the Pool's entry for this explain only.
func TestExplainTakesAPoolAsEdited(t *testing.T) {
	h := poolHarness("")
	if rep := explainOf(t, h, explain.Request{Model: "auto"}); rep.Endpoint.Winner.Member != "coder-3d" {
		t.Fatalf("saved Pool: winner %+v", rep.Endpoint.Winner)
	}
	edited := cookbook.Pool{Members: []cookbook.PoolMember{{Alias: "inkling"}, {Alias: "coder-3d"}}}
	rep := explainOf(t, h, explain.Request{Model: "auto", Pool: &edited})
	if rep.Endpoint.Winner.Member != "inkling" || len(rep.Members) != 2 || rep.Members[0].Member != "inkling" {
		t.Fatalf("edited Pool: %+v", rep)
	}
	if got := h.srv.deps.Catalog.Current().Pools["auto"].Aliases(); !slices.Equal(got, []string{"coder-3d", "inkling"}) {
		t.Fatalf("the Host's Pool is now %v", got)
	}
	if rep := explainOf(t, h, explain.Request{Model: "fresh", Pool: &edited}); rep.Kind != "pool" || rep.Endpoint.Winner.Member != "inkling" {
		t.Fatalf("a Pool the Cookbook lacks: %+v", rep)
	}
}

func TestExplainWhatIfReadsAnotherStateAndChangesNothing(t *testing.T) {
	h := poolHarness(idCoder) // coder-3d holds the card
	yes, no := true, false
	if rep := explainOf(t, h, explain.Request{Model: "auto"}); rep.Endpoint.Winner.Member != "coder-3d" || rep.Endpoint.Winner.Reason != poolReady {
		t.Fatalf("real state: %+v", rep.Endpoint)
	}
	rep := explainOf(t, h, explain.Request{Model: "auto", WhatIf: &explain.WhatIf{Members: map[string]explain.MemberState{"inkling": {Loaded: &yes}, "coder-3d": {Loaded: &no}}}})
	if w := rep.Endpoint.Winner; w.Member != "inkling" || w.Reason != poolReady || w.Load {
		t.Fatalf("inkling loaded: %+v", rep.Endpoint)
	}
	rep = explainOf(t, h, explain.Request{Model: "auto", WhatIf: &explain.WhatIf{CardTaken: true, Members: map[string]explain.MemberState{"coder-3d": {Loaded: &no}}}})
	for _, name := range []string{"coder-3d", "inkling"} {
		if c := checkOf(t, memberOf(t, rep, name), "fits"); c.Verdict != explain.VerdictFail || !strings.Contains(c.Why, "outside Vesta") {
			t.Fatalf("%s fits with the card taken: %+v", name, c)
		}
	}
	rep = explainOf(t, h, explain.Request{Model: "auto", WhatIf: &explain.WhatIf{Members: map[string]explain.MemberState{"coder-3d": {HostDown: true, Loaded: &no}}}})
	if rep.Endpoint.Winner.Member != "inkling" {
		t.Fatalf("coder-3d's Host down: %+v", rep.Endpoint)
	}
	if st, _ := h.mgr.Active(); st.Recipe != idCoder {
		t.Fatalf("the card is now held by %q", st.Recipe)
	}
	_, err := h.srv.Explain(context.Background(), explain.Request{Model: "auto", WhatIf: &explain.WhatIf{Members: map[string]explain.MemberState{"stranger": {}}}}, false)
	if _, ok := err.(*explain.BadRequest); !ok {
		t.Fatalf("a member the Pool lacks: %v, want a BadRequest", err)
	}
}

func TestExplainMalformedRequests(t *testing.T) {
	h := poolHarness("")
	for name, c := range map[string]struct {
		req  explain.Request
		peer bool
	}{
		"no model":          {explain.Request{}, false},
		"negative tokens":   {explain.Request{Model: "auto", Shape: explain.Shape{PromptTokens: -1}}, false},
		"local from a user": {explain.Request{Model: "auto", Scope: "local"}, false},
		"unknown scope":     {explain.Request{Model: "auto", Scope: "world"}, true},
		"peer harness":      {explain.Request{Model: "auto", Client: explain.Client{Harness: "peer"}}, false},
		"unknown client":    {explain.Request{Model: "auto", Client: explain.Client{Name: "ghost"}}, false},
		"role without who":  {explain.Request{Model: "auto", Client: explain.Client{Role: "default"}}, false},
		"role not claimed":  {explain.Request{Model: "auto", Client: explain.Client{Harness: "omp", Role: "default"}}, false},
	} {
		_, err := h.srv.Explain(context.Background(), c.req, c.peer)
		if _, ok := err.(*explain.BadRequest); !ok {
			t.Errorf("%s: %v, want a BadRequest", name, err)
		}
	}
	if _, err := h.srv.Explain(context.Background(), explain.Request{Model: "auto", Scope: "local", Client: explain.Client{Harness: "peer"}}, true); err != nil {
		t.Errorf("a peer's local explain: %v", err)
	}
}

// With a Role the reply has the Role's Choice and the Provider members' checks, and what_if moves a Plan ahead of Pace.
func TestExplainAProviderMemberAndTheRolesChoice(t *testing.T) {
	h := rolesHarness(t, quota.EffectFirst)
	req := explain.Request{Model: "default", Client: explain.Client{Harness: "omp", Role: "default"}}
	rep := explainOf(t, h, req)
	if rep.Choice == nil || rep.Choice.Model != "anthropic/opus" || rep.Choice.Member != "max:opus" {
		t.Fatalf("choice %+v", rep.Choice)
	}
	opus := memberOf(t, rep, "max:opus")
	if opus.Kind != explain.KindProvider || opus.Standing != explain.StandingKept || checkOf(t, opus, "plan_held").Verdict != explain.VerdictPass ||
		checkOf(t, opus, "pace").Verdict != explain.VerdictPass || checkOf(t, opus, "endpoint").Verdict != explain.VerdictInfo {
		t.Fatalf("opus %+v", opus)
	}
	if w := rep.Endpoint.Winner; w == nil || w.Member != "inkling" {
		t.Fatalf("the endpoint never answers with a Provider model: %+v", rep.Endpoint)
	}
	req.WhatIf = &explain.WhatIf{Members: map[string]explain.MemberState{"max:opus": {PlanOverPace: true}}}
	rep = explainOf(t, h, req)
	opus = memberOf(t, rep, "max:opus")
	if opus.Standing != explain.StandingDropped || opus.DroppedBy != "pace" || rep.Choice.Model != "vesta/inkling" || len(rep.Choice.Skipped) != 2 {
		t.Fatalf("over Pace: opus %+v, choice %+v", opus, rep.Choice)
	}
	if rep := explainOf(t, h, explain.Request{Model: "default", Client: explain.Client{Harness: "claude-code"}}); checkOf(t, memberOf(t, rep, "max:opus"), "plan_held").Verdict != explain.VerdictFail {
		t.Fatalf("a Harness that does not hold the Plan: %+v", rep.Members)
	}
	if rep := explainOf(t, h, explain.Request{Model: "default", Client: explain.Client{Name: "omp"}}); checkOf(t, memberOf(t, rep, "max:opus"), "plan_held").Verdict != explain.VerdictPass {
		t.Fatalf("a client's name stands for its Harness: %+v", rep.Members)
	}
}

// A member on a peer takes the peer's own Fit and Loaded, from a scope-local explain; an older peer leaves it unknown.
func TestExplainAsksThePeerForItsMembers(t *testing.T) {
	p := newFakePeer(t, idOther)
	p.explainFits = "needs 20 GiB, 4 free"
	h := fleetPoolHarness(t, p, "")
	rep := explainOf(t, h, explain.Request{Model: "auto"})
	el := memberOf(t, rep, "elsewhere")
	if c := checkOf(t, el, "fits"); c.Verdict != explain.VerdictFail || c.Source != "vicuna" || c.Why != "needs 20 GiB, 4 free" {
		t.Fatalf("fits %+v", c)
	}
	if c := checkOf(t, el, "loaded"); c.Source != "vicuna" || c.Verdict != explain.VerdictPrefer {
		t.Fatalf("loaded %+v", c)
	}
	if r := p.explainReq.Load(); p.explained.Load() != 1 || r.Scope != "local" || r.Model != "elsewhere" {
		t.Fatalf("the peer was asked %d times: %+v", p.explained.Load(), r)
	}
	if len(rep.Peers) != 1 || rep.Peers[0].Host != "vicuna" || !slices.Contains(rep.Peers[0].Asked, "explain") || !rep.Peers[0].Answered {
		t.Fatalf("peers %+v", rep.Peers)
	}

	p2 := newFakePeer(t, idOther)
	p2.explainStatus = http.StatusNotFound
	rep = explainOf(t, fleetPoolHarness(t, p2, ""), explain.Request{Model: "auto"})
	if c := checkOf(t, memberOf(t, rep, "elsewhere"), "fits"); c.Verdict != explain.VerdictUnknown || c.Source != "" {
		t.Fatalf("an older peer: fits %+v", c)
	}
	if !slices.ContainsFunc(rep.Notes, func(n string) bool { return strings.Contains(n, "older than explain") }) {
		t.Fatalf("notes %q", rep.Notes)
	}

	// Alone on this Host, or with the Fleet off, no peer is read or asked.
	p3 := newFakePeer(t, idOther)
	h3 := fleetPoolHarness(t, p3, "")
	no := false
	rep = explainOf(t, h3, explain.Request{Model: "auto", Fleet: &no})
	if p3.psCalls.Load() != 0 || p3.explained.Load() != 0 || len(rep.Peers) != 0 || rep.Scope != "local" || rep.Endpoint.Winner.Member != "coder-3d" {
		t.Fatalf("fleet off: ps %d, explain %d, %+v", p3.psCalls.Load(), p3.explained.Load(), rep)
	}
}

// The peers' state comes from the caches a request uses, unless fresh asks again.
func TestExplainReadsThePeersCachedStateUnlessFresh(t *testing.T) {
	p := newFakePeer(t, idOther)
	h := fleetPoolHarness(t, p, "")
	explainOf(t, h, explain.Request{Model: "auto"})
	explainOf(t, h, explain.Request{Model: "auto"})
	if n := p.psCalls.Load(); n != 1 {
		t.Fatalf("cached: the peer's /ps was read %d times, want once", n)
	}
	rep := explainOf(t, h, explain.Request{Model: "auto", Fresh: true})
	if n := p.psCalls.Load(); n != 2 {
		t.Fatalf("fresh: the peer's /ps was read %d times in all, want 2", n)
	}
	if rep.Peers[0].AgeMS != 0 {
		t.Fatalf("a fresh read has age %d", rep.Peers[0].AgeMS)
	}
	// A fresh read is not remembered in place of the cache a request reads.
	p.holds = ""
	explainOf(t, h, explain.Request{Model: "auto"})
	if n := p.psCalls.Load(); n != 2 {
		t.Fatalf("the cache was replaced by a fresh read: %d reads", n)
	}
}
