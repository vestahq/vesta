package endpoint

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/vestahq/vesta/internal/clients"
	"github.com/vestahq/vesta/internal/cookbook"
	"github.com/vestahq/vesta/internal/deploy"
	"github.com/vestahq/vesta/internal/fleet"
	"github.com/vestahq/vesta/internal/peerapi"
	"github.com/vestahq/vesta/internal/roles"
)

// Why a Pool chose the member that answered, as the Request record keeps it (ADR 0011).
const (
	poolReady   = "ready"   // the member held its Host's card: no switch
	poolFirst   = "first"   // the first member in the Pool's order that meets the request's needs; it loads
	poolContext = "context" // no member has the context the request seems to need: the one with the most
)

// Headers of a Pool request a Host forwards to a peer, honoured only from a peer client (ADR 0012).
const (
	poolHeader       = "X-Vesta-Pool"        // the Pool the request named
	poolReasonHeader = "X-Vesta-Pool-Reason" // why the Pool chose the member
	ifActiveHeader   = "X-Vesta-If-Active"   // "1": serve only if the member holds the card, else 409 and notActive
	notActiveHeader  = "X-Vesta-Not-Active"  // on that 409: the member does not hold the card; nothing loaded
	notStartedHeader = "X-Vesta-Not-Started" // on a refusal to a peer client: nothing served or loaded, so try the next member
)

// peerStateTimeout bounds a peer's GET /ps and /status; a peer that misses it is only left out of that read. One that
// cannot be dialed, in a read or in a forward, is not asked again for peerapi.DownFor (ADR 0012).
const peerStateTimeout = time.Second

// charsPerToken turns the characters of a body into a high token estimate: English runs near 4 characters a token.
const charsPerToken = 3

// errNoVision is a request with an image for a Pool none of whose members take images.
var errNoVision = errors.New("takes no images")

// candidate is one place a request may go, in the order to try them, and why a Pool chose it ("" for a model asked for
// by name). For a Pool member on a peer, target has both the Offer, as the peer's cards resolve it, and the Peer;
// ifActive forwards it only if it holds the peer's card.
type candidate struct {
	target   fleet.Target
	reason   string
	why      string // for a poolFallback member, why this Host could not start its own
	ifActive bool
	// inOrder: the Pool's order asks for it and a later candidate can answer instead, so it starts under
	// deploy.Manager.AcquireInOrder's rules, here or on its peer (orderHeader), and any failure moves on.
	inOrder bool
	// ahead: a member loaded here can answer too, and is behind this one on a peer (putAhead), so a peer that goes silent
	// before it begins to answer loses the request to the next candidate.
	ahead bool
}

// needs is what a request asks of the model that answers it, read from its body.
type needs struct {
	images int  // how many image parts it carries
	tools  bool // it offers tools
	tokens int  // its prompt and reply budget, estimated high
}

// poolSeen is what the Pool saw when it decided, for the request's record: the images the request carried and the
// recipe that held this Host's card ("" when none did).
type poolSeen struct {
	images int
	held   string
}

// cardReader is what the decision reads of this Host's card: the Deployments that hold it. It is read-only, so a
// decision has no way to start or stop anything. *deploy.Manager satisfies it.
type cardReader interface {
	// Active returns the Deployment that holds the card, Ready or loading; ok is false when none does.
	Active() (st deploy.Status, ok bool)
	// Loaded returns every Deployment that holds the card, Ready or loading: several when a Group shares it.
	Loaded() []deploy.Status
}

// poolIn is what the decision reads of a request: who asks, the model it names, what it needs and the card.
type poolIn struct {
	client clients.Client
	model  string
	needs  needs
	cards  cardReader
	// cat is the Catalog to decide over; nil is the Host's current one (explain decides over one with a Pool replaced).
	cat *cookbook.Catalog
	// view is the state the decision reads besides the card; nil is the Host's and the peers' own.
	view *stateView
	// noPeers decides on this Host alone: no peer is read and none holds a member.
	noPeers bool
}

