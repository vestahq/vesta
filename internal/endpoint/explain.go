package endpoint

import (
	"cmp"
	"context"
	"fmt"
	"maps"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/vestahq/vesta/internal/clients"
	"github.com/vestahq/vesta/internal/cookbook"
	"github.com/vestahq/vesta/internal/deploy"
	"github.com/vestahq/vesta/internal/explain"
	"github.com/vestahq/vesta/internal/fleet"
	"github.com/vestahq/vesta/internal/peerapi"
	"github.com/vestahq/vesta/internal/quota"
	"github.com/vestahq/vesta/internal/roles"
)

// explainRoute is the control route a Host sends a peer to read what the peer alone says of a member.
const explainRoute = peerapi.ControlPrefix + "/pools/explain"

// Explain is the dry run of a request (ADR 0022): where a request of req's shape would go now, member by member and
// check by check, as the endpoint's decision makes it, and for a Client's Role what the Role would choose. It reads
// this Host's state and the peers' cached or fresh one, and may read what a scenario (req.WhatIf) says instead of
// them. It never starts, stops or loads a Deployment, never takes the card, never writes a Request, Step, event or
// file and never sends inference to an engine or a peer: it decides over read-only views (cardReader, stateView), and
// its only effects are on the peers' read caches. peer is true for a call a peer Host forwarded, which alone may ask
// for scope "local". A request the Pool would refuse is no error here: the Reply's endpoint.error says so.
func (s *Server) Explain(ctx context.Context, req explain.Request, peer bool) (explain.Reply, error) {
	if req.Model == "" {
		return explain.Reply{}, explain.Badf("model is required")
	}
	sh := req.Shape
	if sh.PromptTokens < 0 || sh.ReplyTokens < 0 || sh.Images < 0 {
		return explain.Reply{}, explain.Badf("shape: tokens and images are not negative")
	}
	local := req.Scope == explain.ScopeLocal
	switch {
	case req.Scope != "" && !local:
		return explain.Reply{}, explain.Badf("scope must be %q or absent", explain.ScopeLocal)
	case local && !peer:
		return explain.Reply{}, explain.Badf("scope %q is for a peer Host's call", explain.ScopeLocal)
	}
	client, err := s.explainClient(req.Client, peer)
	if err != nil {
		return explain.Reply{}, err
	}
	noPeers := local || (req.Fleet != nil && !*req.Fleet)

	cat := s.deps.Catalog.Current()
	if req.Pool != nil {
		c := *cat
		c.Pools = maps.Clone(cat.Pools)
		if c.Pools == nil {
			c.Pools = map[string]cookbook.Pool{}
		}
		c.Pools[req.Model] = *req.Pool
		cat = &c
	}
	n := needs{tokens: sh.PromptTokens + sh.ReplyTokens, images: sh.Images, tools: sh.Tools}
	rep := explain.Reply{Host: s.deps.Host.Name, At: time.Now().UTC().Format(time.RFC3339), Pool: req.Model, Scope: "fleet",
		Needs:   explain.Needs{Tokens: n.tokens, Images: n.images > 0, Tools: n.tools, Class: string(roles.Classify(roles.Shape{Tools: n.tools, Tokens: n.tokens}))},
		Unused:  []string{},
		Members: []explain.Member{}, Peers: []explain.PeerRead{},
		Notes: []string{"tokens are the shape's, as given: a real request estimates them high from its characters"}}
	if noPeers {
		rep.Scope = "local"
	}
	if sh.Effort != "" {
		rep.Unused = append(rep.Unused, "effort")
	}
	_, isPool := cat.Pools[req.Model]
	switch {
	case isPool:
		rep.Kind = "pool"
	case cat.Aliases[req.Model] != "":
		rep.Kind = "alias"
	default:
		rep.Kind = "recipe"
	}

	var peers []fleet.Peer
	if !noPeers {
		peers = fleet.PeersOf(s.deps.Fleet)
	}
	reads := &peerReads{m: map[string]*explain.PeerRead{}}
	state, err := s.explainState(cat, req, peers, reads)
	if err != nil {
		return explain.Reply{}, err
	}

	rec := &recorder{}
	in := poolIn{client: client, model: req.Model, needs: n, cards: state.cards, cat: cat, view: state.view, noPeers: noPeers}
	cands, _, _, _, derr := s.decide(ctx, in, rec)
	if derr != nil {
		status, msg := s.resolveStatus(derr, client, req.Model)
		if status == 404 && msg == "" {
			msg = fmt.Sprintf("unknown model %q", req.Model)
		}
		rep.Endpoint.Error = &explain.Error{Status: status, Text: msg}
	}
	rep.Endpoint.Order = []explain.Step{}
	for _, c := range cands {
		rep.Endpoint.Order = append(rep.Endpoint.Order, s.explainStep(c, state.cards))
	}
	if len(rep.Endpoint.Order) > 0 {
		rep.Endpoint.Winner = &rep.Endpoint.Order[0]
	}

	byMember := map[string][]explain.Check{}
	hostOf := map[string]string{}
	for _, ck := range rec.checks {
		byMember[ck.Member] = putCheck(byMember[ck.Member], explain.Check{ID: ck.ID, Strategy: ck.Strategy, Verdict: ck.Verdict,
			NeedsRequest: ck.NeedsRequest, Why: ck.Why})
		hostOf[ck.Member] = cmp.Or(ck.Host, s.deps.Host.Name)
	}
	standing := func(alias string) string {
		i := slices.IndexFunc(cands, func(c candidate) bool { return memberName(c.target) == alias })
		switch {
		case i == 0:
			return explain.StandingWinner
		case i == 1:
			return explain.StandingNext
		case i > 1:
			return explain.StandingStandby
		}
		return explain.StandingDropped
	}
	aliasMember := func(alias string) explain.Member {
		m := explain.Member{Member: alias, Kind: explain.KindAlias, Host: hostOf[alias], Recipe: cat.Aliases[alias], Standing: standing(alias),
			Checks: byMember[alias]}
		if m.Checks == nil {
			why := "no Host of the Fleet serves it"
			if noPeers {
				why = "this Host does not serve it"
			}
			m.Checks = []explain.Check{{ID: checkServed, Strategy: roles.StrategyServed, Verdict: explain.VerdictFail, Why: why}}
		}
		if m.Standing == explain.StandingDropped {
			for _, ck := range m.Checks {
				if ck.Verdict == explain.VerdictFail {
					m.DroppedBy = ck.ID
					break
				}
			}
		}
		return m
	}

	var choice *roles.Choice
	if role := req.Client.Role; role != "" {
		st := &roles.StepRequest{Shape: roles.Shape{Tools: n.tools, Tokens: n.tokens},
			Evidence: func(p string) map[string]roles.MemberEvidence { return s.stepEvidence(cat, p) }}
		c, ok := roles.DecideStep(cat, state.plans(s.planStates(ctx)), client.Harness, role, st)
		if !ok {
			return explain.Reply{}, explain.Badf("the Cookbook claims no Role %s of %s", role, client.Harness)
		}
		choice = &c
		ch := &explain.Choice{Harness: c.Harness, Role: c.Role, Member: c.Member, Model: c.Model, Why: c.Why, Skipped: []explain.Skip{},
			Class: c.Class, StepDropped: c.StepDropped}
		for _, sk := range c.Skipped {
			ch.Skipped = append(ch.Skipped, explain.Skip{Member: sk.Member, Why: sk.Why})
		}
		rep.Choice = ch
	}

	if isPool {
		p := cat.Pools[req.Model]
		plans := state.plans(s.planStates(ctx))
		byPlan := map[string]quota.PlanState{}
		for _, ps := range plans {
			byPlan[ps.Name] = ps
		}
		for _, pm := range p.Members {
			if pm.Alias != "" {
				rep.Members = append(rep.Members, aliasMember(pm.Alias))
				continue
			}
			rep.Members = append(rep.Members, providerMember(pm, p, cat, client.Harness, byPlan[pm.Plan], choice))
		}
	} else {
		name := req.Model
		if len(cands) > 0 {
			name = memberName(cands[0].target)
		} else if rec.checks != nil {
			name = rec.checks[0].Member
		}
		m := aliasMember(name)
		m.Member = req.Model
		if len(cands) > 0 {
			m.Recipe = cands[0].target.Offer.Recipe.ID
		}
		rep.Members = append(rep.Members, m)
	}

	for i := range rep.Members {
		if rep.Members[i].Kind == explain.KindAlias {
			rep.Members[i].Group = cat.GroupPartners(rep.Members[i].Recipe)
		}
	}

	if !noPeers && derr == nil {
		s.askPeers(ctx, req, peers, cands, &rep, reads)
	}
	rep.Peers = reads.list()
	return rep, nil
}

