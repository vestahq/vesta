package endpoint

import (
	"context"
	"errors"
	"slices"
	"testing"

	"github.com/vestahq/vesta/internal/clients"
	"github.com/vestahq/vesta/internal/deploy"
	"github.com/vestahq/vesta/internal/fleet"
)

// Serving decides with no recorder; a recorder must change nothing of what is decided, and every member and test
// applied must leave one Check, once.
func TestChooseDecidesTheSameWithARecorder(t *testing.T) {
	fit := func(bad ...string) func(fleet.Target) (bool, string) {
		return func(m fleet.Target) (bool, string) { return !slices.Contains(bad, m.Offer.Recipe.ID), "card held" }
	}
	vision := func(m fleet.Target) fleet.Target { m.Offer.Launch.Vision = true; return m }
	ready := func(recipe string) func([]fleet.Peer) map[string]map[string]bool {
		return func([]fleet.Peer) map[string]map[string]bool {
			return map[string]map[string]bool{"alpaca": {recipe: true}}
		}
	}
	lost := func(ms []fleet.Target) ([]fleet.Target, error) {
		return slices.DeleteFunc(slices.Clone(ms), func(m fleet.Target) bool { return m.Peer != nil }), deploy.ErrGPULost
	}
	for _, c := range []struct {
		name    string
		members []fleet.Target
		active  string
		fit     func(fleet.Target) (bool, string)
		peers   func([]fleet.Peer) map[string]map[string]bool
		drop    func([]fleet.Target) ([]fleet.Target, error)
		n       needs
		want    []string
		wantErr error
	}{
		{"vision", []fleet.Target{member("a", 0, ""), vision(member("b", 0, ""))}, "", fit(), nil, nil, needs{images: 1}, []string{"b@ first"}, nil},
		{"no vision", []fleet.Target{member("a", 0, "")}, "", fit(), nil, nil, needs{images: 1}, nil, errNoVision},
		{"context", []fleet.Target{member("a", 1000, ""), member("b", 9000, "")}, "", fit(), nil, nil, needs{tokens: 5000}, []string{"b@ first"}, nil},
		{"context beyond all", []fleet.Target{member("a", 1000, ""), member("b", 2000, "")}, "", fit(), nil, nil, needs{tokens: 5000}, []string{"b@ context"}, nil},
		{"loaded member", []fleet.Target{member("a", 0, ""), member("b", 0, "")}, "b", fit(), nil, nil, needs{}, []string{"b@ ready", "a@ first"}, nil},
		{"contested card", []fleet.Target{member("a", 0, ""), member("b", 0, "")}, "", fit("a"), nil, nil, needs{}, []string{"b@ first"}, nil},
		{"nothing fits", []fleet.Target{member("a", 0, ""), member("b", 0, "")}, "", fit("a", "b"), nil, nil, needs{}, []string{"a@ first", "b@ first"}, nil},
		{"ready on a peer", []fleet.Target{member("a", 0, ""), member("b", 0, "alpaca")}, "", fit(), ready("b"), nil, needs{}, []string{"b@alpaca ready ifActive", "a@ first", "b@alpaca first"}, nil},
		{"active here, peer not asked", []fleet.Target{member("a", 0, ""), member("b", 0, "alpaca")}, "a", fit(), ready("b"), lost, needs{}, []string{"a@ ready", "b@alpaca first"}, nil},
		{"lost card on a peer", []fleet.Target{member("a", 0, ""), member("b", 0, "alpaca")}, "", fit(), nil, lost, needs{}, []string{"a@ first"}, nil},
		{"only a lost peer", []fleet.Target{member("b", 0, "alpaca")}, "", fit(), nil, lost, needs{}, nil, deploy.ErrGPULost},
	} {
		t.Run(c.name, func(t *testing.T) {
			served, err := choose("auto", c.members, c.active, c.fit, c.peers, c.drop, c.n, nil)
			rec := &recorder{}
			explained, err2 := choose("auto", c.members, c.active, c.fit, c.peers, c.drop, c.n, rec)
			if !errors.Is(err, c.wantErr) || !errors.Is(err2, c.wantErr) {
				t.Fatalf("errors %v / %v, want %v", err, err2, c.wantErr)
			}
			if !slices.Equal(got(served), got(explained)) || (c.wantErr == nil && !slices.Equal(got(served), c.want)) {
				t.Fatalf("served %q, explained %q, want %q", got(served), got(explained), c.want)
			}
			seen := map[string]int{}
			for _, ck := range rec.checks {
				if ck.ID == checkVision || ck.ID == checkContext {
					seen[ck.ID+" "+ck.Member+ck.Host]++
				}
			}
			for k, n := range seen {
				if n != 1 {
					t.Errorf("check %q recorded %d times, want once", k, n)
				}
			}
		})
	}
}

// The checks say what each test did to each member, for the member a request cannot go to as for the one it does.
func TestChooseRecordsWhyAMemberDropped(t *testing.T) {
	members := []fleet.Target{member("a", 1000, ""), member("b", 9000, ""), member("c", 9000, "")}
	fit := func(m fleet.Target) (bool, string) { return m.Offer.Recipe.ID != "b", "needs 20 GiB, 4 free" }
	rec := &recorder{}
	if _, err := choose("auto", members, "", fit, nil, nil, needs{tokens: 5000}, rec); err != nil {
		t.Fatal(err)
	}
	want := map[string]string{"context a": checkContext + "/fail", "context b": checkContext + "/pass", "fits b": checkFits + "/fail"}
	for _, ck := range rec.checks {
		if w, ok := want[ck.ID+" "+ck.Member]; ok && w != ck.ID+"/"+ck.Verdict {
			t.Errorf("%s %s: verdict %s, want %s", ck.ID, ck.Member, ck.Verdict, w)
		}
		if ck.ID == checkFits && ck.Member == "b" && ck.Why != "needs 20 GiB, 4 free" {
			t.Errorf("fits b: why %q", ck.Why)
		}
	}
}

// A decision reads the card through cardReader alone, so it cannot start anything; with a recorder the Pool's
// answer is the same as serving's.
func TestDecideSameWithARecorder(t *testing.T) {
	h := poolHarness(idBasalt)
	in := poolIn{client: clients.Client{Harness: "omp"}, model: "auto", needs: needs{tokens: 10}, cards: h.mgr}
	served, pool, _, _, err := h.srv.decide(context.Background(), in, nil)
	rec := &recorder{}
	explained, pool2, _, _, err2 := h.srv.decide(context.Background(), in, rec)
	if err != nil || err2 != nil || pool != "auto" || pool2 != "auto" || !slices.Equal(got(served), got(explained)) {
		t.Fatalf("served %q (%v), explained %q (%v)", got(served), err, got(explained), err2)
	}
	if len(h.mgr.calls) != 0 {
		t.Fatalf("a decision started %v", h.mgr.calls)
	}
	ids := map[string]bool{}
	for _, ck := range rec.checks {
		ids[ck.ID] = true
	}
	for _, id := range []string{checkServed, checkHost, checkStep, checkVision, checkContext, checkFits, checkGroup, checkLoaded} {
		if !ids[id] {
			t.Errorf("no %q check recorded", id)
		}
	}
}