// stateView is what a decision reads of the machine and of its peers, other than the card: whether a recipe fits this
// Host's card, which recipes are Ready on a peer and whether a peer's cards work. Explain swaps in a view that says
// what a scenario would; serving reads the real one (liveView).
type stateView struct {
	fit       func(r cookbook.Recipe) (ok bool, why string)
	peerReady func(ctx context.Context, peers []fleet.Peer) map[string]map[string]bool
	peerCards func(ctx context.Context, p fleet.Peer) cardState
	// order is why a Pool's order may not start r here now, "" when it may (deploy.Manager.OrderWait).
	order func(r cookbook.Recipe) string
	// peerSays is what the peers say of their members for the order Strategy, by memberKey.
	peerSays func(ctx context.Context, members []fleet.Target) map[string]memberSay
}

// liveView is the view serving reads: Deps.RecipeFit, the Manager's limits on the order Strategy and the peers' cached
// answers.
func (s *Server) liveView() *stateView {
	return &stateView{
		fit: func(r cookbook.Recipe) (bool, string) {
			if s.deps.RecipeFit == nil {
				return true, ""
			}
			return s.deps.RecipeFit(r)
		},
		peerReady: s.peerActive,
		peerCards: s.peerCards,
		order:     s.deps.Manager.OrderWait,
		peerSays:  s.peerSays,
	}
}

// resolve returns where model's request goes, best first, and the Pool it named ("" for an Alias or recipe): the
// needs of the request's body, then decide.
func (s *Server) resolve(ctx context.Context, client clients.Client, model string, rb *reqBody) ([]candidate, string, *roles.StepDecision, *poolSeen, error) {
	return s.decide(ctx, poolIn{client: client, model: model, needs: needsOf(rb.object()), cards: s.deps.Manager}, nil)
}

