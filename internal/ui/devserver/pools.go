//go:build uidev

package main

import (
	"bytes"
	"fmt"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"time"

	"github.com/vestahq/vesta/internal/cookbook"
	"github.com/vestahq/vesta/internal/quota"
	"github.com/vestahq/vesta/internal/roles"
)

// The Cookbook files of the Fleet fixtures that make Pools, Plans and Roles: vesta/plans.json, pools.json and
// roles.json. The Plans' readings (fixtureReadings) are what omp would report, placed relative to now, so the real Pace
// puts max ahead of it with a ceiling in use, codex behind with a Surplus, glm's reading stale and kimi's ceiling full.

// fixturePlans are the Plans the Cookbook declares. Subscription Plans are held by the Harnesses that may call them.
var fixturePlans = map[string]cookbook.Plan{
	"max": {Provider: "anthropic", Kind: cookbook.PlanSubscription,
		Models:    []string{"claude-opus-5-5", "claude-sonnet-5-5", "claude-haiku-4-5"},
		Harnesses: []string{"omp", "claude-code"},
		Quota:     &cookbook.Quota{Limit: "anthropic:7d", Days: 7}, Ceiling: &cookbook.Ceiling{Limit: "anthropic:5h"}},
	"codex": {Provider: "openai-codex", Kind: cookbook.PlanSubscription, Models: []string{"gpt-5-codex"},
		Harnesses: []string{"codex"},
		Quota:     &cookbook.Quota{Limit: "openai-codex:7d", Days: 7}, Ceiling: &cookbook.Ceiling{Limit: "openai-codex:5h"}},
	"glm": {Provider: "zai", Kind: cookbook.PlanCodingPlan, Models: []string{"glm-4.6"}, Harnesses: []string{"omp"},
		Quota: &cookbook.Quota{Limit: "zai:30d", Days: 30}},
	"kimi": {Provider: "moonshot", Kind: cookbook.PlanCodingPlan, Models: []string{"kimi-k2"}, Harnesses: []string{"omp"},
		Quota: &cookbook.Quota{Limit: "moonshot:7d", Days: 7}, Ceiling: &cookbook.Ceiling{Limit: "moonshot:5h"}},
	"openrouter": {Provider: "openrouter", Kind: cookbook.PlanPayPerToken, Models: []string{"deepseek-v3"}},
}

// fixturePools is pools.json. auto leans on what runs on the Fleet and spends Plan quota only on a Surplus; default
// asks the strongest first; small is for the cheap Roles. atlas needs more RAM than any dev Host has, so it never fits.
const fixturePools = `{
  "auto": ["inkling", "glimmer", {"plan": "max", "model": "claude-sonnet-5-5", "surplus": true}],
  "default": [{"plan": "max", "model": "claude-opus-5-5"}, {"plan": "codex", "model": "gpt-5-codex"}, "inkling", "atlas"],
  "small": ["glimmer", {"plan": "max", "model": "claude-haiku-4-5"}, "coder-3d"]
}
`

// fixtureRoles is roles.json: the Roles of omp and Claude Code and the Pool each points at.
var fixtureRoles = map[string]map[string]string{
	"omp":         {"default": "default", "plan": "default", "smol": "small", "task": "small"},
	"claude-code": {"opus": "default", "sonnet": "auto", "haiku": "small"},
}

// fixtureCurrent is the model each Role uses now, in its Harness's terms (what roles.Current reads on a real Host).
var fixtureCurrent = map[string]map[string]string{
	"omp": {"default": "anthropic/claude-opus-5-5", "plan": "anthropic/claude-opus-5-5", "smol": "",
		"task": "anthropic/claude-haiku-4-5"},
	"claude-code": {"opus": "claude-opus-5-5", "sonnet": "claude-sonnet-5-5", "haiku": "claude-haiku-4-5"},
}

