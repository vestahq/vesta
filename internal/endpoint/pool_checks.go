package endpoint

import (
	"fmt"
	"slices"

	"github.com/vestahq/vesta/internal/deploy"
	"github.com/vestahq/vesta/internal/fleet"
	"github.com/vestahq/vesta/internal/roles"
)

// The ids of the checks the endpoint's decision makes of a Pool's Alias member, in the order they apply, and the
// labels they carry (roles.StrategyServed and roles.StrategyFits are the two that exist as roles.Check already).
const (
	checkServed      = "served"
	checkHost        = "host"
	checkStep        = "step"
	checkVision      = "vision"
	checkContext     = "context"
	checkFits        = "fits"
	checkGroup       = "group"
	checkLoaded      = "loaded"
	checkReadyOnPeer = "ready_on_peer"
	checkOrder       = "order"
)

// The verdicts of a check: the member passes or fails it, it goes first (prefer), the check does not decide here
// (info), or only another Host can say (unknown).
const (
	verdictPass    = "pass"
	verdictFail    = "fail"
	verdictPrefer  = "prefer"
	verdictInfo    = "info"
	verdictUnknown = "unknown"
)

// Check is what one test of the decision says of one member of a Pool, or of the one model a request named.
// NeedsRequest is true for a test that reads the request's shape (step, vision, context).
type Check struct {
	ID           string `json:"id"`
	Strategy     string `json:"strategy"`
	Member       string `json:"member"`
	Host         string `json:"host,omitempty"` // the peer that serves the member; "" for this Host
	Verdict      string `json:"verdict"`
	NeedsRequest bool   `json:"needs_request"`
	Why          string `json:"why"`
}

// recorder collects the Checks of one decision. A nil recorder records nothing, which is how serving decides; call
// sites that build a sentence only for it test on first.
type recorder struct {
	checks []Check
}

func (r *recorder) on() bool { return r != nil }

// forget drops the checks with this id already made of members, for a later test that says more.
func (r *recorder) forget(id string, members []fleet.Target) {
	if r == nil {
		return
	}
	r.checks = slices.DeleteFunc(r.checks, func(c Check) bool {
		return c.ID == id && slices.ContainsFunc(members, func(m fleet.Target) bool { return c.Member == memberName(m) })
	})
}

// outranked says of member m, loaded on this Host, that it no longer goes first, and why.
func (r *recorder) outranked(m fleet.Target, why string) {
	if r == nil {
		return
	}
	for i, c := range r.checks {
		if c.ID == checkLoaded && c.Member == memberName(m) {
			r.checks[i].Verdict, r.checks[i].Why = verdictPass, "holds this Host's card; "+why
		}
	}
}

// check records one test of member m.
func (r *recorder) check(id, strategy string, m fleet.Target, verdict string, needsRequest bool, why string) {
	if r == nil {
		return
	}
	c := Check{ID: id, Strategy: strategy, Member: memberName(m), Verdict: verdict, NeedsRequest: needsRequest, Why: why}
	if m.Peer != nil {
		c.Host = m.Peer.Name
	}
	r.checks = append(r.checks, c)
}

// memberName is how a record names member m: its Alias, or its recipe where it has none.
func memberName(m fleet.Target) string {
	if m.Offer.Alias != "" {
		return m.Offer.Alias
	}
	return m.Offer.Recipe.ID
}

// where is the Host that serves m, as a sentence's words.
func where(m fleet.Target, here string) string {
	if m.Peer != nil {
		return m.Peer.Name
	}
	return here
}

// vision records the image test of every member: only a request with an image asks for it.
func (r *recorder) vision(members []fleet.Target, n needs) {
	if r == nil {
		return
	}
	for _, m := range members {
		switch {
		case n.images == 0:
			r.check(checkVision, "Vision", m, verdictInfo, true, "the request has no image")
		case m.Offer.Launch.Vision:
			r.check(checkVision, "Vision", m, verdictPass, true, "takes images")
		default:
			r.check(checkVision, "Vision", m, verdictFail, true, "takes no images")
		}
	}
}