// decide returns where a request goes, best first, and the Pool it named ("" for an Alias or recipe). A Pool
// resolves on the Fleet's members (ADR 0012), except for a peer's request, which resolves on this Host alone and is
// never forwarded again; anything else goes to the Host fleet.Route picks. rec, if not nil, is written one Check for
// every member and every test applied; the answer is the same with or without it.
func (s *Server) decide(ctx context.Context, in poolIn, rec *recorder) ([]candidate, string, *roles.StepDecision, *poolSeen, error) {
	cat := in.cat
	if cat == nil {
		cat = s.deps.Catalog.Current()
	}
	view := in.view
	if view == nil {
		view = s.liveView()
	}
	var peers []fleet.Peer
	if in.client.Harness != "peer" && !in.noPeers {
		peers = fleet.PeersOf(s.deps.Fleet)
	}
	model := in.model
	members, isPool, err := fleet.PoolMembers(cat, s.deps.Host.Cards, peers, model)
	if err != nil {
		return nil, "", nil, nil, err
	}
	if !isPool {
		target, err := fleet.Route(cat, s.deps.Host.Cards, peers, model)
		if err != nil {
			return nil, "", nil, nil, err
		}
		// An Alias pinned to a peer's lost card fails here with the cause, instead of the peer's engine failing
		// after a wait. Only a Pool may fall back to another member.
		if p := target.Peer; p != nil {
			if err := view.peerCards(ctx, *p).err(); err != nil {
				rec.check(checkHost, "Host", target, verdictFail, false, err.Error())
				return nil, "", nil, nil, fmt.Errorf("%q runs on %s: %w", model, p.Name, err)
			}
		}
		if rec.on() {
			rec.check(checkServed, roles.StrategyServed, target, verdictPass, false, "served by "+where(target, s.deps.Host.Name))
			if target.Peer == nil {
				loaded := in.cards.Loaded()
				rec.loaded([]fleet.Target{target}, loaded, loadedMember([]fleet.Target{target}, loaded, in.cards.Active), false)
				ok, why := view.fit(target.Offer.Recipe)
				rec.fit(target, why, ok, false)
				if in.client.Harness == "peer" {
					wait := ""
					if !loadedHere(loaded, target) {
						wait = view.order(target.Offer.Recipe)
					}
					if wait == "" && ok {
						wait = why // what the start will be refused for although the card has room
					}
					rec.mayTakeCard(target, wait)
				}
			}
		}
		return []candidate{{target: target}}, "", nil, nil, nil
	}
	if len(members) == 0 {
		return nil, "", nil, nil, fmt.Errorf("%w %q: no member of the Pool runs on a Host of the Fleet", cookbook.ErrNoRecipe, model)
	}
	if rec.on() {
		for _, m := range members {
			rec.check(checkServed, roles.StrategyServed, m, verdictPass, false, "served by "+where(m, s.deps.Host.Name))
			if m.Peer != nil {
				rec.check(checkHost, "Host", m, verdictInfo, false, m.Peer.Name+" decides when the request arrives")
			} else {
				rec.check(checkHost, "Host", m, verdictInfo, false, "runs on "+s.deps.Host.Name)
			}
		}
	}
	all := members
	var step *roles.StepDecision
	if on, _ := cat.Pools[model].Step(); on && in.client.Harness != "peer" {
		members, step = s.stepFilter(cat, model, members, in.needs, rec)
	} else if rec.on() {
		why := "the Pool has no step Strategy"
		if in.client.Harness == "peer" {
			why = "a peer's request is not filtered again"
		}
		for _, m := range members {
			rec.check(checkStep, "Step", m, verdictInfo, true, why)
		}
	}
	loaded := in.cards.Loaded()
	active := loadedMember(members, loaded, in.cards.Active)
	byOrder := cat.Pools[model].InOrder()
	rec.loaded(all, loaded, active, byOrder)
	seen := &poolSeen{images: in.needs.images, held: active}
	dropDown := func(ms []fleet.Target) ([]fleet.Target, error) { return s.dropDownPeers(ctx, ms, view.peerCards, rec) }
	if byOrder {
		here := func(m fleet.Target) memberSay {
			say := memberSay{known: true, holds: loadedHere(loaded, m)}
			var ok bool
			ok, say.why = view.fit(m.Offer.Recipe)
			say.fits = ok && say.why == "" // a why with ok is a start the Host will refuse: no room, not installed
			if !say.holds {
				say.wait = view.order(m.Offer.Recipe)
			}
			return say
		}
		cands, err := chooseInOrder(model, members, here, func(ms []fleet.Target) map[string]memberSay { return view.peerSays(ctx, ms) },
			func(ps []fleet.Peer) map[string]map[string]bool { return view.peerReady(ctx, ps) }, dropDown, in.needs, rec)
		return cands, model, step, seen, err
	}
	acrossFleet := cat.Pools[model].AcrossFleet()
	fitFor := func(m fleet.Target) (bool, string) {
		if m.Peer != nil {
			return true, "" // a peer's Fit is not observable here
		}
		ok, why := view.fit(m.Offer.Recipe)
		if !ok && acrossFleet && loadedHere(loaded, m) {
			return true, "loaded already (" + why + ")" // Fit is about a start, and this one needs none
		}
		return ok, why
	}
	cands, err := choose(model, members, active, fitFor, func(ps []fleet.Peer) map[string]map[string]bool {
		return view.peerReady(ctx, ps)
	}, dropDown, in.needs, rec)
	// The first is this Host's own only when it is loaded, or when no member anywhere is.
	if err == nil && acrossFleet && loadedHere(loaded, cands[0].target) {
		cands = putAhead(cands, members, func(ahead []fleet.Target) []fleet.Target { return s.readyAhead(ctx, ahead, view, rec) }, rec)
	}
	return cands, model, step, seen, err
}

