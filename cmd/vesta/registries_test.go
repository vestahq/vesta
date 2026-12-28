package main

import (
	"strings"
	"testing"

	"github.com/vestahq/vesta/internal/config"
)

// recipeFile is a minimal recipe a Registry directory can hold.
const recipeFile = `{"model":"m","weights":"o/m@` + "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa" + `","engine":"e@abc","set":{},"card":"c"}`

// registryWith commits files into a git Registry directory.
func registryWith(t *testing.T, files map[string]string) string {
	t.Helper()
	dir := gitCookbook(t)
	for rel, body := range files {
		commitFile(t, dir, rel, body)
	}
	return dir
}

// The Cookbook first, then the Registries in the order host.json lists them: the first to hold an id keeps it, and each
// recipe's Source is the name of the catalogue it came from.
func TestLoadMergedFromSeveralRegistries(t *testing.T) {
	cook := emptyCookbook(t)
	mine := registryWith(t, map[string]string{"recipes/c/own.json": recipeFile, "recipes/c/both.json": recipeFile,
		"models.json": `{"models": {"m": {"name": "Mine"}}}`})
	sybil := registryWith(t, map[string]string{"recipes/c/theirs.json": recipeFile, "recipes/c/both.json": recipeFile,
		"models.json": `{"models": {"m": {"name": "Theirs", "vision": true}}}`})
	regs := config.Registries{{Name: "mine", Path: mine, Role: config.RoleOwn}, {Name: "sybil", Path: sybil}}

	_, merged, err := loadMergedFrom(cook, regs, nil)
	if err != nil {
		t.Fatal(err)
	}
	got := map[string]string{}
	for _, r := range merged.Recipes {
		got[r.ID] = r.Source
	}
	want := map[string]string{"c/own": "mine", "c/both": "mine", "c/theirs": "sybil"}
	if len(got) != len(want) {
		t.Fatalf("recipes %v, want %v", got, want)
	}
	for id, src := range want {
		if got[id] != src {
			t.Errorf("recipe %s has Source %q, want %q (all: %v)", id, got[id], src, got)
		}
	}
	if m := merged.Models["m"]; m["name"] != "Mine" || m["vision"] != true {
		t.Fatalf("model m = %v: the first Registry's name must win and the second's vision stay", m)
	}

	_, flipped, err := loadMergedFrom(cook, config.Registries{regs[1], regs[0]}, nil)
	if err != nil {
		t.Fatal(err)
	}
	for _, r := range flipped.Recipes {
		if r.ID == "c/both" && r.Source != "sybil" {
			t.Fatalf("with the order flipped c/both is from %s, want sybil", r.Source)
		}
	}
}

// A Registry that does not load is named, when there are several to tell apart.
func TestLoadMergedFromNamesTheRegistryThatFails(t *testing.T) {
	bad := registryWith(t, map[string]string{"launches/bad.json": `{not json`})
	_, _, err := loadMergedFrom(emptyCookbook(t), config.Registries{{Name: "fine", Path: emptyCookbook(t)}, {Name: "broken", Path: bad}}, nil)
	if err == nil || !strings.Contains(err.Error(), "registry broken:") {
		t.Fatalf("error = %v, want one naming the registry broken", err)
	}
}

// The last good commits are kept and restored for every Registry's directory, and a Refusal names each directory.
func TestStartCatalogRestoresEachOfSeveralRegistries(t *testing.T) {
	cb := gitCookbook(t)
	mine := registryWith(t, map[string]string{"models.json": `{"models": {"a": {"name": "A"}}}`})
	sybil := registryWith(t, map[string]string{"models.json": `{"models": {"b": {"name": "B"}}}`})
	h := config.Host{Cookbook: cb, Registry: config.Registries{{Name: "mine", Path: mine, Role: config.RoleOwn}, {Name: "sybil", Path: sybil}}}
	good := goodFile(t)
	if _, heads, refusal := startCatalog(h, good); refusal != nil || len(heads) != 3 {
		t.Fatalf("first start: heads %v, refusal %+v", heads, refusal)
	}
	commitFile(t, sybil, "launches/bad.json", `{not json`)
	commitFile(t, mine, "models.json", `{"models": {"a2": {"name": "A2"}}}`)
	cat, _, refusal := startCatalog(h, good)
	if refusal == nil {
		t.Fatal("a malformed launch file in the second Registry was accepted")
	}
	if _, ok := cat.Models["a"]; !ok || cat.Models["b"] == nil || cat.Models["a2"] != nil {
		t.Fatalf("the last good commits were not served: models %v", cat.Models)
	}
	if want := "cookbook " + revParse(t, cb)[:7] + ", mine "; !strings.Contains(refusal.Serving, want) || !strings.Contains(refusalSummary(refusal), "sybil "+revParse(t, sybil)[:7]) {
		t.Fatalf("serving %q, summary %q: want each directory named with its commit", refusal.Serving, refusalSummary(refusal))
	}
}

func TestPublishTarget(t *testing.T) {
	one := config.Host{Registry: config.Registries{{Name: "registry", Path: "/r"}}}
	two := config.Host{Registry: config.Registries{{Name: "mine", Path: "/m", Role: config.RoleOwn}, {Name: "sybil", Path: "/s"}}}
	if r, err := publishTarget(one, ""); err != nil || r.Path != "/r" {
		t.Fatalf("the only Registry: %+v, %v", r, err)
	}
	if r, err := publishTarget(two, "mine"); err != nil || !r.Own() || r.Path != "/m" {
		t.Fatalf("--to mine: %+v, %v", r, err)
	}
	for _, c := range []struct {
		host config.Host
		to   string
	}{{two, ""}, {one, "sybil"}, {two, "other"}} {
		if _, err := publishTarget(c.host, c.to); err == nil {
			t.Errorf("publishTarget(%d Registries, %q) succeeded", len(c.host.Registry), c.to)
		}
	}
}