// explainClient is the Client the decision is made for: the one a name stands for, or a Harness.
func (s *Server) explainClient(c explain.Client, peer bool) (clients.Client, error) {
	out := clients.Client{Name: c.Name, Harness: c.Harness}
	if c.Name != "" {
		list := s.deps.Keys.List() // once: the order of a second call may differ
		i := slices.IndexFunc(list, func(k clients.Client) bool { return k.Name == c.Name })
		if i < 0 {
			return out, explain.Badf("client %q is not a known Client", c.Name)
		}
		known := list[i]
		if c.Harness != "" && c.Harness != known.Harness {
			return out, explain.Badf("client %q is a %s, not a %s", c.Name, known.Harness, c.Harness)
		}
		out.Harness = known.Harness
	}
	switch {
	case out.Harness == "peer" && !peer:
		return out, explain.Badf("the peer Harness is for a peer Host's call")
	case c.Role != "" && out.Harness == "":
		return out, explain.Badf("a role needs a Harness or a client name")
	}
	return out, nil
}

// explainStep is candidate c as the Reply tells it.
func (s *Server) explainStep(c candidate, cards cardReader) explain.Step {
	st := explain.Step{Member: memberName(c.target), Host: s.deps.Host.Name, Reason: c.reason, Forward: c.target.Peer != nil}
	if p := c.target.Peer; p != nil {
		st.Host = p.Name
	}
	switch {
	case c.reason == poolReady:
	case c.reason == "" && c.target.Peer != nil:
		// A model asked for by name on a peer: the peer decides whether it loads.
	case c.reason == "":
		st.Load = !slices.ContainsFunc(cards.Loaded(), func(d deploy.Status) bool { return d.Recipe == c.target.Offer.Recipe.ID })
	default:
		st.Load = true
	}
	return st
}