// loadedHere is whether member m holds this Host's card, Ready or loading.
func loadedHere(loaded []deploy.Status, m fleet.Target) bool {
	return m.Peer == nil && slices.ContainsFunc(loaded, func(st deploy.Status) bool { return st.Recipe == m.Offer.Recipe.ID })
}

// choose orders the members of pool a request with needs n may go to (ADR 0012). Members without vision drop out of
// a request with an image, and members whose context is below n.tokens drop out next (a context of 0 is unknown and
// stays). Of those left: the one whose recipe holds this Host's card (active, Ready or loading), else each one Ready
// on a peer (asked through peerActive, only then), then this Host's in Pool order to load, and the peers' in Pool order
// after them: a member here that cannot start (card held, lost or short of room, recipe not installed) leaves the
// request to the next. When none has the context, the members with the most stand in for them, ordered the same way
// and each with the reason "context": the estimate runs high, so the engine has the last word. A member whose card is
// contested drops out when any member fits: the start path refuses the others with the cause. Members on a peer with
// a lost or unusable card are dropped by dropDown (nil keeps them), and only when the member holding this Host's card
// does not take the request: a peer's /status is not asked for a request that needs no peer. When that leaves no
// member, the Pool fails with the error dropDown gives (deploy.ErrGPULost or deploy.ErrGPUUnusable). rec, if not nil,
// is written the Checks of the tests applied.
func choose(pool string, members []fleet.Target, active string, fitFor func(fleet.Target) (bool, string), peerActive func([]fleet.Peer) map[string]map[string]bool,
	dropDown func([]fleet.Target) ([]fleet.Target, error), n needs, rec *recorder) ([]candidate, error) {
	if !slices.ContainsFunc(members, func(m fleet.Target) bool { return m.Peer != nil }) {
		return rank(pool, members, active, fitFor, nil, n, rec)
	}
	// With no peer asked, the member holding this Host's card either serves, or the peers matter: then they are
	// checked for lost cards, and asked, before the order is final. A subset of the members never moves the request
	// off the active member, so this first pass decides it as the second would. Its Checks stand only if it decides.
	var firstRec *recorder
	if rec.on() {
		firstRec = &recorder{}
	}
	first, err := rank(pool, members, active, fitFor, nil, n, firstRec)
	if err != nil || (first[0].target.Peer == nil && first[0].target.Offer.Recipe.ID == active) {
		if rec.on() {
			rec.checks = append(rec.checks, firstRec.checks...)
		}
		return first, err
	}
	if dropDown != nil {
		var why error
		if members, why = dropDown(members); len(members) == 0 {
			return nil, fmt.Errorf("pool %q: %w", pool, why)
		}
	}
	return rank(pool, members, active, fitFor, peerActive, n, rec)
}

// rank is choose's order of members, with peerActive asked only when no member here holds the card (nil: no peer holds
// one).
func rank(pool string, members []fleet.Target, active string, fitFor func(fleet.Target) (bool, string), peerActive func([]fleet.Peer) map[string]map[string]bool,
	n needs, rec *recorder) ([]candidate, error) {
	fits, wide, err := takers(pool, members, n, rec)
	if err != nil {
		return nil, err
	}
	cands := order(fits, active, fitFor, peerActive, rec)
	if wide {
		for i := range cands {
			cands[i].reason = poolContext
		}
	}
	return cands, nil
}