// fixtureReadings are the quota readings of the Plans' windows at now.
func fixtureReadings(now time.Time) []quota.Reading {
	reading := func(provider, limit string, used float64, resets, age time.Duration) quota.Reading {
		return quota.Reading{Host: host, Provider: provider, Limit: limit, Used: used, Status: "ok",
			ResetsAt: now.Add(resets), RecordedAt: now.Add(-age)}
	}
	return []quota.Reading{
		reading("anthropic", "anthropic:7d", 0.64, 84*time.Hour, time.Minute),
		reading("anthropic", "anthropic:5h", 0.62, 2*time.Hour, time.Minute),
		reading("openai-codex", "openai-codex:7d", 0.20, 4*24*time.Hour, 3*time.Minute),
		reading("openai-codex", "openai-codex:5h", 0.30, 4*time.Hour, 3*time.Minute),
		reading("zai", "zai:30d", 0.35, 20*24*time.Hour, 9*time.Hour),
		reading("moonshot", "moonshot:7d", 0.55, 3*24*time.Hour, 2*time.Minute),
		reading("moonshot", "moonshot:5h", 0.97, 90*time.Minute, 2*time.Minute),
	}
}

// fakeRoles is GET /roles: what roles.Recommend says of the fixture Cookbook at now, the real rule over the fixture's
// Plans and readings, with the peers the Fleet fixtures cannot reach.
func fakeRoles(cat *cookbook.Catalog, cookbookDir string, now time.Time) map[string]any {
	states := quota.States(quota.Default(), cat.Plans, fixtureReadings(now), now)
	choices := roles.Recommend(cat, states, fixtureCurrent)
	roles.Attach(choices, cat, cookbookDir)
	return map[string]any{
		"roles":       choices,
		"errors":      []string{},
		"unreachable": []map[string]string{{"name": downHost, "reason": "timeout"}, {"name": oldHost, "reason": "older vesta"}},
	}
}

// poolsByHandRoute is POST /dev/pools-by-hand?edit=order|gallery: what an owner with a text editor does to vesta/pools.json,
// for the Pool editor's conflicts. order adds a space after the key of default (and takes it away when called again) and
// leaves the file uncommitted, so a save of the editor meets changes that are not committed. gallery commits a new Pool that already mixes a chat model with an image
// model, which the Cookbook accepts (a problem the file already had does not block an edit that leaves it as it was) until
// an edit changes what the check says of it.
func poolsByHandRoute(mux *http.ServeMux, cookbookDir string, reload func() error) {
	mux.HandleFunc("POST /dev/pools-by-hand", func(w http.ResponseWriter, r *http.Request) {
		file := filepath.Join(cookbookDir, "vesta", "pools.json")
		raw, err := os.ReadFile(file)
		if err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		var out []byte
		commit := false
		switch r.URL.Query().Get("edit") {
		case "order":
			// A hand edit that moves no Pool's entry, so no editor's base goes stale: the space after a key, one or two.
			const one, two = `"default": [`, `"default":  [`
			if out = bytes.Replace(raw, []byte(one), []byte(two), 1); bytes.Equal(out, raw) {
				out = bytes.Replace(raw, []byte(two), []byte(one), 1)
			}
		case "gallery":
			end := bytes.LastIndex(raw, []byte("\n}"))
			if end < 0 {
				http.Error(w, "pools.json does not end as the fixture does", http.StatusInternalServerError)
				return
			}
			out = append(append(append([]byte{}, raw[:end]...), []byte(",\n  \"gallery\": [\"inkling\", \"flux-dev\"]")...), raw[end:]...)
			commit = true
		default:
			http.Error(w, "edit is order or gallery", http.StatusBadRequest)
			return
		}
		if bytes.Equal(out, raw) {
			http.Error(w, "pools.json is not as the fixture wrote it", http.StatusConflict)
			return
		}
		if err := os.WriteFile(file, out, 0o600); err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		if commit {
			for _, args := range [][]string{
				{"-C", cookbookDir, "add", "vesta/pools.json"},
				{"-C", cookbookDir, "commit", "-q", "-m", "gallery, by hand"},
				{"-C", cookbookDir, "push", "-q"},
			} {
				if b, err := exec.Command("git", args...).CombinedOutput(); err != nil {
					http.Error(w, fmt.Sprintf("git %v: %v: %s", args, err, b), http.StatusInternalServerError)
					return
				}
			}
			if err := reload(); err != nil {
				http.Error(w, err.Error(), http.StatusInternalServerError)
				return
			}
		}
		w.WriteHeader(http.StatusNoContent)
	})
}