// putCheck adds c to checks, in place of an earlier check with its id: a test the decision made twice, once in
// general and once with what it learned, says the later.
func putCheck(checks []explain.Check, c explain.Check) []explain.Check {
	if i := slices.IndexFunc(checks, func(o explain.Check) bool { return o.ID == c.ID }); i >= 0 {
		checks[i] = c
		return checks
	}
	return append(checks, c)
}

// planCheckIDs are the ids of the Provider checks, by the Strategy that makes them.
var planCheckIDs = map[string]string{
	roles.StrategyCeiling: "ceiling", roles.StrategyQuota: "quota", roles.StrategyPace: "pace",
	roles.StrategySurplus: "surplus", roles.StrategyReserve: "reserve",
}

// providerMember is a Provider member of a Pool as the Reply tells it: its Plan held by the Harness, each Plan
// Strategy's check, and, when the Harness's Role chose, the step Strategy's. The endpoint never answers with it.
func providerMember(pm cookbook.PoolMember, p cookbook.Pool, cat *cookbook.Catalog, harness string, st quota.PlanState, choice *roles.Choice) explain.Member {
	m := explain.Member{Member: pm.String(), Kind: explain.KindProvider, Plan: pm.Plan, Standing: explain.StandingKept}
	held := func(v, why string) {
		m.Checks = append(m.Checks, explain.Check{ID: "plan_held", Strategy: roles.StrategyPlanHeld, Verdict: v, Why: why})
	}
	switch {
	case harness == "":
		held(explain.VerdictInfo, "no Harness named: plan "+pm.Plan+" is held by "+strings.Join(cat.Plans[pm.Plan].Harnesses, ", "))
	case cat.Plans[pm.Plan].Holds(harness):
		held(explain.VerdictPass, "held by "+harness)
	default:
		held(explain.VerdictFail, harness+" does not hold plan "+pm.Plan)
	}
	for _, c := range roles.Checks(pm, p, st) {
		v := explain.VerdictPass
		if !c.Keep {
			v = explain.VerdictFail
		}
		m.Checks = append(m.Checks, explain.Check{ID: planCheckIDs[c.Strategy], Strategy: c.Strategy, Verdict: v, Why: c.Why})
	}
	if choice != nil {
		if i := slices.IndexFunc(choice.Skipped, func(sk roles.Skip) bool {
			return sk.Member == pm.String() && strings.HasPrefix(sk.Why, "step Strategy")
		}); i >= 0 {
			m.Checks = append(m.Checks, explain.Check{ID: checkStep, Strategy: "Step", Verdict: explain.VerdictFail, NeedsRequest: true, Why: choice.Skipped[i].Why})
		}
	}
	m.Checks = append(m.Checks, explain.Check{ID: "endpoint", Strategy: "Endpoint", Verdict: explain.VerdictInfo,
		Why: "a Provider model is called by the Harness, never by the endpoint"})
	for _, c := range m.Checks {
		if c.Verdict == explain.VerdictFail {
			m.Standing, m.DroppedBy = explain.StandingDropped, c.ID
			break
		}
	}
	return m
}