// takers are the members that can take a request with needs n, in Pool order, never none without an error. wide is true
// when no member has the context, and the ones with the most stand in for them.
func takers(pool string, members []fleet.Target, n needs, rec *recorder) (fits []fleet.Target, wide bool, err error) {
	rec.vision(members, n)
	seeing := members
	if n.images > 0 {
		seeing = slices.DeleteFunc(slices.Clone(members), func(m fleet.Target) bool { return !m.Offer.Launch.Vision })
		if len(seeing) == 0 {
			return nil, false, fmt.Errorf("pool %q: no member %w", pool, errNoVision)
		}
	}
	fits = slices.DeleteFunc(slices.Clone(seeing), func(m fleet.Target) bool {
		return m.Offer.Launch.Ctx != 0 && m.Offer.Launch.Ctx < n.tokens
	})
	wide = len(fits) == 0
	widest := 0
	if wide {
		most := slices.MaxFunc(seeing, func(a, b fleet.Target) int { return cmp.Compare(a.Offer.Launch.Ctx, b.Offer.Launch.Ctx) })
		widest = most.Offer.Launch.Ctx
		fits = slices.DeleteFunc(slices.Clone(seeing), func(m fleet.Target) bool { return m.Offer.Launch.Ctx != widest })
	}
	rec.context(members, n, func(m fleet.Target) bool { return n.images == 0 || m.Offer.Launch.Vision }, wide, widest)
	return fits, wide, nil
}

// order is rank's order of fits, the members that can take the request.
func order(fits []fleet.Target, active string, fitFor func(fleet.Target) (bool, string), peerActive func([]fleet.Peer) map[string]map[string]bool, rec *recorder) []candidate {
	// A member whose card is contested drops out when any member fits: the start path refuses the others with the
	// cause, and the requests that remain are the ones that can actually start.
	var good []fleet.Target
	var whys []string // each member's Fit, for the record only
	for _, m := range fits {
		ok, why := fitFor(m)
		if ok {
			good = append(good, m)
		}
		if rec.on() {
			whys = append(whys, why)
		}
	}
	if rec.on() {
		for i, m := range fits {
			rec.fit(m, whys[i], slices.ContainsFunc(good, func(g fleet.Target) bool { return sameMember(g, m) }), len(good) == 0)
		}
	}
	if len(good) > 0 {
		fits = good
	}
	if i := slices.IndexFunc(fits, func(m fleet.Target) bool { return m.Peer == nil && m.Offer.Recipe.ID == active }); i >= 0 {
		for _, m := range fits {
			if m.Peer != nil {
				rec.check(checkReadyOnPeer, "Peer", m, verdictInfo, false, "not asked: a member here holds this Host's card")
			}
		}
		rest := slices.Delete(slices.Clone(fits), i, i+1)
		return append([]candidate{memberCandidate(fits[i], poolReady, false)}, loads(rest)...)
	}
	var out []candidate
	var remote []fleet.Peer
	for _, m := range fits {
		if m.Peer != nil && !slices.ContainsFunc(remote, func(p fleet.Peer) bool { return p.Name == m.Peer.Name }) {
			remote = append(remote, *m.Peer)
		}
	}
	if len(remote) > 0 && peerActive != nil {
		held := peerActive(remote)
		for _, m := range fits {
			if m.Peer == nil {
				continue
			}
			if held[m.Peer.Name][m.Offer.Recipe.ID] {
				out = append(out, memberCandidate(m, poolReady, true))
				rec.check(checkReadyOnPeer, "Peer", m, verdictPrefer, false, "Ready on "+m.Peer.Name)
			} else {
				rec.check(checkReadyOnPeer, "Peer", m, verdictInfo, false, "not Ready on "+m.Peer.Name)
			}
		}
	}
	return append(out, loads(fits)...)
}

// loads is fits to load in Pool order: this Host's members, then the peers'. The peers' come last, to take the request
// when this Host cannot start any member of its own.
func loads(fits []fleet.Target) []candidate {
	var here, there []candidate
	for _, m := range fits {
		if m.Peer == nil {
			here = append(here, memberCandidate(m, poolFirst, false))
		} else {
			there = append(there, memberCandidate(m, poolFirst, false))
		}
	}
	return append(here, there...)
}

func memberCandidate(m fleet.Target, reason string, ifActive bool) candidate {
	return candidate{target: m, reason: reason, ifActive: ifActive}
}

