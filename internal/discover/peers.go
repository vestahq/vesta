package discover

import (
	"context"
	"log/slog"
	"sync"
	"time"

	"github.com/vestahq/vesta/internal/fleet"
	"github.com/vestahq/vesta/internal/peerapi"
	"github.com/vestahq/vesta/internal/telemetry"
)

const (
	peerTimeout = 2 * time.Second  // bounds one peer's reply
	peerTTL     = 60 * time.Second // how long a reply is reused
	// failureTTL is how long a failed read is reused: enough for the reads of one page load, short enough that a peer
	// that answers again shows at the next.
	failureTTL = 5 * time.Second
	// failureLogEvery is how often a peer that keeps failing is logged, after the first time.
	failureLogEvery = time.Hour
)

// PeerSpeeds reads the peers' measured speeds from their /v1/vesta/measured and keeps each reply for a minute, so
// the Models view does not wait on the Fleet every time it loads. A failed read is kept for failureTTL, and not at all
// when it failed because the caller left, which says nothing of the peer.
type PeerSpeeds struct {
	client *peerapi.Client // nil: the shared transport
	now    func() time.Time

	mu    sync.Mutex
	cache map[string]peerReply // by peer name
	// failing has the peers whose last read failed: since when, and when that was last logged.
	failing map[string]outage
}

type outage struct{ since, logged time.Time }

type peerReply struct {
	at     time.Time
	speeds map[string]telemetry.Speed // nil when the peer could not be read
	room   map[string]string          // nil when the peer sends none (an older vesta)
	// installed is whether each recipe is installed there; nil when the peer sends none (an older vesta).
	installed map[string]bool
}

// NewPeerSpeeds returns an empty PeerSpeeds.
func NewPeerSpeeds() *PeerSpeeds {
	return &PeerSpeeds{now: time.Now, cache: map[string]peerReply{}, failing: map[string]outage{}}
}

// Get returns each peer's speeds by recipe id, its room verdicts and install states by recipe id (nil when it sends
// none; see fit.Rooms), and its status: "ok", or "unreachable" when it has no token, did not answer, or answered with an error.
// Peers are asked in parallel.
func (p *PeerSpeeds) Get(ctx context.Context, peers []fleet.Peer, token func(name string) (string, bool)) (
	map[string]map[string]telemetry.Speed, map[string]map[string]string, map[string]map[string]bool, map[string]string) {
	replies := make([]peerReply, len(peers))
	var wg sync.WaitGroup
	for i, peer := range peers {
		p.mu.Lock()
		r, ok := p.cache[peer.Name]
		p.mu.Unlock()
		if ok && p.now().Sub(r.at) < r.ttl() {
			replies[i] = r
			continue
		}
		wg.Go(func() {
			r, err := p.fetch(ctx, peer, token)
			if err != nil {
				if ctx.Err() != nil {
					return // the caller left: the reply goes nowhere, and the next caller asks
				}
				r = peerReply{}
			}
			r.at = p.now()
			p.mu.Lock()
			p.cache[peer.Name] = r
			p.mu.Unlock()
			p.logOutcome(peer.Name, err)
			replies[i] = r
		})
	}
	wg.Wait()
	speeds := make(map[string]map[string]telemetry.Speed, len(peers))
	room := make(map[string]map[string]string, len(peers))
	installed := make(map[string]map[string]bool, len(peers))
	status := make(map[string]string, len(peers))
	for i, peer := range peers {
		if replies[i].speeds == nil {
			status[peer.Name] = "unreachable"
			continue
		}
		speeds[peer.Name], room[peer.Name], status[peer.Name] = replies[i].speeds, replies[i].room, "ok"
		installed[peer.Name] = replies[i].installed
	}
	return speeds, room, installed, status
}

// ttl is how long r is reused.
func (r peerReply) ttl() time.Duration {
	if r.speeds == nil {
		return failureTTL
	}
	return peerTTL
}

// logOutcome logs a read of peer name that ended with err: a warning when it starts to fail and once every
// failureLogEvery while it goes on, and a line when it answers again.
func (p *PeerSpeeds) logOutcome(name string, err error) {
	now := p.now()
	p.mu.Lock()
	defer p.mu.Unlock()
	o, failing := p.failing[name]
	switch {
	case err == nil && failing:
		delete(p.failing, name)
		slog.Info("discover: the peer's models can be read again", "host", name, "after", now.Sub(o.since).Round(time.Second))
	case err != nil && (!failing || now.Sub(o.logged) >= failureLogEvery):
		if !failing {
			o.since = now
		}
		o.logged = now
		p.failing[name] = o
		slog.Warn("discover: cannot read the peer's models; the Models view shows it as unreachable", "host", name, "reason", peerapi.Reason(err), "err", err)
	}
}

func (p *PeerSpeeds) fetch(ctx context.Context, peer fleet.Peer, token func(string) (string, bool)) (peerReply, error) {
	var body struct {
		Recipes   map[string]telemetry.Speed `json:"recipes"`
		Room      map[string]string          `json:"room"`
		Installed map[string]bool            `json:"installed"`
	}
	if err := p.client.Get(ctx, peer, token, peerapi.Measured, peerTimeout, &body); err != nil {
		return peerReply{}, err
	}
	if body.Recipes == nil {
		body.Recipes = map[string]telemetry.Speed{}
	}
	return peerReply{speeds: body.Recipes, room: body.Room, installed: body.Installed}, nil
}
