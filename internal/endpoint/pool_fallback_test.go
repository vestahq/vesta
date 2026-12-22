package endpoint

import (
	"errors"
	"net/http"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/vestahq/vesta/internal/deploy"
	"github.com/vestahq/vesta/internal/fit"
	"github.com/vestahq/vesta/internal/fleet"
)

// A member here that cannot start leaves the Pool's request to the member on a peer, whatever the cause.
func TestFleetPoolTriesThePeerWhenThisHostsMemberCannotStart(t *testing.T) {
	for _, c := range []struct {
		name string
		err  error
	}{{"held", deploy.ErrHeld}, {"gpu lost", deploy.ErrGPULost}, {"gpu unusable", deploy.ErrGPUUnusable}, {"not installed", fit.ErrNotInstalled}, {"no room", deploy.ErrNoRoom}} {
		t.Run(c.name, func(t *testing.T) {
			p := newFakePeer(t, "") // the peer holds nothing, so both members are loads: here first, then the peer
			h := fleetPoolHarness(t, p, "")
			h.mgr.err = c.err
			rr := h.do("POST", "/v1/chat/completions", "Bearer key-omp", textChat)
			if rr.Code != http.StatusOK || len(h.mgr.calls) != 1 {
				t.Fatalf("code %d, Acquire %v; want the member here tried once and the peer's answer", rr.Code, h.mgr.calls)
			}
			if _, body := p.forwarded(t); body["model"] != "elsewhere" {
				t.Fatalf("peer got model %v, want elsewhere", body["model"])
			}
		})
	}
}

// A peer that refuses a request before serving it (its answer says so) leaves the Pool to the next member; the Pool's
// own answer is the peer's refusal only when no member takes the request.
func TestFleetPoolMovesOnFromAPeersRefusal(t *testing.T) {
	for _, status := range []int{http.StatusConflict, http.StatusNotFound, http.StatusServiceUnavailable} {
		p := newFakePeer(t, idOther) // Ready there, so it is asked first
		p.refuse = status
		h := fleetPoolHarness(t, p, "")
		rr := h.do("POST", "/v1/chat/completions", "Bearer key-omp", textChat)
		if len(h.mgr.calls) != 1 || acquired(t, h) != idCoder {
			t.Fatalf("peer refused with %d: code %d, Acquire %v; want %s loaded here", status, rr.Code, h.mgr.calls, idCoder)
		}
	}
}

func TestFleetPoolAnswersWithThePeersRefusalWhenNoMemberTakesTheRequest(t *testing.T) {
	p := newFakePeer(t, idOther)
	p.refuse = http.StatusConflict
	h := fleetPoolHarness(t, p, "")
	rr := h.do("POST", "/v1/chat/completions", "Bearer key-omp", `{"model":"away","messages":[]}`)
	if rr.Code != http.StatusConflict || !strings.Contains(rr.Body.String(), "refused by the peer") {
		t.Fatalf("code %d body %s; want the peer's 409", rr.Code, rr.Body)
	}
	if len(h.mgr.calls) != 0 {
		t.Fatalf("Acquire %v, want none", h.mgr.calls)
	}
}

// A peer without the header (an older vesta) answers its refusal to the client, as it did.
func TestFleetPoolRelaysARefusalFromAPeerThatDoesNotMarkIt(t *testing.T) {
	p := newFakePeer(t, idOther)
	p.refuse, p.oldPeer = http.StatusConflict, true
	h := fleetPoolHarness(t, p, "")
	rr := h.do("POST", "/v1/chat/completions", "Bearer key-omp", textChat)
	if rr.Code != http.StatusConflict || len(h.mgr.calls) != 0 {
		t.Fatalf("code %d, Acquire %v; want the old peer's 409 relayed and nothing loaded here", rr.Code, h.mgr.calls)
	}
}