// context records the context test of every member. seeing is those that passed the vision test; when no member's
// context holds the request, wide is true and widest is the context of the ones that stand in.
func (r *recorder) context(members []fleet.Target, n needs, seeing func(fleet.Target) bool, wide bool, widest int) {
	if r == nil {
		return
	}
	for _, m := range members {
		ctx := m.Offer.Launch.Ctx
		switch {
		case ctx == 0:
			r.check(checkContext, "Context", m, verdictPass, true, "its context is not known: it stays")
		case ctx >= n.tokens:
			r.check(checkContext, "Context", m, verdictPass, true, fmt.Sprintf("about %d tokens of its %d", n.tokens, ctx))
		case wide && seeing(m) && ctx == widest:
			r.check(checkContext, "Context", m, verdictPass, true, fmt.Sprintf("about %d tokens, over its %d, but no member holds them: it has the most", n.tokens, ctx))
		default:
			r.check(checkContext, "Context", m, verdictFail, true, fmt.Sprintf("about %d tokens, over its %d", n.tokens, ctx))
		}
	}
}

// step records what the step Strategy did to member m: dropped, or kept (in shadow, the ones it would drop are kept).
func (r *recorder) step(m fleet.Target, d roles.StepDecision, dropped bool, why string) {
	if r == nil {
		return
	}
	switch {
	case dropped && d.Shadow:
		r.check(checkStep, "Step", m, verdictInfo, true, fmt.Sprintf("class %s: %s; the Pool is in shadow, it drops nothing", d.Class, why))
	case dropped:
		r.check(checkStep, "Step", m, verdictFail, true, fmt.Sprintf("class %s: %s", d.Class, why))
	case d.NoneFit:
		r.check(checkStep, "Step", m, verdictInfo, true, fmt.Sprintf("class %s: no member fits it, so all stay", d.Class))
	default:
		r.check(checkStep, "Step", m, verdictPass, true, fmt.Sprintf("class %s: %s", d.Class, why))
	}
}

// sameMember is whether a and b are the same member of a Pool: the same recipe, on the same Host.
func sameMember(a, b fleet.Target) bool {
	return a.Offer.Recipe.ID == b.Offer.Recipe.ID && (a.Peer == nil) == (b.Peer == nil) && (a.Peer == nil || a.Peer.Name == b.Peer.Name)
}

// fit records the Fit test of member m: why is its reason from the Host's RecipeFit; kept is whether it stays in the
// choice; noneFit is true when no member fits, so that every one stays and the start path refuses with the cause.
func (r *recorder) fit(m fleet.Target, why string, kept, noneFit bool) {
	switch {
	case r == nil:
	case m.Peer != nil:
		r.check(checkFits, roles.StrategyFits, m, verdictUnknown, false, m.Peer.Name+" decides when the request arrives")
	case kept && why == "":
		r.check(checkFits, roles.StrategyFits, m, verdictPass, false, "fits on this Host")
	case kept:
		r.check(checkFits, roles.StrategyFits, m, verdictPass, false, why)
	case noneFit:
		r.check(checkFits, roles.StrategyFits, m, verdictFail, false, why+" (no member fits, so all stay and the start says why)")
	default:
		r.check(checkFits, roles.StrategyFits, m, verdictFail, false, why)
	}
}

// loaded records which of members hold this Host's card: active is the recipe that answers, loaded every Deployment
// that holds the card (several in a Group, ADR 0021). In a Pool with the order Strategy (byOrder) holding the card
// moves no member ahead: it passes.
func (r *recorder) loaded(members []fleet.Target, loaded []deploy.Status, active string, byOrder bool) {
	if r == nil {
		return
	}
	for _, m := range members {
		if m.Peer != nil {
			continue
		}
		held := slices.ContainsFunc(loaded, func(st deploy.Status) bool { return st.Recipe == m.Offer.Recipe.ID })
		switch {
		case held && len(loaded) > 1:
			r.check(checkGroup, "Group", m, verdictPrefer, false, "loaded with the other members of its Group")
		default:
			r.check(checkGroup, "Group", m, verdictInfo, false, "not loaded in a Group")
		}
		if byOrder && held {
			r.check(checkLoaded, "Loaded", m, verdictPass, false, "holds this Host's card; the Pool's order decides, not this")
		} else if m.Offer.Recipe.ID == active {
			r.check(checkLoaded, "Loaded", m, verdictPrefer, false, "holds this Host's card")
		} else {
			r.check(checkLoaded, "Loaded", m, verdictInfo, false, "does not hold this Host's card")
		}
	}
}

// mayTakeCard records, for a peer that asks about its member m, whether a Pool's order may switch this Host's card to it
// now; wait is why it may not. A peer reads the check's presence as this vesta knowing the order Strategy (fetchSay).
func (r *recorder) mayTakeCard(m fleet.Target, wait string) {
	if wait != "" {
		r.check(checkOrder, "Order", m, verdictFail, false, wait)
		return
	}
	r.check(checkOrder, "Order", m, verdictPass, false, "a Pool's order may switch the card to it now")
}
