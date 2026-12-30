package endpoint

import (
	"cmp"
	"context"
	"fmt"
	"slices"
	"sync"
	"time"

	"github.com/vestahq/vesta/internal/explain"
	"github.com/vestahq/vesta/internal/fleet"
	"github.com/vestahq/vesta/internal/peerapi"
	"github.com/vestahq/vesta/internal/roles"
)

// The order Strategy (ADR 0027): a Pool that opts in goes to the first member in its list that can take the request and
// can answer, wherever in the Fleet it runs, even when a later member holds the card. The Host whose card would be
// switched limits how often (deploy.Manager.OrderWait), so the decision asks it: this Host's Manager, or a peer through
// its explain route.

// orderHeader, on a Pool request forwarded to a peer, says that the member is asked for by its Pool's order and that a
// later member can answer instead: "1". The peer then starts it under AcquireInOrder's rules, and its refusal carries
// notStartedHeader. Honoured only from a peer client; a peer that predates it ignores it, so it is never sent to one
// known to (memberSay.known).
const orderHeader = "X-Vesta-Pool-Order"

// memberSay is what the Host that serves a member says of it for the order Strategy.
type memberSay struct {
	known bool   // the Host answered, and its vesta knows the order Strategy
	older bool   // it answered as a vesta that does not
	holds bool   // the member holds its card, Ready or loading
	fits  bool   // it could start there: its Fit counts the card as free of the model it would replace
	why   string // why it does not fit, or a note on a fit
	wait  string // why its order may not switch the card now, "" when it may
}

// chooseInOrder is choose for a Pool with the order Strategy. Members that cannot take the request drop out by the same
// tests (takers). Of those left, in list order whichever Host serves them: a member that holds its card answers from
// there; one that would load does when it fits and its Host lets the order switch the card now, or when no later
// member can answer; the others drop out. A member on a peer that is down or older than the Strategy counts only while
// it is Ready there (held), and is else a last resort to load, as in choose. here says what this Host says of a
// member, ask what the peers say of theirs; no peer is asked when the first member holds this Host's card.
func chooseInOrder(pool string, members []fleet.Target, here func(fleet.Target) memberSay, ask func([]fleet.Target) map[string]memberSay,
	held func([]fleet.Peer) map[string]map[string]bool, dropDown func([]fleet.Target) ([]fleet.Target, error), n needs, rec *recorder) ([]candidate, error) {
	fits, _, err := takers(pool, members, n, nil)
	settled := err == nil && fits[0].Peer == nil && here(fits[0]).holds
	if err == nil && !settled && slices.ContainsFunc(members, func(m fleet.Target) bool { return m.Peer != nil }) {
		var why error
		if members, why = dropDown(members); len(members) == 0 {
			return nil, fmt.Errorf("pool %q: %w", pool, why)
		}
	}
	fits, wide, err := takers(pool, members, n, rec)
	if err != nil {
		return nil, err
	}

	says := make([]memberSay, len(fits))
	var remote []fleet.Target
	for i, m := range fits {
		if m.Peer == nil {
			says[i] = here(m)
		} else {
			remote = append(remote, m)
		}
	}
	if len(remote) > 0 && !settled {
		told := ask(remote)
		var silent []fleet.Peer // the peers that say nothing of the order: only /ps tells what they hold
		for i, m := range fits {
			if m.Peer == nil {
				continue
			}
			says[i] = told[memberKey(m)]
			if !says[i].known && !slices.ContainsFunc(silent, func(p fleet.Peer) bool { return p.Name == m.Peer.Name }) {
				silent = append(silent, *m.Peer)
			}
		}
		if len(silent) > 0 {
			ready := held(silent)
			for i, m := range fits {
				if m.Peer != nil && !says[i].known {
					says[i].holds = ready[m.Peer.Name][m.Offer.Recipe.ID]
				}
			}
		}
	}

	cands := inOrder(fits, says, settled, rec)
	if wide {
		for i := range cands {
			cands[i].reason = poolContext
		}
	}
	return cands, nil
}

// inOrder is the order chooseInOrder tries fits in, given what each one's Host says of it; settled is true when the first
// holds this Host's card, so that no peer was asked.
func inOrder(fits []fleet.Target, says []memberSay, settled bool, rec *recorder) []candidate {
	keep := make([]bool, len(fits))
	later := false // a member after this one can answer
	for i := len(fits) - 1; i >= 0; i-- {
		s := says[i]
		keep[i] = s.holds || (s.known && s.fits && (s.wait == "" || !later))
		later = later || keep[i] || !s.known
	}
	// Nothing can start and nothing is loaded: every member stays, and the start path refuses with the cause.
	none := !later
	var out, last []candidate
	for i, m := range fits {
		s := says[i]
		switch {
		case s.holds:
			out = append(out, memberCandidate(m, poolReady, m.Peer != nil && !s.known))
		case keep[i] || none:
			out = append(out, memberCandidate(m, poolFirst, false))
		}
		if !s.known {
			last = append(last, memberCandidate(m, poolFirst, false))
		}
	}
	out = append(out, last...)
	for i := range out[:len(out)-1] {
		// A peer that does not know the order would switch its card for it at every request: it is asked as by choose.
		out[i].inOrder = out[i].target.Peer == nil || says[slices.IndexFunc(fits, func(m fleet.Target) bool { return sameMember(m, out[i].target) })].known
	}
	if rec.on() {
		rec.inOrder(fits, says, keep, none, settled)
	}
	return out
}