// peerReads is what the decision read of each peer, for the Reply.
type peerReads struct {
	mu    sync.Mutex
	m     map[string]*explain.PeerRead
	names []string
}

// note records one read of peer: what, whether the peer answered, how old the state read was.
func (r *peerReads) note(peer, what string, answered bool, age time.Duration) {
	r.mu.Lock()
	defer r.mu.Unlock()
	pr := r.m[peer]
	if pr == nil {
		pr = &explain.PeerRead{Host: peer, Asked: []string{}, Answered: true}
		r.m[peer] = pr
		r.names = append(r.names, peer)
	}
	if !slices.Contains(pr.Asked, what) {
		pr.Asked = append(pr.Asked, what)
	}
	pr.Answered = pr.Answered && answered
	pr.AgeMS = max(pr.AgeMS, age.Milliseconds())
}

func (r *peerReads) list() []explain.PeerRead {
	r.mu.Lock()
	defer r.mu.Unlock()
	out := make([]explain.PeerRead, 0, len(r.names))
	for _, n := range slices.Sorted(slices.Values(r.names)) {
		out = append(out, *r.m[n])
	}
	return out
}

// explainView is the state an explain decides over: the card as a reader, the rest as a stateView, and the Plans'
// states a scenario changes.
type explainView struct {
	cards cardReader
	view  *stateView
	// plans returns states with the scenario's Plans ahead of Pace.
	plans func([]quota.PlanState) []quota.PlanState
}

// viewCards is a card a scenario describes: the Deployments it says hold it.
type viewCards struct{ loaded []deploy.Status }

func (c viewCards) Loaded() []deploy.Status { return c.loaded }
func (c viewCards) Active() (deploy.Status, bool) {
	if len(c.loaded) == 0 {
		return deploy.Status{}, false
	}
	return c.loaded[0], true
}

