package cookbook

import (
	"encoding/json"
	"slices"
	"strings"
	"testing"
)

// poolCatalog has chat aliases a (card x) and b (card y), a classifier c (card x), a subscription Plan max paying
// for opus, a Coding Plan zai paying for glm, and the Pools of pools.json.
func poolCatalog(t *testing.T, pools string) *Catalog {
	t.Helper()
	c := &Catalog{
		Recipes: []Recipe{
			{ID: "x/a.chat", Card: "x", Engine: "chat@0123456789ab"},
			{ID: "y/b.chat", Card: "y", Engine: "chat@0123456789ab"},
			{ID: "x/c.cls", Card: "x", Engine: "cls@0123456789ab"},
			{ID: "x/d.img", Card: "x", Engine: "img@0123456789ab"},
			{ID: "x/e.img", Card: "x", Engine: "img@0123456789ab"},
		},
		Launches: map[string]Launch{"chat": {ID: "chat"}, "cls": {ID: "cls"}, "img": {ID: "img", Capability: CapabilityImage}},
		Dialects: map[string]string{"chat": "basalt", "cls": "none", "img": "basalt"},
		Aliases:  map[string]string{"a": "x/a.chat", "b": "y/b.chat", "c": "x/c.cls", "d": "x/d.img", "e": "x/e.img"},
		Plans: map[string]Plan{
			"max": {Provider: "anthropic", Kind: PlanSubscription, Models: []string{"opus"}},
			"zai": {Provider: "zai", Kind: PlanCodingPlan, Models: []string{"glm"}},
		},
	}
	if err := json.Unmarshal([]byte(pools), &c.Pools); err != nil {
		t.Fatal(err)
	}
	return c
}

func TestCheckPools(t *testing.T) {
	for name, c := range map[string]struct {
		pools string // pools.json
		want  string // "" for no error
	}{
		"fine":            {`{"auto": ["a", "b"]}`, ""},
		"alias name":      {`{"a": ["b"]}`, `pool "a" (vesta/pools.json) is also an alias`},
		"recipe name":     {`{"a.chat": ["b"]}`, "is also the name of recipe x/a.chat"},
		"empty":           {`{"auto": []}`, "has no members"},
		"twice":           {`{"auto": ["a", "a"]}`, `lists "a" twice`},
		"not an alias":    {`{"auto": ["a", "zz"]}`, `member "zz" is not an alias`},
		"mixed":           {`{"auto": ["a", "c"]}`, "mixes chat models (a) with other models (c)"},
		"image with chat": {`{"auto": ["a", "d"]}`, "mixes chat models (a) with image models (d)"},
		"images only":     {`{"art": ["d", "e"]}`, ""},
		"classifiers too": {`{"cls": ["c"]}`, ""},
		"provider member": {`{"plan": [{"plan": "max", "model": "opus", "surplus": true}, "a"]}`, ""},
		"reserve":         {`{"plan": {"members": [{"plan": "max", "model": "opus"}], "reserve": true}}`, ""},
		"no model":        {`{"plan": [{"plan": "max"}]}`, `member "max:" needs a plan and a model`},
		"unknown plan": {`{"plan": [{"plan": "pro", "model": "opus"}]}`,
			`names plan "pro", which vesta/plans.json does not declare`},
		"unpaid model": {`{"plan": [{"plan": "max", "model": "sonnet"}]}`, `names model "sonnet", which plan "max" does not pay for`},
		"keyed plan":   {`{"plan": [{"plan": "zai", "model": "glm"}]}`, "a coding-plan: Vesta serves no keyed Plan yet"},
		"provider twice": {`{"plan": [{"plan": "max", "model": "opus"}, {"plan": "max", "model": "opus", "surplus": true}]}`,
			`lists "max:opus" twice`},
	} {
		errs := poolCatalog(t, c.pools).checkPools(map[string]Recipe{
			"x/a.chat": {ID: "x/a.chat", Engine: "chat@0123456789ab"},
			"y/b.chat": {ID: "y/b.chat", Engine: "chat@0123456789ab"},
			"x/c.cls":  {ID: "x/c.cls", Engine: "cls@0123456789ab"},
			"x/d.img":  {ID: "x/d.img", Engine: "img@0123456789ab"},
			"x/e.img":  {ID: "x/e.img", Engine: "img@0123456789ab"},
		})
		switch {
		case c.want == "" && len(errs) > 0:
			t.Errorf("%s: %v", name, errs)
		case c.want != "" && (len(errs) != 1 || !strings.Contains(errs[0].Error(), c.want)):
			t.Errorf("%s: errors %v, want one with %q", name, errs, c.want)
		}
	}
}

func TestPoolJSON(t *testing.T) {
	const in = `{"auto":["a","b"],"plan":{"members":[{"plan":"max","model":"opus","surplus":true},"a"],"reserve":true}}`
	var pools map[string]Pool
	if err := json.Unmarshal([]byte(in), &pools); err != nil {
		t.Fatal(err)
	}
	if got := pools["plan"]; !got.Reserve || len(got.Members) != 2 || got.Members[0].Plan != "max" ||
		!got.Members[0].Surplus || got.Members[1].Alias != "a" || len(got.Aliases()) != 1 {
		t.Fatalf("plan = %+v", got)
	}
	if out, err := json.Marshal(pools); err != nil || string(out) != in {
		t.Fatalf("marshal = %s, %v; want %s", out, err, in)
	}
	for _, bad := range []string{`{"p": [{"plan": "max", "model": "opus", "surpluss": true}]}`,
		`{"p": {"members": ["a"], "reserved": true}}`} {
		if err := json.Unmarshal([]byte(bad), &pools); err == nil {
			t.Errorf("%s: no error for a misspelt key", bad)
		}
	}
}

