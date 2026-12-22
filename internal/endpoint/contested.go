package endpoint

import (
	"cmp"
	"context"
	"slices"
	"strings"
	"time"

	"github.com/vestahq/vesta/internal/cookbook"
	"github.com/vestahq/vesta/internal/deploy"
	"github.com/vestahq/vesta/internal/fleet"
)

// poolFallback is the reason a request is recorded with when its own Host's card was contested and a peer that serves the
// same model took it (pool_reason; the refusal that moved it is pool_why).
const poolFallback = "fallback"

// poolWhyHeader carries, to the peer, why this Host sent it a request it could not start itself; the peer records it
// as pool_why, honoured only from a peer client.
const poolWhyHeader = "X-Vesta-Pool-Why"

// Contention backoff: a start refused because other applications hold the card is not tried again until the backoff
// has passed or what they hold has dropped by contestedDrop, so a card that stays contested costs one failed start, not
// one per request.
const (
	contestedBackoff = 30 * time.Second
	contestedDrop    = 512 << 20
)

// contestedMemo is a recipe's last start refused for a contested card: its error, what other processes held then and
// until when it stands.
type contestedMemo struct {
	err   error
	other uint64
	known bool // other was read
	until time.Time
}

// contestedRefusal returns the refusal of recipe's last start while it still stands: within contestedBackoff, and while
// the memory other processes hold has not dropped by contestedDrop. nil means a start may be tried.
func (s *Server) contestedRefusal(recipe string) error {
	s.contestedMu.Lock()
	m, ok := s.contested[recipe]
	s.contestedMu.Unlock()
	if !ok {
		return nil
	}
	if time.Now().After(m.until) {
		return nil
	}
	if m.known && s.deps.OtherHolds != nil {
		if now, ok := s.deps.OtherHolds(); ok && now+contestedDrop <= m.other {
			return nil
		}
	}
	return m.err
}

// noteContested remembers the outcome of a start of recipe: a refusal for a contested card stands for the backoff,
// anything else clears it.
func (s *Server) noteContested(recipe string, err error) {
	s.contestedMu.Lock()
	defer s.contestedMu.Unlock()
	if !deploy.IsCardContested(err) {
		delete(s.contested, recipe)
		return
	}
	m := contestedMemo{err: err, until: time.Now().Add(contestedBackoff)}
	if s.deps.OtherHolds != nil {
		m.other, m.known = s.deps.OtherHolds()
	}
	s.contested[recipe] = m
}

// contestedFallbacks are the places a request for local goes when this Host's card is contested: the recipes of the same
// model that run on a peer's cards, peers in Fleet order, as the peer's Offer resolves them. A peer whose cards are down
// or that does not answer, and a recipe whose launch cannot take the request (image, context), are left out.
func (s *Server) contestedFallbacks(ctx context.Context, local cookbook.Offer, n needs, why string) []candidate {
	cat := s.deps.Catalog.Current()
	if cat == nil || local.Recipe.Model == "" {
		return nil
	}
	why = oneLine(why)
	var out []candidate
	for _, p := range fleet.PeersOf(s.deps.Fleet) {
		if s.peers.Down(p.Name) || s.peerCards(ctx, p).err() != nil {
			continue
		}
		for _, r := range cat.Recipes {
			if r.Draft || r.Model != local.Recipe.Model || r.ID == local.Recipe.ID || !slices.Contains(p.Cards, r.Card) {
				continue
			}
			o, err := cat.Offer(r.ID, p.Cards)
			if err != nil || (n.images > 0 && !o.Launch.Vision) || (o.Launch.Ctx != 0 && o.Launch.Ctx < n.tokens) {
				continue
			}
			// The peer resolves what it is sent: an alias when the recipe has one, else its ID.
			o.Alias = cmp.Or(cat.AliasFor(r.ID), r.ID)
			peer := p
			out = append(out, candidate{target: fleet.Target{Offer: o, Peer: &peer}, reason: poolFallback, why: why})
		}
	}
	return out
}

// maxWhy bounds the pool_why a peer is sent.
const maxWhy = 200

// oneLine is s on one line, cut to maxWhy bytes: a header value.
func oneLine(s string) string {
	s = strings.Join(strings.Fields(s), " ")
	if len(s) > maxWhy {
		s = s[:maxWhy]
	}
	return s
}