// explainState builds the state view of req: the Host's and peers' own, read through the caches (or afresh), with the
// scenario's overrides on top. A scenario that names a member the model lacks is a BadRequest.
func (s *Server) explainState(cat *cookbook.Catalog, req explain.Request, peers []fleet.Peer, reads *peerReads) (explainView, error) {
	live := s.liveView()
	ready, cards, says := live.peerReady, live.peerCards, live.peerSays
	if req.Fresh {
		ready, cards, says = s.peerReadyFresh, s.peerCardsFresh, s.peerSaysFresh
	}
	base := *live
	base.peerReady = func(ctx context.Context, ps []fleet.Peer) map[string]map[string]bool {
		out := ready(ctx, ps)
		for _, p := range ps {
			_, answered := out[p.Name]
			age := time.Duration(0)
			if !req.Fresh {
				age = s.psAge(p.Name)
			}
			reads.note(p.Name, "ps", answered, age)
		}
		return out
	}
	base.peerCards = func(ctx context.Context, p fleet.Peer) cardState {
		age := time.Duration(0)
		if !req.Fresh {
			age = s.cardsAge(p.Name)
		}
		reads.note(p.Name, "status", true, age)
		return cards(ctx, p)
	}
	base.peerSays = func(ctx context.Context, members []fleet.Target) map[string]memberSay {
		ages := map[string]time.Duration{}
		for _, m := range members {
			if !req.Fresh {
				ages[memberKey(m)] = s.sayAge(m)
			}
		}
		out := says(ctx, members)
		for _, m := range members {
			reads.note(m.Peer.Name, "explain", out[memberKey(m)].known || out[memberKey(m)].older, ages[memberKey(m)])
		}
		return out
	}
	ev := explainView{cards: s.deps.Manager, view: &base, plans: func(ps []quota.PlanState) []quota.PlanState { return ps }}
	w := req.WhatIf
	if w == nil {
		return ev, nil
	}

	pool, isPool := cat.Pools[req.Model]
	names := map[string]bool{}
	plansOver := map[string]bool{}
	if isPool {
		for _, m := range pool.Members {
			names[m.String()] = true
		}
	} else {
		names[req.Model] = true
	}
	loaded := slices.Clone(s.deps.Manager.Loaded())
	hostDown := map[string]bool{} // recipe ID of a member here whose Host is down
	peerDown := map[string]bool{}
	peerReady := map[string]map[string]bool{} // peer -> recipe -> Ready, as the scenario says
	for _, name := range slices.Sorted(maps.Keys(w.Members)) {
		if !names[name] {
			return ev, explain.Badf("what_if names %q, which is no member of %q", name, req.Model)
		}
		st := w.Members[name]
		var pm cookbook.PoolMember
		if isPool {
			pm = pool.Members[slices.IndexFunc(pool.Members, func(m cookbook.PoolMember) bool { return m.String() == name })]
		}
		if st.PlanOverPace {
			if pm.Plan == "" {
				return ev, explain.Badf("what_if: plan_over_pace is for a Provider member, and %q is not one", name)
			}
			plansOver[pm.Plan] = true
		}
		if pm.Plan != "" {
			continue
		}
		tgt, err := fleet.Route(cat, s.deps.Host.Cards, peers, name)
		if err != nil {
			continue // not served anywhere: nothing of its state to change
		}
		id := tgt.Offer.Recipe.ID
		if p := tgt.Peer; p != nil {
			if peerReady[p.Name] == nil {
				peerReady[p.Name] = map[string]bool{}
			}
			if st.Loaded != nil {
				peerReady[p.Name][id] = *st.Loaded
			}
			if st.GroupPartnerLoaded {
				for _, partner := range cat.GroupPartners(id) {
					peerReady[p.Name][partner] = true
				}
			}
			if st.HostDown {
				peerDown[p.Name] = true
			}
			continue
		}
		if st.Loaded != nil {
			loaded = slices.DeleteFunc(loaded, func(d deploy.Status) bool { return d.Recipe == id })
			if *st.Loaded {
				loaded = append(loaded, deploy.Status{Name: "what-if", Recipe: id, Alias: name, State: deploy.Ready})
			}
		}
		if st.GroupPartnerLoaded {
			for _, partner := range cat.GroupPartners(id) {
				if !slices.ContainsFunc(loaded, func(d deploy.Status) bool { return d.Recipe == partner }) {
					loaded = append(loaded, deploy.Status{Name: "what-if", Recipe: partner, State: deploy.Ready})
				}
			}
		}
		if st.HostDown {
			hostDown[id] = true
		}
	}
	ev.cards = viewCards{loaded: loaded}
	realFit := base.fit
	ev.view = &stateView{
		fit: func(r cookbook.Recipe) (bool, string) {
			switch {
			case hostDown[r.ID]:
				return false, "this Host is down (what-if)"
			case w.CardTaken && !slices.ContainsFunc(loaded, func(d deploy.Status) bool { return d.Recipe == r.ID }):
				return false, "something outside Vesta holds this Host's card (what-if)"
			}
			return realFit(r)
		},
		peerReady: func(ctx context.Context, ps []fleet.Peer) map[string]map[string]bool {
			out := base.peerReady(ctx, ps)
			for peer, set := range peerReady {
				if out[peer] == nil {
					out[peer] = map[string]bool{}
				}
				maps.Copy(out[peer], set)
			}
			return out
		},
		order: base.order,
		peerSays: func(ctx context.Context, members []fleet.Target) map[string]memberSay {
			out := base.peerSays(ctx, members)
			for _, m := range members {
				if set, ok := peerReady[m.Peer.Name]; ok {
					if holds, ok := set[m.Offer.Recipe.ID]; ok {
						say := out[memberKey(m)]
						say.holds = holds
						out[memberKey(m)] = say
					}
				}
			}
			return out
		},
		peerCards: func(ctx context.Context, p fleet.Peer) cardState {
			if peerDown[p.Name] {
				return cardState{Unusable: "this Host is down (what-if)"}
			}
			return base.peerCards(ctx, p)
		},
	}
	if len(plansOver) > 0 {
		ev.plans = func(ps []quota.PlanState) []quota.PlanState {
			out := slices.Clone(ps)
			for plan := range plansOver {
				i := slices.IndexFunc(out, func(s quota.PlanState) bool { return s.Name == plan })
				if i < 0 {
					out = append(out, quota.PlanState{Name: plan})
					i = len(out) - 1
				}
				if out[i].Effect != quota.EffectOut {
					out[i].Effect, out[i].Why = quota.EffectGiveWay, "ahead of Pace (what-if)"
				}
			}
			return out
		}
	}
	return ev, nil
}

