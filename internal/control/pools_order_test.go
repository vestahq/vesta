package control

import (
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestPoolsOrderRewritesOnlyTheNamedPoolsOrderAndCommitsIt(t *testing.T) {
	d, f := draftDeps(t)
	h := Handler(d)
	path := filepath.Join(f.Dir, "vesta", "pools.json")
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	const in = `{"auto": {"members": ["a", "b"], "strategies": ["step"], "unknown": "drop"}, "other": ["c", "d"]}`
	if err := os.WriteFile(path, []byte(in), 0o644); err != nil {
		t.Fatal(err)
	}
	f.Git(t, "add", "vesta/pools.json")
	f.Git(t, "commit", "-q", "-m", "hand-ordered pools")
	if rec := send(t, h, http.MethodPost, "/pools/order", `{"pool":"auto","members":["b","a"]}`); rec.Code != http.StatusOK {
		t.Fatalf("%d %s", rec.Code, rec.Body)
	}
	got, _ := os.ReadFile(path)
	for _, want := range []string{`"b",`, `"strategies"`, `"unknown": "drop"`, `"c"`} {
		if !strings.Contains(string(got), want) {
			t.Errorf("pools.json lost %s: %s", want, got)
		}
	}
	if strings.Index(string(got), `"b"`) > strings.Index(string(got), `"a"`) {
		t.Errorf("b is not ahead of a: %s", got)
	}
	if files := run(t, f.Dir, "show", "--name-only", "--format=", "HEAD"); files != "vesta/pools.json" {
		t.Fatalf("the commit holds %q", files)
	}
	for body, code := range map[string]int{
		`{"pool":"auto","members":["a"]}`:        http.StatusBadRequest, // not all members
		`{"pool":"auto","members":["a","z"]}`:    http.StatusBadRequest, // not a member
		`{"pool":"auto","members":["a","a"]}`:    http.StatusBadRequest, // twice
		`{"pool":"nowhere","members":["a","b"]}`: http.StatusNotFound,
	} {
		if rec := send(t, h, http.MethodPost, "/pools/order", body); rec.Code != code {
			t.Errorf("%s: %d, want %d", body, rec.Code, code)
		}
	}
}