// peerActive asks each of peers GET /ps at once and returns, per peer name, the recipes whose Deployment is Ready
// there. One still loading on a peer does not count: waiting for it may take minutes (vLLM) where a load here takes
// seconds. A peer skipped as down (peerapi.DownFor), or that does not answer within peerStateTimeout, is left out; only
// one that cannot be dialed is then skipped as down.
func (s *Server) peerActive(ctx context.Context, peers []fleet.Peer) map[string]map[string]bool {
	out := map[string]map[string]bool{}
	var mu sync.Mutex
	var wg sync.WaitGroup
	for _, p := range peers {
		wg.Go(func() {
			held, err := s.peerPS(ctx, p)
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

// peerCardsTTL is how long a peer's card state is remembered: a card falls off the bus once and stays gone until a
// reboot, and a driver mismatch lasts until one too, so a request need not ask the peer every time.
const peerCardsTTL = 10 * time.Second

// cardState is what a peer's GET /status says about its cards: the PCI bus ids of those that fell off the bus, and why
// none can be used ("" when they can).
type cardState struct {
	Lost     []string
	Unusable string
}

// err is the failure a request for a model on that Host gets, nil when its cards work: it wraps deploy.ErrGPUUnusable,
// or deploy.ErrGPULost naming the cards.
func (c cardState) err() error {
	switch {
	case c.Unusable != "":
		return fmt.Errorf("%w: %s", deploy.ErrGPUUnusable, c.Unusable)
	case len(c.Lost) > 0:
		return fmt.Errorf("%w (%s)", deploy.ErrGPULost, strings.Join(c.Lost, ", "))
	}
	return nil
}

// peerCards returns the card state of peer p from its GET /status (gpu_lost, gpu_unusable), cached for peerCardsTTL, an
// unanswered read too. A peer that does not answer, answers without the fields (an older vesta) or is skipped as down
// reports cards that work: only a state the peer says takes it out of the choice.
func (s *Server) peerCards(ctx context.Context, p fleet.Peer) cardState {
	s.cardsMu.Lock()
	if c, ok := s.cards[p.Name]; ok && time.Now().Before(c.until) {
		s.cardsMu.Unlock()
		return c.state
	}
	s.cardsMu.Unlock()
	state, err := s.peerStatusCards(ctx, p)
	if err != nil {
		if ctx.Err() != nil {
			return cardState{} // the caller left; that says nothing of the peer
		}
		// A slow or failing /status does not mark the peer down, so remember that it said nothing: the next request
		// need not wait peerStateTimeout again.
		state = cardState{}
	}
	s.cardsMu.Lock()
	s.cards[p.Name] = cardsCache{state: state, until: time.Now().Add(peerCardsTTL)}
	s.cardsMu.Unlock()
	return state
}

// cardsCache is a peer's card state as last read, good until.
type cardsCache struct {
	state cardState
	until time.Time
}

func (s *Server) peerStatusCards(ctx context.Context, p fleet.Peer) (cardState, error) {
	var st struct {
		GPULost     []string `json:"gpu_lost"`
		GPUUnusable string   `json:"gpu_unusable"`
	}
	if err := s.peers.GetUnlessDown(ctx, p, s.deps.Fleet.Token, peerapi.ControlPrefix+"/status", peerStateTimeout, &st); err != nil {
		return cardState{}, err
	}
	return cardState{Lost: st.GPULost, Unusable: st.GPUUnusable}, nil
}

// dropDownPeers removes the members that run on a peer whose cards cannot take an engine: one with a lost card or a
// driver that does not work. It returns the members left and, for the first peer dropped, why. A peer reports a lost card
// by PCI bus id, not by the Cookbook's card name, so one lost card takes the whole peer out: that Host needs a reboot
// before it loads anything.
func (s *Server) dropDownPeers(ctx context.Context, members []fleet.Target, cards func(context.Context, fleet.Peer) cardState, rec *recorder) ([]fleet.Target, error) {
	down := map[string]error{}
	var first error
	for _, m := range members {
		if m.Peer == nil {
			continue
		}
		if _, seen := down[m.Peer.Name]; !seen {
			err := cards(ctx, *m.Peer).err()
			if err != nil {
				err = fmt.Errorf("%s: %w", m.Peer.Name, err)
				first = cmp.Or(first, err)
			}
			down[m.Peer.Name] = err
		}
		if err := down[m.Peer.Name]; err != nil {
			rec.check(checkHost, "Host", m, verdictFail, false, err.Error())
		} else {
			rec.check(checkHost, "Host", m, verdictPass, false, m.Peer.Name+"'s cards work")
		}
	}
	return slices.DeleteFunc(slices.Clone(members), func(m fleet.Target) bool { return m.Peer != nil && down[m.Peer.Name] != nil }), first
}

// peerPSTTL is how long a peer's /ps answer, or its silence, is remembered: a slow peer then costs one wait of
// peerStateTimeout per TTL instead of one per Pool request. A member that loaded or went since is seen after the TTL;
// until then the peer is asked with If-Active, so a member that no longer holds its card answers 409 and the Pool
// moves on.
const peerPSTTL = 5 * time.Second

// psEntry is a peer's /ps as last read, good until; flight is the read under way, if any.
type psEntry struct {
	held   map[string]bool
	err    error
	until  time.Time
	flight *psFlight
}

// psFlight is one GET /ps that callers wait on together; held and err are set before done closes.
type psFlight struct {
	done chan struct{}
	held map[string]bool
	err  error
}

// peerPS returns the recipes Ready on peer p, read through its control routes and remembered for peerPSTTL, a read
// that failed too (the error is returned again, so the peer counts as holding nothing). Callers that arrive while a
// read is under way wait for it: one GET /ps per peer at a time. The read does not end with the caller that started
// it, since the others wait on it; a caller that leaves stops waiting. A peer that did not answer lately is not asked.
func (s *Server) peerPS(ctx context.Context, p fleet.Peer) (map[string]bool, error) {
	s.psMu.Lock()
	e := s.ps[p.Name]
	if e == nil {
		e = &psEntry{}
		s.ps[p.Name] = e
	}
	if e.flight == nil && time.Now().Before(e.until) {
		held, err := e.held, e.err
		s.psMu.Unlock()
		return held, err
	}
	f := e.flight
	if f == nil {
		f = &psFlight{done: make(chan struct{})}
		e.flight = f
		go s.readPS(context.WithoutCancel(ctx), p, e, f)
	}
	s.psMu.Unlock()
	select {
	case <-f.done:
		return f.held, f.err
	case <-ctx.Done():
		return nil, ctx.Err()
	}
}

// readPS does the GET /ps of flight f for peer p, stores the answer in e and wakes the waiters.
func (s *Server) readPS(ctx context.Context, p fleet.Peer, e *psEntry, f *psFlight) {
	f.held, f.err = s.fetchPS(ctx, p)
	s.psMu.Lock()
	e.held, e.err, e.until, e.flight = f.held, f.err, time.Now().Add(peerPSTTL), nil
	s.psMu.Unlock()
	close(f.done)
}

// fetchPS reads the recipes Ready on peer p from its GET /ps now, without the cache.
func (s *Server) fetchPS(ctx context.Context, p fleet.Peer) (map[string]bool, error) {
	var sts []deploy.Status
	if err := s.peers.GetUnlessDown(ctx, p, s.deps.Fleet.Token, peerapi.ControlPrefix+"/ps", peerStateTimeout, &sts); err != nil {
		return nil, err
	}
	held := map[string]bool{}
	for _, st := range sts {
		if st.State == deploy.Ready {
			held[st.Recipe] = true
		}
	}
	return held, nil
}

// imageTypes are the content part types that carry an image: Chat Completions, Anthropic Messages, Responses.
var imageTypes = map[string]bool{"image_url": true, "image": true, "input_image": true}

// replyKeys name the reply budget in the three APIs.
var replyKeys = []string{"max_tokens", "max_completion_tokens", "max_output_tokens"}

// needsOf reads a request body: how many content parts are images, and its tokens estimated as the characters of
// every string in it, image parts left out, over charsPerToken, plus its reply budget.
func needsOf(body map[string]any) needs {
	var n needs
	chars := 0
	var walk func(v any)
	walk = func(v any) {
		switch x := v.(type) {
		case string:
			chars += len(x)
		case []any:
			for _, e := range x {
				walk(e)
			}
		case map[string]any:
			if t, _ := x["type"].(string); imageTypes[t] {
				n.images++
				return
			}
			for _, e := range x {
				walk(e)
			}
		}
	}
	walk(body)
	if t, ok := body["tools"].([]any); ok && len(t) > 0 {
		n.tools = true
	}
	n.tokens = chars / charsPerToken
	for _, k := range replyKeys {
		if v, ok := body[k].(json.Number); ok {
			if i, err := v.Int64(); err == nil && i > 0 {
				n.tokens += int(i)
				break
			}
		}
	}
	return n
}

// stepFilter applies the Pool's step Strategy to a request: it classifies the request's shape and drops the members the
// Cookbook's evidence says are unfit for the class, or, for a Pool in shadow, drops none. It returns the members left
// and what it did, for the Request record.
func (s *Server) stepFilter(cat *cookbook.Catalog, pool string, members []fleet.Target, n needs, rec *recorder) ([]fleet.Target, *roles.StepDecision) {
	names := make([]string, len(members))
	for i, m := range members {
		names[i] = m.Offer.Alias
	}
	ev := s.stepEvidence(cat, pool)
	keep, d := roles.Step(cat.Pools[pool], names, ev, roles.Shape{Tools: n.tools, Tokens: n.tokens})
	kept := make([]fleet.Target, 0, len(members))
	for i, m := range members {
		if keep[i] {
			kept = append(kept, m)
		}
		if rec.on() {
			_, why := ev[names[i]].Of(d.Class, cat.Pools[pool].MinVerdictsOrDefault())
			rec.step(m, d, slices.Contains(d.Dropped, names[i]), why)
		}
	}
	return kept, &d
}

// stepEvidence is the evidence for pool's members, read from the Cookbook once per Catalog: a save of an Audition or
// an Exam is a Cookbook commit, which swaps the Catalog.
func (s *Server) stepEvidence(cat *cookbook.Catalog, pool string) map[string]roles.MemberEvidence {
	if cat != s.deps.Catalog.Current() {
		// A Catalog explain made with a Pool replaced: read, and not remembered in place of the Host's.
		if s.deps.CookbookDir == "" {
			return nil
		}
		return roles.StepEvidence(cat, s.deps.CookbookDir, pool)
	}
	s.evMu.Lock()
	defer s.evMu.Unlock()
	if s.evCat != cat {
		s.evCat, s.ev = cat, map[string]map[string]roles.MemberEvidence{}
	}
	ev, ok := s.ev[pool]
	if !ok {
		if s.deps.CookbookDir != "" {
			ev = roles.StepEvidence(cat, s.deps.CookbookDir, pool)
		}
		s.ev[pool] = ev
	}
	return ev
}

// loadedMember is the recipe of the member that holds this Host's card, "" when none does. A Group keeps several
// Deployments loaded together (ADR 0021): the first member in Pool order that is loaded answers, so the Pool never
// switches while one of them can take the request. With none of them loaded, the Deployment that holds the card
// is still named, as a member that is not one of the Pool's cannot take its place.
func loadedMember(members []fleet.Target, loaded []deploy.Status, active func() (deploy.Status, bool)) string {
	for _, m := range members {
		if m.Peer == nil && slices.ContainsFunc(loaded, func(st deploy.Status) bool { return st.Recipe == m.Offer.Recipe.ID }) {
			return m.Offer.Recipe.ID
		}
	}
	if st, ok := active(); ok {
		return st.Recipe
	}
	return ""
}