// psAge is how long ago peer name's cached /ps was read; 0 when none is.
func (s *Server) psAge(name string) time.Duration {
	s.psMu.Lock()
	defer s.psMu.Unlock()
	if e := s.ps[name]; e != nil && !e.until.IsZero() {
		return max(0, peerPSTTL-time.Until(e.until))
	}
	return 0
}

// sayAge is how long ago what m's peer says of it was read; 0 when it is not remembered.
func (s *Server) sayAge(m fleet.Target) time.Duration {
	s.saysMu.Lock()
	defer s.saysMu.Unlock()
	if e, ok := s.says[memberKey(m)]; ok {
		if left := time.Until(e.until); left > 0 {
			return peerPSTTL - left
		}
	}
	return 0
}

// cardsAge is how long ago peer name's cached /status was read; 0 when none is.
func (s *Server) cardsAge(name string) time.Duration {
	s.cardsMu.Lock()
	defer s.cardsMu.Unlock()
	if c, ok := s.cards[name]; ok {
		return max(0, peerCardsTTL-time.Until(c.until))
	}
	return 0
}

// peerReadyFresh is peerActive without the cache: it reads each peer's /ps now and remembers nothing, so a Pool request
// that follows still reads the cache.
func (s *Server) peerReadyFresh(ctx context.Context, peers []fleet.Peer) map[string]map[string]bool {
	out := map[string]map[string]bool{}
	var mu sync.Mutex
	var wg sync.WaitGroup
	for _, p := range peers {
		wg.Go(func() {
			held, err := s.fetchPS(ctx, p)
			if err != nil {
				return
			}
			mu.Lock()
			out[p.Name] = held
			mu.Unlock()
		})
	}
	wg.Wait()
	return out
}

