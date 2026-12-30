package control

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/vestahq/vesta/internal/cookbook"
	"github.com/vestahq/vesta/internal/cookbook/cookbooktest"
)

// handPools is a pools.json as its owner keeps it: not sorted, mixed styles, and one Pool ("other") with a problem the
// Cookbook already had.
const handPools = `{
  "auto": ["m", "n"],
  "zeta": {"members": ["n"],   "unknown": "drop"},
  "other": ["ghost"]
}
`

// editDeps is draftDeps with a second Alias and handPools committed and pushed.
func editDeps(t *testing.T) (Deps, cookbooktest.Fixture, http.Handler) {
	t.Helper()
	d, f := draftDeps(t)
	write := func(rel, body string) {
		if err := os.WriteFile(filepath.Join(f.Dir, rel), []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.MkdirAll(filepath.Join(f.Dir, "vesta"), 0o755); err != nil {
		t.Fatal(err)
	}
	write("vesta/aliases.json", `{"m": "`+cookbooktest.BaseID+`", "n": "`+cookbooktest.BaseID+`"}`+"\n")
	write("vesta/pools.json", handPools)
	f.Git(t, "add", "-A")
	f.Git(t, "commit", "-q", "-m", "pools")
	f.Git(t, "push", "-q")
	if err := d.Reload(); err != nil {
		t.Fatal(err)
	}
	return d, f, Handler(d)
}

func poolsBase(t *testing.T, f cookbooktest.Fixture, name string) string {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join(f.Dir, "vesta", "pools.json"))
	if err != nil {
		t.Fatal(err)
	}
	base, err := cookbook.PoolBase(raw, name)
	if err != nil {
		t.Fatal(err)
	}
	return base
}

// edit posts an edit of auto to h and decodes the answer.
func edit(t *testing.T, h http.Handler, body string) (int, map[string]any) {
	t.Helper()
	rec := send(t, h, http.MethodPost, "/pools/edit", body)
	var got map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil {
		t.Fatalf("%d %s", rec.Code, rec.Body)
	}
	return rec.Code, got
}

func readPools(t *testing.T, f cookbooktest.Fixture) string {
	t.Helper()
	b, err := os.ReadFile(filepath.Join(f.Dir, "vesta", "pools.json"))
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

func TestPoolsEditSplicesOneEntryCommitsPushesAndReloads(t *testing.T) {
	d, f, h := editDeps(t)
	base := poolsBase(t, f, "auto")
	otherBase := poolsBase(t, f, "other")
	head := f.Git(t, "rev-parse", "HEAD")
	code, got := edit(t, h, `{"pool":"auto","base":"`+base+`","members":["n","m"],"strategies":["step"]}`)
	if code != http.StatusOK {
		t.Fatalf("%d %v", code, got)
	}
	want := strings.Replace(handPools, `["m", "n"]`, `{"members": ["n", "m"], "strategies": ["step"]}`, 1)
	if now := readPools(t, f); now != want {
		t.Fatalf("pools.json:\n%s\nwant\n%s", now, want)
	}
	if poolsBase(t, f, "other") != otherBase {
		t.Error("another Pool's entry changed")
	}
	if got["base"] != poolsBase(t, f, "auto") || got["base"] == base {
		t.Errorf("base = %v, want the new entry's hash", got["base"])
	}
	if got["commit"] != f.Git(t, "rev-parse", "HEAD") || got["commit"] == head || got["push_error"] != "" {
		t.Errorf("reply %v", got)
	}
	if files := f.Git(t, "show", "--name-only", "--format=%s", "HEAD"); files != "Pool auto: members n, m; strategies step\n\nvesta/pools.json" {
		t.Errorf("the commit holds %q", files)
	}
	if f.RemoteGit(t, "rev-parse", "HEAD") != f.Git(t, "rev-parse", "HEAD") {
		t.Error("the commit was not pushed")
	}
	if p := d.Catalog.Current().Pools["auto"]; len(p.Members) != 2 || p.Members[0].Alias != "n" || len(p.Strategies) != 1 {
		t.Errorf("this Host still serves %+v", p)
	}
	diff, _ := got["diff"].(string)
	if !strings.Contains(diff, "-  \"auto\": [\"m\", \"n\"],") || !strings.Contains(diff, "+  \"auto\": {\"members\"") ||
		strings.Contains(diff, "-  \"zeta\"") || strings.Contains(diff, "+  \"zeta\"") {
		t.Errorf("diff:\n%s", diff)
	}
}

// The editor sends every Strategy of the Pool back, so a save of anything else keeps the order Strategy; Apply proposed
// order, which sends members alone, keeps it too, and GET /pools hands it to the editor.
func TestPoolsEditAndOrderKeepTheOrderStrategy(t *testing.T) {
	d, f, h := editDeps(t)
	if code, got := edit(t, h, `{"pool":"auto","base":"`+poolsBase(t, f, "auto")+`","members":["n","m"],"strategies":["order"]}`); code != http.StatusOK {
		t.Fatalf("%d %v", code, got)
	}
	var reply PoolsReply
	if err := json.Unmarshal(send(t, h, http.MethodGet, "/pools", "").Body.Bytes(), &reply); err != nil {
		t.Fatal(err)
	}
	if got := reply.Cookbook.Pools["auto"].Strategies; len(got) != 1 || got[0] != "order" {
		t.Fatalf("GET /pools gives the editor strategies %q", got)
	}
	for _, p := range reply.Pools {
		if p.Order != (p.Name == "auto") {
			t.Errorf("Pool %s: order %v", p.Name, p.Order)
		}
	}
	if rec := send(t, h, http.MethodPost, "/pools/order", `{"pool":"auto","members":["m","n"]}`); rec.Code != http.StatusOK {
		t.Fatalf("%d %s", rec.Code, rec.Body)
	}
	if p := d.Catalog.Current().Pools["auto"]; !p.InOrder() || p.Members[0].Alias != "m" {
		t.Fatalf("after the new order: %+v", p)
	}
}

func TestPoolsEditIsStaleOnlyWhenThePoolsOwnEntryChanged(t *testing.T) {
	_, f, h := editDeps(t)
	base := poolsBase(t, f, "auto")
	// An edit of another Pool does not make auto's base stale.
	if code, got := edit(t, h, `{"pool":"zeta","base":"`+poolsBase(t, f, "zeta")+`","members":["m"]}`); code != http.StatusOK {
		t.Fatalf("zeta: %d %v", code, got)
	}
	if code, got := edit(t, h, `{"pool":"auto","base":"`+base+`","members":["n"]}`); code != http.StatusOK {
		t.Fatalf("auto after zeta: %d %v", code, got)
	}
	// The same base after auto itself changed is stale, and says what the Pool is now.
	before := readPools(t, f)
	code, got := edit(t, h, `{"pool":"auto","base":"`+base+`","members":["m"]}`)
	now, _ := got["now"].(map[string]any)
	if code != http.StatusConflict || got["code"] != "stale" || now["base"] != poolsBase(t, f, "auto") || now["pool"] == nil {
		t.Fatalf("%d %v", code, got)
	}
	if readPools(t, f) != before {
		t.Error("a stale edit wrote the file")
	}
}

func TestPoolsEditRefusesUncommittedChangesUnlessIncluded(t *testing.T) {
	_, f, h := editDeps(t)
	base := poolsBase(t, f, "auto")
	hand := strings.Replace(handPools, `["ghost"]`, `["ghost", "m"]`, 1)
	if err := os.WriteFile(filepath.Join(f.Dir, "vesta", "pools.json"), []byte(hand), 0o644); err != nil {
		t.Fatal(err)
	}
	head := f.Git(t, "rev-parse", "HEAD")
	code, got := edit(t, h, `{"pool":"auto","base":"`+base+`","members":["n"]}`)
	now, _ := got["now"].(map[string]any)
	if diff, _ := now["diff"].(string); code != http.StatusConflict || got["code"] != "local_changes" || !strings.Contains(diff, `+  "other": ["ghost", "m"]`) {
		t.Fatalf("%d %v", code, got)
	}
	if f.Git(t, "rev-parse", "HEAD") != head || readPools(t, f) != hand {
		t.Error("a refused edit changed the checkout")
	}
	// A dry run is refused the same way: it would show a diff the save then could not make.
	if code, got := edit(t, h, `{"pool":"auto","base":"`+base+`","dry":true,"members":["n"]}`); code != http.StatusConflict || got["code"] != "local_changes" {
		t.Errorf("dry: %d %v", code, got)
	}
	if code, got := edit(t, h, `{"pool":"auto","base":"`+base+`","include_local_changes":true,"members":["n"]}`); code != http.StatusOK {
		t.Fatalf("included: %d %v", code, got)
	}
	if saved := f.Git(t, "show", "HEAD:vesta/pools.json"); !strings.Contains(saved, `["ghost", "m"]`) || !strings.Contains(saved, `"auto": ["n"]`) {
		t.Errorf("the commit lacks the local change or the edit:\n%s", saved)
	}
}

func TestPoolsEditChecksTheCatalogAndReportsOnlyNewProblems(t *testing.T) {
	d, f, h := editDeps(t)
	base := poolsBase(t, f, "auto")
	before := readPools(t, f)
	head := f.Git(t, "rev-parse", "HEAD")
	// "other" already names an Alias that is not one; that does not block an edit of auto, and is not reported.
	code, got := edit(t, h, `{"pool":"auto","base":"`+base+`","members":["m","nowhere"]}`)
	problems, _ := got["problems"].([]any)
	if code != http.StatusBadRequest || len(problems) != 1 || !strings.Contains(problems[0].(string), `"nowhere"`) || strings.Contains(problems[0].(string), "ghost") {
		t.Fatalf("%d %v", code, got)
	}
	if readPools(t, f) != before || f.Git(t, "rev-parse", "HEAD") != head {
		t.Error("a refused edit changed the checkout")
	}
	if len(d.Catalog.Current().Pools["auto"].Members) != 2 {
		t.Error("a refused edit changed the Catalog in use")
	}
	// A dry run reports the same problems as a 200, with the diff, and writes nothing.
	code, got = edit(t, h, `{"pool":"auto","base":"`+base+`","dry":true,"members":["m","nowhere"]}`)
	problems, _ = got["problems"].([]any)
	if diff, _ := got["diff"].(string); code != http.StatusOK || len(problems) != 1 || !strings.Contains(diff, `+  "auto": ["m", "nowhere"]`) || got["commit"] != "" {
		t.Fatalf("dry: %d %v", code, got)
	}
	if readPools(t, f) != before || f.Git(t, "rev-parse", "HEAD") != head || got["base"] != base {
		t.Error("a dry run changed the checkout, or its base is not the file's")
	}
	// A valid dry run has no problems and commits nothing either.
	code, got = edit(t, h, `{"pool":"auto","base":"`+base+`","dry":true,"members":["n","m"]}`)
	if problems, _ = got["problems"].([]any); code != http.StatusOK || len(problems) != 0 || got["diff"] == "" {
		t.Fatalf("dry, valid: %d %v", code, got)
	}
	if f.Git(t, "rev-parse", "HEAD") != head {
		t.Error("a dry run committed")
	}
	// A change that fixes nothing and breaks nothing in a Pool with a problem is accepted: only new problems count.
	if code, got := edit(t, h, `{"pool":"other","base":"`+poolsBase(t, f, "other")+`","members":["ghost","m"]}`); code != http.StatusOK {
		t.Errorf("another entry of a Pool with a problem: %d %v", code, got)
	}
}

func TestPoolsEditAnswers404For503And400(t *testing.T) {
	d, f, h := editDeps(t)
	base := poolsBase(t, f, "auto")
	for body, want := range map[string]int{
		`{"pool":"registry-pool","base":"` + base + `","members":["m"]}`: http.StatusNotFound,
		`{"pool":"auto","members":["m"]}`:                                http.StatusBadRequest, // no base
		`{"members":["m"],"base":"` + base + `"}`:                        http.StatusBadRequest, // no pool
		`{"pool":"auto","base":"` + base + `","members":[]}`:             http.StatusBadRequest, // no members: the check
		`{"pool":"auto","base":"` + base + `","nope":1}`:                 http.StatusBadRequest, // unknown field
	} {
		if rec := send(t, h, http.MethodPost, "/pools/edit", body); rec.Code != want {
			t.Errorf("%s: %d %s, want %d", body, rec.Code, rec.Body, want)
		}
	}
	d.Drafts = nil
	if rec := send(t, Handler(d), http.MethodPost, "/pools/edit", `{"pool":"auto","base":"`+base+`","members":["m"]}`); rec.Code != http.StatusServiceUnavailable {
		t.Errorf("a Host that does not write its Cookbook: %d", rec.Code)
	}
	if !UIRoute(http.MethodPost, "/pools/edit") {
		t.Error("the web UI may not call POST /pools/edit")
	}
}

func TestPoolsEditKeepsTheCommitWhenThePushFails(t *testing.T) {
	for name, breakPush := range map[string]func(t *testing.T, f cookbooktest.Fixture){
		"no upstream": func(t *testing.T, f cookbooktest.Fixture) { f.Git(t, "branch", "--unset-upstream") },
		"rejected": func(t *testing.T, f cookbooktest.Fixture) {
			hook := filepath.Join(f.Remote, "hooks", "pre-receive")
			if err := os.WriteFile(hook, []byte("#!/bin/sh\necho 'no pushes today' >&2\nexit 1\n"), 0o755); err != nil {
				t.Fatal(err)
			}
		},
	} {
		t.Run(name, func(t *testing.T) {
			d, f, h := editDeps(t)
			breakPush(t, f)
			code, got := edit(t, h, `{"pool":"auto","base":"`+poolsBase(t, f, "auto")+`","members":["n","m"]}`)
			if code != http.StatusOK || got["push_error"] == "" || got["commit"] != f.Git(t, "rev-parse", "HEAD") {
				t.Fatalf("%d %v; want the commit and the push's failure", code, got)
			}
			if !strings.Contains(f.Git(t, "show", "HEAD:vesta/pools.json"), `"auto": ["n", "m"]`) {
				t.Error("the commit lacks the edit")
			}
			if d.Catalog.Current().Pools["auto"].Members[0].Alias != "n" {
				t.Error("this Host does not serve a change it committed")
			}
		})
	}
}

func TestPoolsEditAnswersFromTheFileWhenTheChangeIsAlreadyThere(t *testing.T) {
	_, f, h := editDeps(t)
	head := f.Git(t, "rev-parse", "HEAD")
	code, got := edit(t, h, `{"pool":"auto","base":"`+poolsBase(t, f, "auto")+`","members":["m","n"]}`)
	if code != http.StatusOK || got["commit"] != "" || got["diff"] != "" || f.Git(t, "rev-parse", "HEAD") != head {
		t.Errorf("%d %v: an edit that changes nothing commits nothing", code, got)
	}
}

func TestPoolsEditSerializesEditsOfDifferentPools(t *testing.T) {
	_, f, h := editDeps(t)
	auto, zeta := poolsBase(t, f, "auto"), poolsBase(t, f, "zeta")
	codes := make(chan int, 2)
	for _, body := range []string{
		`{"pool":"auto","base":"` + auto + `","members":["n","m"]}`,
		`{"pool":"zeta","base":"` + zeta + `","members":["m"]}`,
	} {
		go func() {
			rec := httptest.NewRecorder()
			h.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/pools/edit", strings.NewReader(body)))
			codes <- rec.Code
		}()
	}
	if a, b := <-codes, <-codes; a != http.StatusOK || b != http.StatusOK {
		t.Fatalf("codes %d %d", a, b)
	}
	got := readPools(t, f)
	if !strings.Contains(got, `"auto": ["n", "m"]`) || !strings.Contains(got, `"zeta": ["m"]`) {
		t.Errorf("one edit lost the other:\n%s", got)
	}
}