// A launch's Capability decides what an Offer serves; a basalt Dialect does not make an image model a chat model.
func TestOfferCapability(t *testing.T) {
	c := poolCatalog(t, `{}`)
	for alias, want := range map[string]string{"a": "chat", "c": "", "d": CapabilityImage} {
		o, err := c.Offer(alias, []string{"x"})
		if err != nil {
			t.Fatal(err)
		}
		if got := o.Capability(); got != want || o.Chats() != (want == "chat") {
			t.Errorf("%s: Capability = %q, Chats = %v; want %q", alias, got, o.Chats(), want)
		}
	}
	if msg := checkCapability("l", "speech"); !strings.Contains(msg, `capability "speech"`) {
		t.Errorf("checkCapability(speech) = %q", msg)
	}
}

func TestPoolOrderStrategyRoundTripsAndIsOffByDefault(t *testing.T) {
	const in = `{"local-smart":{"members":["a","b"],"strategies":["order"]}}`
	var pools map[string]Pool
	if err := json.Unmarshal([]byte(in), &pools); err != nil {
		t.Fatal(err)
	}
	if p := pools["local-smart"]; !p.InOrder() {
		t.Fatalf("pool = %+v", p)
	} else if on, _ := p.Step(); on {
		t.Fatal("order turns the step Strategy on")
	}
	if out, err := json.Marshal(pools); err != nil || string(out) != in {
		t.Fatalf("marshal = %s, %v; want %s", out, err, in)
	}
	if (Pool{}).InOrder() || (Pool{Strategies: []string{StrategyStep}}).InOrder() {
		t.Fatal("a Pool that does not opt in goes by its order")
	}
	if errs := poolCatalog(t, `{"p": {"members": ["a"], "strategies": ["step", "order"]}}`).checkPools(map[string]Recipe{"x/a.chat": {ID: "x/a.chat"}}); len(errs) != 0 {
		t.Fatalf("check refuses order beside step: %v", errs)
	}
}

func TestPoolFleetStrategyRoundTripsAndIsOffByDefault(t *testing.T) {
	const in = `{"auto":{"members":["a","b"],"strategies":["step","fleet"]}}`
	var pools map[string]Pool
	if err := json.Unmarshal([]byte(in), &pools); err != nil {
		t.Fatal(err)
	}
	if on, _ := pools["auto"].Step(); !on || !pools["auto"].AcrossFleet() || pools["auto"].InOrder() {
		t.Fatalf("pool = %+v", pools["auto"])
	}
	if out, err := json.Marshal(pools); err != nil || string(out) != in {
		t.Fatalf("marshal = %s, %v; want %s", out, err, in)
	}
	if (Pool{Strategies: []string{StrategyOrder}}).AcrossFleet() {
		t.Fatal("a Pool that does not opt in has the fleet Strategy")
	}
	if errs := poolCatalog(t, in[:len(in)-1]+"}").checkPools(map[string]Recipe{"x/a.chat": {ID: "x/a.chat"}}); slices.ContainsFunc(errs, func(e error) bool { return strings.Contains(e.Error(), "strateg") }) {
		t.Fatalf("check refuses fleet beside step: %v", errs)
	}
}

func TestPoolStepSettingsRoundTripAndAreChecked(t *testing.T) {
	const in = `{"auto":{"members":["a","b"],"strategies":["step?"],"min_verdicts":3,"unknown":"drop"}}`
	var pools map[string]Pool
	if err := json.Unmarshal([]byte(in), &pools); err != nil {
		t.Fatal(err)
	}
	p := pools["auto"]
	if on, shadow := p.Step(); !on || !shadow || p.MinVerdictsOrDefault() != 3 || p.Unknown != UnknownDrop {
		t.Fatalf("pool = %+v", p)
	}
	if out, err := json.Marshal(pools); err != nil || string(out) != in {
		t.Fatalf("marshal = %s, %v; want %s", out, err, in)
	}
	if on, _ := (Pool{}).Step(); on || (Pool{}).MinVerdictsOrDefault() != DefaultMinVerdicts {
		t.Fatal("a plain Pool applies the step Strategy or has no default")
	}
	for bad, want := range map[string]string{
		`{"auto": {"members": ["a"], "strategies": ["route"]}}`:          `names strategy "route": only "step", "step?", "order" and "fleet" exist`,
		`{"auto": {"members": ["a"], "strategies": ["order", "fleet"]}}`: "keep one",
		`{"auto": {"members": ["a"], "min_verdicts": -1}}`:               "min_verdicts",
		`{"auto": {"members": ["a"], "unknown": "maybe"}}`:               `unknown "maybe"`,
	} {
		errs := poolCatalog(t, bad).checkPools(map[string]Recipe{"x/a.chat": {ID: "x/a.chat"}})
		if len(errs) != 1 || !strings.Contains(errs[0].Error(), want) {
			t.Errorf("%s: errors %v, want one with %q", bad, errs, want)
		}
	}
}