// peerCardsFresh is peerCards without the cache; a peer that does not answer reports cards that work, as there.
func (s *Server) peerCardsFresh(ctx context.Context, p fleet.Peer) cardState {
	st, err := s.peerStatusCards(ctx, p)
	if err != nil {
		return cardState{}
	}
	return st
}

// askPeers asks each peer that serves a member in order for what it alone says of it: its Fit and whether the member
// holds its card (POST /control/pools/explain with scope "local", the Alias and the shape), at once and within
// peerStateTimeout, and merges the two checks into the member with the peer as their source. A member whose state the
// scenario sets is not asked: the scenario speaks for it. A peer that is older than explain, or does not answer, leaves
// the member as it is, with a note.
func (s *Server) askPeers(ctx context.Context, req explain.Request, peers []fleet.Peer, cands []candidate, rep *explain.Reply, reads *peerReads) {
	type ask struct {
		member int
		peer   fleet.Peer
		alias  string
	}
	var asks []ask
	for _, c := range cands {
		p := c.target.Peer
		if p == nil {
			continue
		}
		alias := memberName(c.target)
		if _, set := req.WhatIf.Member(alias); set {
			continue
		}
		i := slices.IndexFunc(rep.Members, func(m explain.Member) bool {
			return m.Kind == explain.KindAlias && (m.Member == alias || (rep.Kind != "pool" && m.Recipe == c.target.Offer.Recipe.ID))
		})
		if i >= 0 && !slices.ContainsFunc(asks, func(a ask) bool { return a.member == i }) {
			asks = append(asks, ask{i, *p, alias})
		}
	}
	replies := make([]*explain.Reply, len(asks))
	errs := make([]error, len(asks))
	var wg sync.WaitGroup
	for i, a := range asks {
		wg.Go(func() {
			body := explain.Request{Model: a.alias, Shape: req.Shape, Client: explain.Client{Harness: "peer"}, Scope: explain.ScopeLocal}
			var r explain.Reply
			if err := s.peers.PostJSON(ctx, a.peer, s.deps.Fleet.Token, explainRoute, body, peerStateTimeout, &r); err != nil {
				errs[i] = err
				return
			}
			replies[i] = &r
		})
	}
	wg.Wait()
	for i, a := range asks {
		reads.note(a.peer.Name, "explain", errs[i] == nil, 0)
		if errs[i] != nil {
			bucket, why := peerapi.Classify(errs[i])
			if bucket == peerapi.BucketOutdated {
				rep.Notes = append(rep.Notes, a.peer.Name+" is older than explain: its Fit of "+a.alias+" stays unknown")
			} else {
				rep.Notes = append(rep.Notes, fmt.Sprintf("%s did not answer for %s: %s", a.peer.Name, a.alias, why))
			}
			continue
		}
		if len(replies[i].Members) == 0 {
			continue
		}
		m := &rep.Members[a.member]
		for _, c := range replies[i].Members[0].Checks {
			if c.ID == checkFits || c.ID == checkLoaded {
				c.Source = a.peer.Name
				m.Checks = putCheck(m.Checks, c)
			}
		}
	}
}
