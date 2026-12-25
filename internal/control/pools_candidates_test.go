package control

import (
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
	"testing"

	"github.com/vestahq/vesta/internal/cookbook"
	"github.com/vestahq/vesta/internal/cookbook/cookbooktest"
	"github.com/vestahq/vesta/internal/fleet"
)

func getJSON[T any](t *testing.T, h http.Handler, target string) (int, T) {
	t.Helper()
	rec := send(t, h, http.MethodGet, target, "")
	var v T
	if rec.Code == http.StatusOK {
		if err := json.Unmarshal(rec.Body.Bytes(), &v); err != nil {
			t.Fatalf("%s: %v", rec.Body, err)
		}
	}
	return rec.Code, v
}

func TestPoolsCandidatesSaysWhoCannotJoinAndWhy(t *testing.T) {
	d, f, h := editDeps(t)
	if err := os.WriteFile(filepath.Join(f.Dir, "vesta", "plans.json"),
		[]byte(`{"max": {"provider": "anthropic", "kind": "subscription", "models": ["sonnet", "opus"]}, "pay": {"provider": "zai", "kind": "pay-per-token", "models": ["glm"]}}`), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := d.Reload(); err != nil {
		t.Fatal(err)
	}
	// "auto" lists m and n; a Registry's Pool lists none of the file's entries.
	code, got := getJSON[CandidatesReply](t, h, "/pools/candidates?pool=zeta")
	if code != http.StatusOK || len(got.Aliases) != 2 {
		t.Fatalf("%d %+v", code, got)
	}
	byAlias := map[string]AliasCandidate{}
	for _, a := range got.Aliases {
		byAlias[a.Alias] = a
	}
	if n := byAlias["n"]; n.CanAdd || n.Why != "already a member" || n.Host != "test" || n.Capability != "chat" {
		t.Errorf("n = %+v", n)
	}
	if m := byAlias["m"]; !m.CanAdd || m.Why != "" || m.Ctx == 0 {
		t.Errorf("m = %+v", m)
	}
	models := map[string]ModelCandidate{}
	for _, m := range got.Models {
		models[m.Plan+":"+m.Model] = m
	}
	if len(models) != 3 || !models["max:opus"].CanAdd || models["pay:glm"].CanAdd || models["pay:glm"].Why == "" {
		t.Errorf("models = %+v", got.Models)
	}

	d.Catalog.Current().Pools["reg"] = cookbook.Pool{Members: []cookbook.PoolMember{{Plan: "max", Model: "sonnet"}}}
	_, reg := getJSON[CandidatesReply](t, h, "/pools/candidates?pool=reg")
	for _, m := range reg.Models {
		if m.Plan == "max" && m.Model == "sonnet" == m.CanAdd {
			t.Errorf("registry pool: %+v", m)
		}
	}
	if code, _ := getJSON[CandidatesReply](t, h, "/pools/candidates?pool=ghost"); code != http.StatusNotFound {
		t.Errorf("unknown pool: %d", code)
	}
	if code, _ := getJSON[CandidatesReply](t, h, "/pools/candidates"); code != http.StatusBadRequest {
		t.Errorf("no pool: %d", code)
	}
}

func TestPoolsCandidatesListsAnAliasAPeerServes(t *testing.T) {
	d, _, _ := editDeps(t)
	fl, err := fleet.Open(t.TempDir(), "test")
	if err != nil {
		t.Fatal(err)
	}
	if err := fl.Put(fleet.Peer{Name: "vicuna", URL: "http://127.0.0.1:1", Cards: []string{cookbooktest.Card}}); err != nil {
		t.Fatal(err)
	}
	d.Host.Cards = nil // this Host serves none of the Aliases: the peer serves all of them
	d.Fleet = fl
	code, got := getJSON[CandidatesReply](t, Handler(d), "/pools/candidates?pool=zeta")
	if code != http.StatusOK || len(got.Aliases) != 2 {
		t.Fatalf("%d %+v", code, got)
	}
	for _, a := range got.Aliases {
		if a.Host != "vicuna" || a.Capability != "chat" {
			t.Errorf("%s: %+v, want chat served by vicuna", a.Alias, a)
		}
		if a.Alias == "m" && !a.CanAdd {
			t.Errorf("m is not a member of zeta and a peer serves it: %+v", a)
		}
	}
}

func TestPoolsCandidatesIsOnTheBrowserAllowlist(t *testing.T) {
	if !UIRoute(http.MethodGet, "/pools/candidates") || !PeerRoute(http.MethodGet, "/pools/candidates") {
		t.Error("the web UI may not call GET /pools/candidates")
	}
}

func TestPoolsCookbookBlockAndMetricsHead(t *testing.T) {
	_, f, h := editDeps(t)
	head := f.Git(t, "rev-parse", "HEAD")
	_, got := getJSON[PoolsReply](t, h, "/pools")
	b := got.Cookbook
	if b == nil || b.Head != head || b.Dirty || b.PoolsBase["auto"] != poolsBase(t, f, "auto") || len(b.PoolsBase) != 3 {
		t.Fatalf("cookbook = %+v", b)
	}
	if auto := b.Pools["auto"]; len(auto.Members) == 0 || auto.Strategies == nil {
		t.Errorf("the Pool's entry as written: %+v", auto)
	}
	if err := os.WriteFile(filepath.Join(f.Dir, "vesta", "pools.json"), []byte(handPools+"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, got = getJSON[PoolsReply](t, h, "/pools"); !got.Cookbook.Dirty {
		t.Error("a changed pools.json is not dirty")
	}
	if _, m := getJSON[MetricsReply](t, h, "/metrics"); m.CookbookHead != head {
		t.Errorf("cookbook_head = %q, want %q", m.CookbookHead, head)
	}
}
