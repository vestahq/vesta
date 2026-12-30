package endpoint

import (
	"context"
	"errors"
	"log/slog"
	"slices"
	"time"

	"github.com/vestahq/vesta/internal/fleet"
	"github.com/vestahq/vesta/internal/peerapi"
)

// The fleet Strategy (ADR 0028): in a Pool that opts in, a member Ready on a peer goes ahead of the one loaded here when
// the list has it first. The one loaded here stays as the next to answer, so whatever is wrong with the peer costs the
// request a short wait and loads nothing.

const (
	// aheadTimeout bounds what a request that a member loaded here can answer waits to learn of the peers' members. A read
	// it leaves goes on and is remembered (peerPS), so a slow peer costs this once per peerPSTTL.
	aheadTimeout = 300 * time.Millisecond
	// watchEvery is how often a peer that has such a request and has not begun to answer is asked whether it is there.
	watchEvery = 3 * time.Second
	// watchMisses is how many of those questions in a row may go unanswered before the request moves on.
	watchMisses = 2
)

// readyAhead returns the ones of ahead, members on peers, that are Ready there on cards that work, in the order given.
func (s *Server) readyAhead(ctx context.Context, ahead []fleet.Target, view *stateView, rec *recorder) []fleet.Target {
	ctx, cancel := context.WithTimeout(ctx, aheadTimeout)
	defer cancel()
	var peers []fleet.Peer
	for _, m := range ahead {
		if !slices.ContainsFunc(peers, func(p fleet.Peer) bool { return p.Name == m.Peer.Name }) {
			peers = append(peers, *m.Peer)
		}
	}
	held := view.peerReady(ctx, peers)
	var ready []fleet.Target
	for _, m := range ahead {
		on, answered := held[m.Peer.Name]
		switch {
		case on[m.Offer.Recipe.ID]:
			ready = append(ready, m)
			rec.check(checkReadyOnPeer, "Peer", m, verdictPrefer, false, "Ready on "+m.Peer.Name+", and before the member loaded here in the Pool's order")
		case !answered:
			rec.check(checkReadyOnPeer, "Peer", m, verdictInfo, false, m.Peer.Name+" did not answer in time, so the member loaded here goes first")
		default:
			rec.check(checkReadyOnPeer, "Peer", m, verdictInfo, false, "not Ready on "+m.Peer.Name)
		}
	}
	if len(ready) > 0 {
		ready, _ = s.dropDownPeers(ctx, ready, view.peerCards, rec)
	}
	return ready
}

// putAhead is cands, whose first is the member loaded on this Host, with the members listed before it that readyAhead
// finds Ready on a peer in front of it.
func putAhead(cands []candidate, members []fleet.Target, readyAhead func([]fleet.Target) []fleet.Target, rec *recorder) []candidate {
	here := slices.IndexFunc(members, func(m fleet.Target) bool { return sameMember(m, cands[0].target) })
	var ahead []fleet.Target
	for _, m := range members[:here] {
		if m.Peer != nil && slices.ContainsFunc(cands, func(c candidate) bool { return sameMember(c.target, m) }) {
			ahead = append(ahead, m)
		}
	}
	if len(ahead) == 0 {
		return cands
	}
	rec.forget(checkReadyOnPeer, ahead)
	ready := readyAhead(ahead)
	if len(ready) == 0 {
		return cands
	}
	rec.outranked(cands[0].target, memberName(ready[0])+", before it in the Pool's order, is Ready on "+ready[0].Peer.Name)
	out := make([]candidate, 0, len(ready)+len(cands))
	for _, m := range ready {
		c := memberCandidate(m, cands[0].reason, true)
		c.ahead = true
		out = append(out, c)
	}
	return append(out, cands...)
}

// whileThere returns a context that ends with ctx, or once peer p has left watchMisses questions in a row unanswered:
// a connection kept from before p went silent takes a request and never says so. A p that is only slow to begin its
// answer still answers its /ps. began stops the watch, for when p begins to answer; the context lives until cancel.
func (s *Server) whileThere(ctx context.Context, p fleet.Peer) (watched context.Context, began, cancel func()) {
	watched, cancelCtx := context.WithCancel(ctx)
	done, stop := context.WithCancel(watched)
	go func() {
		t := time.NewTicker(s.watchEvery)
		defer t.Stop()
		for misses := 0; misses < watchMisses; {
			select {
			case <-done.Done():
				return
			case <-t.C:
			}
			_, err := s.fetchPS(done, p)
			if pe, ok := errors.AsType[*peerapi.Error](err); err == nil || (ok && pe.Kind == peerapi.KindStatus) {
				misses = 0
				continue
			}
			if done.Err() != nil {
				return
			}
			misses++
		}
		slog.Warn("endpoint: a peer went silent with a request; the next member of the Pool takes it", "host", p.Name)
		s.peers.MarkDown(p.Name)
		cancelCtx()
	}()
	return watched, stop, cancelCtx
}