// inOrder records the Fit of each member of fits and what the order Strategy did with it.
func (r *recorder) inOrder(fits []fleet.Target, says []memberSay, keep []bool, none, settled bool) {
	first := true
	for i, m := range fits {
		s := says[i]
		if m.Peer != nil { // its words are about its own Host
			if s.why != "" {
				s.why = m.Peer.Name + ": " + s.why
			}
			if s.wait != "" {
				s.wait = m.Peer.Name + ": " + s.wait
			}
		}
		order := func(verdict, why string) { r.check(checkOrder, "Order", m, verdict, false, why) }
		if !s.known {
			r.fit(m, "", true, false)
			silent := m.Peer.Name + " did not say whether its card may be switched"
			if s.older {
				silent = m.Peer.Name + " runs a vesta older than the order Strategy"
			}
			switch {
			case settled:
				order(verdictInfo, "not asked: a member before it holds this Host's card")
			case s.holds:
				order(verdictPass, silent+": the member counts because it is Ready there")
			default:
				order(verdictInfo, silent+", and the member is not Ready there: a last resort")
			}
			if s.holds {
				first = false
			}
			continue
		}
		switch {
		case s.holds && !s.fits:
			r.check(checkFits, roles.StrategyFits, m, verdictPass, false, "loaded already ("+s.why+")")
		case s.fits || s.holds:
			r.check(checkFits, roles.StrategyFits, m, verdictPass, false, cmp.Or(s.why, "fits once the card is free of what it would replace"))
		case none:
			r.check(checkFits, roles.StrategyFits, m, verdictFail, false, s.why+" (no member fits, so all stay and the start says why)")
		default:
			r.check(checkFits, roles.StrategyFits, m, verdictFail, false, s.why)
		}
		switch {
		case !s.holds && !s.fits:
			order(verdictInfo, "it cannot start, so the next in the Pool's order answers")
		case !keep[i]:
			order(verdictFail, s.wait)
		case !s.holds && s.wait != "":
			order(verdictInfo, s.wait+"; no later member can answer, so it is asked all the same")
		case first && s.holds:
			order(verdictPrefer, "the first in the Pool's order that can answer, and loaded")
		case first && slices.ContainsFunc(says[i+1:], func(o memberSay) bool { return o.holds }):
			order(verdictPrefer, "the first in the Pool's order that can answer, ahead of the one that is loaded")
		case first:
			order(verdictPrefer, "the first in the Pool's order that can answer")
		default:
			order(verdictPass, "answers when those before it in the Pool's order do not")
		}
		if keep[i] {
			first = false
		}
	}
}

// memberKey names member m on its peer.
func memberKey(m fleet.Target) string { return m.Peer.Name + "\x00" + m.Offer.Recipe.ID }

// sayEntry is what a peer said of a member as last read, good until.
type sayEntry struct {
	say   memberSay
	until time.Time
}

// peerSays asks the peer of each of members what it says of it, at once, remembered for peerPSTTL like its /ps, an
// unanswered read too.
func (s *Server) peerSays(ctx context.Context, members []fleet.Target) map[string]memberSay {
	return s.eachPeerSay(members, func(m fleet.Target) memberSay {
		key := memberKey(m)
		s.saysMu.Lock()
		e, ok := s.says[key]
		s.saysMu.Unlock()
		if ok && time.Now().Before(e.until) {
			return e.say
		}
		say := s.fetchSay(ctx, m)
		if ctx.Err() == nil { // the caller left; that says nothing of the peer
			s.saysMu.Lock()
			s.says[key] = sayEntry{say, time.Now().Add(peerPSTTL)}
			s.saysMu.Unlock()
		}
		return say
	})
}

// forgetSay drops what a peer said of member m: a forward just learned better.
func (s *Server) forgetSay(m fleet.Target) {
	s.saysMu.Lock()
	delete(s.says, memberKey(m))
	s.saysMu.Unlock()
}

// peerSaysFresh is peerSays without the cache.
func (s *Server) peerSaysFresh(ctx context.Context, members []fleet.Target) map[string]memberSay {
	return s.eachPeerSay(members, func(m fleet.Target) memberSay { return s.fetchSay(ctx, m) })
}

func (s *Server) eachPeerSay(members []fleet.Target, say func(fleet.Target) memberSay) map[string]memberSay {
	out := map[string]memberSay{}
	var mu sync.Mutex
	var wg sync.WaitGroup
	for _, m := range members {
		wg.Go(func() {
			got := say(m)
			mu.Lock()
			out[memberKey(m)] = got
			mu.Unlock()
		})
	}
	wg.Wait()
	return out
}

// fetchSay reads what m's peer says of it from its explain route with scope "local" (Explain), within peerStateTimeout.
// A peer that is down or does not answer says nothing, nor does one older than explain or whose reply has no order
// check, which is marked older.
func (s *Server) fetchSay(ctx context.Context, m fleet.Target) memberSay {
	p := *m.Peer
	if s.peers.Down(p.Name) {
		return memberSay{}
	}
	var r explain.Reply
	req := explain.Request{Model: memberName(m), Client: explain.Client{Harness: "peer"}, Scope: explain.ScopeLocal}
	if err := s.peers.PostJSON(ctx, p, s.deps.Fleet.Token, explainRoute, req, peerStateTimeout, &r); err != nil {
		s.peers.MarkDownIfDial(p.Name, err)
		bucket, _ := peerapi.Classify(err)
		return memberSay{older: bucket == peerapi.BucketOutdated}
	}
	if len(r.Members) == 0 {
		return memberSay{}
	}
	var say memberSay
	for _, c := range r.Members[0].Checks {
		switch c.ID {
		case checkFits:
			say.fits, say.why = c.Verdict == verdictPass, c.Why
		case checkLoaded:
			say.holds = c.Verdict == verdictPrefer
		case checkOrder:
			say.known = true
			if c.Verdict == verdictFail {
				say.wait = c.Why
			}
		}
	}
	if !say.known {
		return memberSay{older: true}
	}
	return say
}