// What a Host marks as a refusal before serving, to a peer client only.
func TestRefusalsToAPeerAreMarkedNotStarted(t *testing.T) {
	const chat = `{"model":"inkling","messages":[]}`
	for _, c := range []struct {
		name, key, body string
		setup           func(*harness)
		wantMarked      bool
		wantCode        int
	}{
		{"start fails", "Bearer key-peer", chat, func(h *harness) { h.mgr.err = deploy.ErrNoRoom }, true, http.StatusConflict},
		{"start fails for a client", "Bearer key-omp", chat, func(h *harness) { h.mgr.err = deploy.ErrNoRoom }, false, http.StatusConflict},
		{"unknown model", "Bearer key-peer", `{"model":"nope","messages":[]}`, func(*harness) {}, true, http.StatusNotFound},
		{"shutting down", "Bearer key-peer", chat, func(h *harness) { close(h.stop) }, true, http.StatusServiceUnavailable},
	} {
		t.Run(c.name, func(t *testing.T) {
			h := newHarness("http://127.0.0.1:1")
			c.setup(h)
			rr := h.do("POST", "/v1/chat/completions", c.key, c.body)
			if rr.Code != c.wantCode || (rr.Header().Get(notStartedHeader) != "") != c.wantMarked {
				t.Fatalf("code %d, %s %q; want %d, marked %v", rr.Code, notStartedHeader, rr.Header().Get(notStartedHeader), c.wantCode, c.wantMarked)
			}
		})
	}
}

// A request the member holding this Host's card serves waits for no peer: not for its /status either.
func TestFleetPoolActiveMemberHereDoesNotWaitForASlowPeerStatus(t *testing.T) {
	p := newFakePeer(t, idOther)
	p.statusDelay = 3 * time.Second
	h := fleetPoolHarness(t, p, idCoder)
	start := time.Now()
	h.do("POST", "/v1/chat/completions", "Bearer key-omp", textChat)
	if d := time.Since(start); d > peerStateTimeout/2 {
		t.Fatalf("the request waited %v for a peer it did not need", d)
	}
	if got := acquired(t, h); got != idCoder {
		t.Fatalf("acquired %s, want the active %s", got, idCoder)
	}
	if n := p.statusCalls.Load() + p.psCalls.Load(); n != 0 {
		t.Fatalf("%d calls to the peer's /status and /ps, want none", n)
	}
}

// A lost card on a peer still takes its members out when the request needs a peer.
func TestFleetPoolAsksPeerStatusWhenNoMemberHereHoldsTheCard(t *testing.T) {
	p := newFakePeer(t, idOther)
	p.lost = []string{"0000:01:00.0"}
	h := fleetPoolHarness(t, p, "")
	h.do("POST", "/v1/chat/completions", "Bearer key-omp", textChat)
	if got := acquired(t, h); got != idCoder || p.statusCalls.Load() != 1 {
		t.Fatalf("acquired %s after %d /status reads; want %s loaded here, peer skipped for its lost card", got, p.statusCalls.Load(), idCoder)
	}
}

func TestChooseDropsLostPeersOnlyWhenTheActiveMemberHereDoesNotServe(t *testing.T) {
	members := []fleet.Target{member("a", 65_536, ""), member("b", 65_536, "vicuna")}
	all := func(fleet.Target) (bool, string) { return true, "" }
	var asked int
	lost := func(ms []fleet.Target) ([]fleet.Target, error) {
		asked++
		return slices.DeleteFunc(slices.Clone(ms), func(m fleet.Target) bool { return m.Peer != nil }), deploy.ErrGPULost
	}
	if _, err := choose("auto", members, "a", all, nil, lost, needs{}, nil); err != nil || asked != 0 {
		t.Fatalf("err %v, lost cards read %d times, want 0 with the active member here serving", err, asked)
	}
	cands, err := choose("auto", members, "", all, nil, lost, needs{}, nil)
	if err != nil || asked != 1 || !slices.Equal(got(cands), []string{"a@ first"}) {
		t.Fatalf("err %v, read %d, candidates %q; want the peer dropped, a to load", err, asked, got(cands))
	}
	onlyPeer := []fleet.Target{member("b", 65_536, "vicuna")}
	if _, err := choose("auto", onlyPeer, "a", all, nil, lost, needs{}, nil); !errors.Is(err, deploy.ErrGPULost) {
		t.Fatalf("err %v, want ErrGPULost when every member's peer lost a card", err)
	}
}
