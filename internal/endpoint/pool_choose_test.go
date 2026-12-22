package endpoint

import (
	"slices"
	"testing"

	"github.com/vestahq/vesta/internal/cookbook"
	"github.com/vestahq/vesta/internal/deploy"
	"github.com/vestahq/vesta/internal/fleet"
)

// member is a Pool member serving recipe id with a context of ctx tokens, on peer, or on this Host when peer is "".
func member(id string, ctx int, peer string) fleet.Target {
	m := fleet.Target{Offer: cookbook.Offer{Recipe: cookbook.Recipe{ID: id}, Launch: cookbook.Launch{Ctx: ctx}}}
	if peer != "" {
		m.Peer = &fleet.Peer{Name: peer}
	}
	return m
}

// got is cands as "recipe@peer reason [ifActive]" strings, for comparison.
func got(cands []candidate) []string {
	out := make([]string, len(cands))
	for i, c := range cands {
		s := c.target.Offer.Recipe.ID + "@"
		if c.target.Peer != nil {
			s += c.target.Peer.Name
		}
		s += " " + c.reason
		if c.ifActive {
			s += " ifActive"
		}
		out[i] = s
	}
	return out
}

// vicuna on 2026-12-07: a session beyond every member's context. The widest members are qwen4 on the 3090 here,
// whose card is contested, and qwen4 Ready on alpaca. The request goes to alpaca's, not alone to the one here
// that cannot start.
func TestChooseBeyondEveryContextOrdersTheWidestMembers(t *testing.T) {
	members := []fleet.Target{
		member("rtx-3090-24gb/qwen3.8-27b", 150_000, ""),
		member("rtx-5090-32gb/qwen4", 262_144, "alpaca"),
		member("rtx-3090-24gb/qwen4", 262_144, ""),
	}
	contested := func(m fleet.Target) (bool, string) { return m.Offer.Recipe.ID != "rtx-3090-24gb/qwen4", "" }
	ready := func([]fleet.Peer) map[string]map[string]bool {
		return map[string]map[string]bool{"alpaca": {"rtx-5090-32gb/qwen4": true}}
	}
	cands, err := choose("auto", members, "rtx-3090-24gb/qwen3.8-27b", contested, ready, nil, needs{tokens: 300_000}, nil)
	if err != nil {
		t.Fatal(err)
	}
	want := []string{"rtx-5090-32gb/qwen4@alpaca context ifActive", "rtx-5090-32gb/qwen4@alpaca context"}
	if g := got(cands); !slices.Equal(g, want) {
		t.Fatalf("candidates = %q, want %q", g, want)
	}
}

// With every widest member's card free, the one active here goes first, then the rest as loads, all for context.
func TestChooseBeyondEveryContextPrefersTheActiveWidest(t *testing.T) {
	members := []fleet.Target{
		member("a", 262_144, ""),
		member("b", 262_144, ""),
		member("c", 65_536, ""),
	}
	all := func(fleet.Target) (bool, string) { return true, "" }
	cands, err := choose("auto", members, "b", all, nil, nil, needs{tokens: 300_000}, nil)
	if err != nil {
		t.Fatal(err)
	}
	if g, want := got(cands), []string{"b@ context", "a@ context"}; !slices.Equal(g, want) {
		t.Fatalf("candidates = %q, want %q", g, want)
	}
}

// A Group keeps several members loaded: the first in Pool order answers, not whichever the Manager lists first, so the
// Pool never switches while a loaded member can take the request.
func TestLoadedMemberIsTheFirstLoadedInPoolOrder(t *testing.T) {
	members := []fleet.Target{member("a", 0, ""), member("b", 0, ""), member("c", 0, "")}
	none := func() (deploy.Status, bool) { return deploy.Status{}, false }
	loaded := []deploy.Status{{Recipe: "c"}, {Recipe: "b"}}
	if g := loadedMember(members, loaded, none); g != "b" {
		t.Fatalf("loadedMember = %q, want b", g)
	}
	if g := loadedMember(members, nil, none); g != "" {
		t.Fatalf("loadedMember with nothing loaded = %q", g)
	}
	// A peer's member of the same recipe is not this Host's card.
	if g := loadedMember([]fleet.Target{member("b", 0, "alpaca")}, loaded, none); g != "" {
		t.Fatalf("loadedMember = %q for a peer's member", g)
	}
}
