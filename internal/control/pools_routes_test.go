package control

import (
	"context"
	"encoding/json"
	"maps"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/vestahq/vesta/internal/cookbook"
	"github.com/vestahq/vesta/internal/cookbook/cookbooktest"
	"github.com/vestahq/vesta/internal/quota"
	"github.com/vestahq/vesta/internal/roles"
	"github.com/vestahq/vesta/internal/telemetry"
)

func TestPoolsRefusesABadWindowBeforeReadingAnything(t *testing.T) {
	mux := http.NewServeMux()
	poolsRoutes(mux, Deps{}) // no Catalog or Store: a bad window must not reach them
	rr := httptest.NewRecorder()
	mux.ServeHTTP(rr, httptest.NewRequest("GET", "/pools?since=1w", nil))
	if rr.Code != http.StatusBadRequest || !strings.Contains(rr.Body.String(), "want days as 7d") {
		t.Fatalf("code %d body %s, want 400 naming the forms", rr.Code, rr.Body)
	}
}

func TestAvoidableCountsSwitchesBetweenMembersThatNamedAnAlias(t *testing.T) {
	members := []PoolMember{
		{Alias: "inkling", Recipe: "r/i", Vision: true, Ctx: 262144},
		{Alias: "caveling", Recipe: "r/c", Vision: true, Ctx: 131072},
		{Alias: "text", Recipe: "r/t", Ctx: 262144},
		{Alias: "qwen"}, // on another Host
	}
	got := avoidable(members, []telemetry.Switch{
		{From: "r/i", To: "r/c", Client: "omp"},                // counts
		{From: "r/c", To: "r/i", Client: "omp", Tokens: 1000},  // counts
		{From: "r/c", To: "r/i", Client: "pi", Tokens: 200000}, // caveling's 128k would not have held it
		{From: "r/i", To: "r/c", Client: "omp", Pool: "auto"},  // asked through the Pool
		{From: "r/t", To: "r/i", Client: "omp"},                // text-only card: the request may have had an image
		{From: "r/i", To: "r/t", Client: "codex"},              // counts: inkling takes what text does
		{From: "r/i", To: "r/coder", Client: "omp"},            // the coder is no member
		{From: "r/other", To: "r/i", Client: "omp"},            // nor is this
	})
	if want := map[string]int{"omp": 2, "codex": 1}; !maps.Equal(got, want) {
		t.Fatalf("avoidable = %v, want %v", got, want)
	}
}

// A Pool that goes by its order is not told to list a faster member first, but is told when one cannot start.
func TestPoolAdviceRespectsTheOwnersOrder(t *testing.T) {
	members := []PoolMember{
		{Alias: "flash", Host: "h", Recipe: "r1", Ctx: 1000, DecodeTPS: 40},
		{Alias: "quick", Host: "h", Recipe: "r2", Ctx: 1000, DecodeTPS: 90},
		{Alias: "gone", Host: "h", Recipe: "r3", CannotStart: "not installed"},
	}
	if got := poolAdvice(members, false); len(got) != 2 {
		t.Fatalf("advice %q, want the faster member and the one that cannot start", got)
	}
	if got := poolAdvice(members, true); len(got) != 1 || !strings.Contains(got[0], "gone cannot start") {
		t.Fatalf("advice in order %q", got)
	}
}

func TestPoolAdvice(t *testing.T) {
	inkling := PoolMember{Alias: "inkling", Host: "alpaca", Recipe: "r/i", Vision: true, Ctx: 262144, DecodeTPS: 413}
	caveling := PoolMember{Alias: "caveling", Host: "alpaca", Recipe: "r/c", Vision: true, Ctx: 262144, DecodeTPS: 306}
	text := PoolMember{Alias: "fast-text", Host: "alpaca", Recipe: "r/t", Ctx: 262144, DecodeTPS: 900}
	qwen := PoolMember{Alias: "qwen", Host: "vicuna", Recipe: "r/q", Ctx: 150000, DecodeTPS: 117}
	fastAway := PoolMember{Alias: "fast", Host: "vicuna", Recipe: "r/f", Vision: true, Ctx: 262144, DecodeTPS: 900}
	unreached := PoolMember{Alias: "lost"}
	broken := PoolMember{Alias: "pi", Host: "alpaca", Recipe: "r/p", CannotStart: "not installed on alpaca: run vesta install pi"}
	for name, c := range map[string]struct {
		members []PoolMember
		want    []string // substrings, one per advice line, in order
	}{
		"fastest first":              {[]PoolMember{inkling, caveling, qwen, unreached}, nil},
		"faster later member":        {[]PoolMember{caveling, inkling}, []string{"inkling decodes faster than caveling on alpaca (413 vs 306 tok/s)"}},
		"faster but takes no images": {[]PoolMember{caveling, text}, nil},
		// Each Host loads its own members first, so a faster member elsewhere is no reason to reorder.
		"faster on another Host":         {[]PoolMember{caveling, fastAway}, nil},
		"cannot start":                   {[]PoolMember{broken, inkling}, []string{"pi cannot start on alpaca: not installed"}},
		"nothing reached":                {[]PoolMember{unreached}, []string{"no member runs on a Host this report reached"}},
		"unmeasured first is not judged": {[]PoolMember{{Alias: "new", Host: "alpaca", Recipe: "r/n", Vision: true, Ctx: 262144}, inkling}, nil},
	} {
		got := poolAdvice(c.members, false)
		if len(got) != len(c.want) || !slices.EqualFunc(got, c.want, strings.Contains) {
			t.Errorf("%s: advice %q, want %q", name, got, c.want)
		}
	}
}

func TestMergePoolsTakesEachMemberFromTheHostThatServesIt(t *testing.T) {
	here := []PoolReport{{Name: "auto", Avoidable: map[string]int{"omp": 2}, Members: []PoolMember{
		{Alias: "inkling", Host: "alpaca", Recipe: "r/i", Requests: map[string]int{"ready": 5}},
		{Alias: "qwen", Requests: map[string]int{}},
		{Alias: "lost", Requests: map[string]int{}},
	}}}
	cube := []PoolReport{{Name: "auto", Avoidable: map[string]int{"omp": 1, "opencode": 3}, Members: []PoolMember{
		{Alias: "inkling", Requests: map[string]int{}},
		{Alias: "qwen", Host: "vicuna", Recipe: "r/q", Requests: map[string]int{"first": 2}},
		{Alias: "lost", Requests: map[string]int{}},
	}}}
	got := mergePools([][]PoolReport{here, cube})
	if len(got) != 1 {
		t.Fatalf("pools = %+v", got)
	}
	m := got[0].Members
	if m[0].Host != "alpaca" || m[0].Requests["ready"] != 5 || m[1].Host != "vicuna" || m[1].Requests["first"] != 2 ||
		m[2].Host != "" {
		t.Fatalf("members = %+v", m)
	}
	if want := map[string]int{"omp": 3, "opencode": 3}; !maps.Equal(got[0].Avoidable, want) {
		t.Fatalf("avoidable = %v, want %v", got[0].Avoidable, want)
	}
}

func TestMergePoolsSumsAProviderMembersCallsOverTheHosts(t *testing.T) {
	report := func(calls, tokens int) []PoolReport {
		return []PoolReport{{Name: "default", Members: []PoolMember{
			{Alias: "max:opus", Plan: "max", Calls: calls, Tokens: tokens, DurationMS: int64(calls) * 1000},
		}}}
	}
	got := mergePools([][]PoolReport{report(2, 300), report(3, 500)})
	if m := got[0].Members[0]; m.Calls != 5 || m.Tokens != 800 || m.DurationMS != 5000 {
		t.Fatalf("member = %+v, want 5 calls, 800 tokens, 5 s", m)
	}
	if len(got[0].Advice) != 0 {
		t.Fatalf("advice = %v; a Pool of Provider members runs on no Host and needs none", got[0].Advice)
	}
}

// GET /pools over a real store and Cookbook: an Alias member this Host serves but has not installed says why it cannot
// start, an Alias no Host reached has no Host or Recipe, and a Provider member has the calls reported under
// plan:model within the window and for this Pool only.
func TestPoolsReportOverARealStore(t *testing.T) {
	d, _ := draftDeps(t)
	cat := d.Catalog.Current()
	cat.Pools = map[string]cookbook.Pool{
		"auto": {Members: []cookbook.PoolMember{
			{Alias: cookbooktest.Alias},
			{Alias: "ghost"},
			{Plan: "max", Model: "opus"},
			{Plan: "max", Model: "haiku", Surplus: true},
		}},
		"other": {Members: []cookbook.PoolMember{{Plan: "max", Model: "opus"}}},
	}
	now := time.Now()
	for _, q := range []telemetry.Request{
		{At: now, Host: "test", Recipe: "max:opus", API: "provider", Pool: "auto", PromptTokens: 100, OutputTokens: 20, DurationMS: 1500},
		{At: now, Host: "test", Recipe: "max:opus", API: "provider", Pool: "auto", PromptTokens: 50, OutputTokens: 30, DurationMS: 500},
		{At: now.Add(-30 * 24 * time.Hour), Host: "test", Recipe: "max:opus", API: "provider", Pool: "auto", PromptTokens: 999, DurationMS: 999}, // outside 7d
		{At: now, Host: "elsewhere", Recipe: "max:opus", API: "provider", Pool: "auto", PromptTokens: 999, DurationMS: 999},                      // another Host
		{At: now, Host: "test", Recipe: "max:opus", API: "provider", Pool: "other", PromptTokens: 7, DurationMS: 7},
		{At: now, Host: "test", Recipe: cookbooktest.BaseID, API: "chat", Pool: "auto", PoolReason: "first"},
	} {
		if err := d.Store.AddRequest(q); err != nil {
			t.Fatal(err)
		}
	}

	rec := send(t, Handler(d), http.MethodGet, "/pools?since=7d", "")
	var got PoolsReply
	if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil || rec.Code != http.StatusOK {
		t.Fatalf("%d %s", rec.Code, rec.Body)
	}
	if got.Window != "7d" || len(got.Pools) != 2 || got.Pools[0].Name != "auto" || got.Pools[1].Name != "other" {
		t.Fatalf("reply = %+v, want the Pools auto and other, in name order", got)
	}
	m := got.Pools[0].Members
	if len(m) != 4 {
		t.Fatalf("members = %+v", m)
	}

	alias := m[0]
	if alias.Alias != cookbooktest.Alias || alias.Host != "test" || alias.Recipe != cookbooktest.BaseID || alias.Plan != "" ||
		alias.Requests["first"] != 1 || alias.CannotStart == "" {
		t.Fatalf("an Alias member the Host serves but has not installed = %+v", alias)
	}
	if !slices.ContainsFunc(got.Pools[0].Advice, func(a string) bool { return strings.HasPrefix(a, "m cannot start on test: ") }) {
		t.Fatalf("advice = %q, want it to say m cannot start", got.Pools[0].Advice)
	}

	ghost := m[1]
	if ghost.Alias != "ghost" || ghost.Host != "" || ghost.Recipe != "" || ghost.CannotStart != "" || ghost.Ctx != 0 || len(ghost.Requests) != 0 {
		t.Fatalf("an Alias no Host serves = %+v, want Host and Recipe empty", ghost)
	}

	opus, haiku := m[2], m[3]
	if opus.Alias != "max:opus" || opus.Plan != "max" || opus.Calls != 2 || opus.Tokens != 200 || opus.DurationMS != 2000 || opus.Recipe != "" {
		t.Fatalf("Provider member max:opus = %+v, want 2 calls, 200 tokens, 2000 ms from this Pool, Host and window", opus)
	}
	if haiku.Alias != "max:haiku" || haiku.Plan != "max" || haiku.Calls != 0 || haiku.Tokens != 0 {
		t.Fatalf("a Provider member with no calls = %+v", haiku)
	}
	if o := got.Pools[1].Members[0]; o.Calls != 1 || o.Tokens != 7 {
		t.Fatalf("the other Pool's max:opus = %+v, want only its own call", o)
	}
}

// GET /pools says what the Strategies do to each member now: an Alias member that does not fit or no Host serves is
// dropped with the reason, a Provider member is kept or dropped by what the Plan's state says, the Roles that point
// at the Pool say what each Harness would take and why, and the Pool lists who asked and what its newest requests
// resolved to.
func TestPoolsReportSaysWhatTheStrategiesDoNowAndWhoAsks(t *testing.T) {
	d, _ := draftDeps(t)
	now := time.Now()
	d.Usage = func(context.Context) ([]quota.Reading, error) {
		// 80 % of the week's quota used with 5 of its 7 days to go: far ahead of Pace.
		return []quota.Reading{{Host: "test", Provider: "anthropic", Limit: "anthropic:7d", Used: 0.8, Status: "ok",
			ResetsAt: now.Add(5 * 24 * time.Hour), RecordedAt: now}}, nil
	}
	cat := d.Catalog.Current()
	cat.Plans = map[string]cookbook.Plan{"max": {Provider: "anthropic", Kind: cookbook.PlanSubscription,
		Models: []string{"opus", "haiku"}, Harnesses: []string{"omp"}, Quota: &cookbook.Quota{Limit: "anthropic:7d", Days: 7}}}
	cat.Pools = map[string]cookbook.Pool{"default": {Members: []cookbook.PoolMember{
		{Plan: "max", Model: "opus"}, {Plan: "max", Model: "haiku", Surplus: true}, {Alias: cookbooktest.Alias}, {Alias: "ghost"},
	}}}
	cat.Roles = map[string]map[string]string{"omp": {"plan": "default"}, "claude-code": {"opus": "default"}}
	at := func(m int) time.Time { return now.Add(time.Duration(-m) * time.Minute) }
	for _, q := range []telemetry.Request{
		{At: at(30), Host: "test", Recipe: cookbooktest.BaseID, Client: "omp", Pool: "default", PoolReason: "ready", Outcome: "ok", Status: 200},
		{At: at(20), Host: "test", Recipe: "max:opus", Client: "omp", Pool: "default", PoolReason: "first", PoolWhy: "plan max: on Pace", API: "provider", Outcome: "ok", Status: 200},
		{At: at(10), Host: "test", Recipe: "gone:model", Client: "pi", Pool: "default", PoolReason: "context", Outcome: "error", Status: 503},
		{At: at(5), Host: "test", Recipe: cookbooktest.BaseID, Client: "omp", Outcome: "ok"}, // named the Alias
	} {
		if err := d.Store.AddRequest(q); err != nil {
			t.Fatal(err)
		}
	}
	rec := send(t, Handler(d), http.MethodGet, "/pools?since=7d", "")
	var got PoolsReply
	if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil || rec.Code != http.StatusOK || len(got.Pools) != 1 {
		t.Fatalf("%d %s", rec.Code, rec.Body)
	}
	p := got.Pools[0]
	strategy := func(m PoolMember, name string) (roles.Check, bool) {
		i := slices.IndexFunc(m.Checks, func(c roles.Check) bool { return c.Strategy == name })
		if i < 0 {
			return roles.Check{}, false
		}
		return m.Checks[i], true
	}

	opus, haiku, alias, ghost := p.Members[0], p.Members[1], p.Members[2], p.Members[3]
	if c, ok := strategy(opus, roles.StrategyPlanHeld); !ok || !c.Keep || !strings.Contains(c.Why, "omp") || !slices.Equal(opus.Holders, []string{"omp"}) {
		t.Fatalf("opus plan-held check = %+v, holders %v, want kept and held by omp", c, opus.Holders)
	}
	if c, ok := strategy(opus, roles.StrategyPace); !ok || c.Keep || !strings.Contains(c.Why, "ahead of Pace") || opus.Now != "dropped" {
		t.Fatalf("opus pace check = %+v, now %q, want dropped for being ahead of Pace", c, opus.Now)
	}
	if c, ok := strategy(haiku, roles.StrategySurplus); !ok || c.Keep || haiku.Now != "dropped" {
		t.Fatalf("haiku surplus check = %+v, now %q, want dropped: no Surplus while ahead of Pace", c, haiku.Now)
	}
	if c, ok := strategy(alias, roles.StrategyFits); !ok || c.Keep || !strings.HasPrefix(c.Why, "does not fit on test: ") || alias.Now != "dropped" {
		t.Fatalf("alias fits check = %+v, now %q, want it dropped with the Fit verdict", c, alias.Now)
	}
	if c, ok := strategy(alias, roles.StrategyServed); !ok || !c.Keep {
		t.Fatalf("alias served check = %+v, want kept: this Host serves it", c)
	}
	if c, ok := strategy(ghost, roles.StrategyServed); !ok || c.Keep || ghost.Now != "dropped" {
		t.Fatalf("ghost served check = %+v, now %q, want dropped: no Host serves it", c, ghost.Now)
	}

	// Roles: omp holds plan max, so the Pace drops opus for it; Claude Code does not hold it at all.
	if len(p.Roles) != 2 {
		t.Fatalf("roles = %+v, want claude-code opus and omp plan", p.Roles)
	}
	cc, omp := p.Roles[0], p.Roles[1]
	if cc.Harness != "claude-code" || cc.Role != "opus" || len(cc.Skipped) == 0 || !strings.Contains(cc.Skipped[0].Why, "does not hold plan max") {
		t.Fatalf("claude-code's Role = %+v, want opus skipped because it does not hold the Plan", cc)
	}
	if omp.Harness != "omp" || omp.Role != "plan" || len(omp.Skipped) == 0 || !strings.Contains(omp.Skipped[0].Why, "ahead of Pace") {
		t.Fatalf("omp's Role = %+v, want opus skipped for Pace", omp)
	}

	if len(p.Clients) != 2 || p.Clients[0].Client != "omp" || p.Clients[0].Requests != 2 || p.Clients[1].Client != "pi" {
		t.Fatalf("clients = %+v, want omp with 2 requests then pi; a request that named the Alias is not the Pool's", p.Clients)
	}
	if len(p.Recent) != 3 || p.Recent[0].Member != "gone:model" || p.Recent[0].Reason != "context" || p.Recent[0].Outcome != "error" ||
		p.Recent[1].Member != "max:opus" || p.Recent[1].Why != "plan max: on Pace" || p.Recent[1].Host != "test" ||
		p.Recent[2].Member != cookbooktest.Alias || p.Recent[2].Reason != "ready" {
		t.Fatalf("recent = %+v, want newest first, a request's member named as the Pool lists it (the recorded recipe when it left)", p.Recent)
	}
}

func TestMergePoolsJoinsWhoAskedAndTheNewestRequestsOfEveryHost(t *testing.T) {
	t0 := time.Now()
	one := []PoolReport{{Name: "auto", Members: []PoolMember{{Alias: "a"}},
		Clients: []telemetry.PoolClient{{Client: "omp", Requests: 2, Last: t0.Add(-time.Hour)}},
		Recent:  []PoolRecent{{PoolRequest: telemetry.PoolRequest{At: t0.Add(-time.Hour)}, Host: "x"}}}}
	two := []PoolReport{{Name: "auto", Members: []PoolMember{{Alias: "a"}},
		Clients: []telemetry.PoolClient{{Client: "omp", Requests: 3, Last: t0}, {Client: "pi", Requests: 1, Last: t0}},
		Recent:  []PoolRecent{{PoolRequest: telemetry.PoolRequest{At: t0}, Host: "y"}}}}
	for range 12 {
		two[0].Recent = append(two[0].Recent, PoolRecent{PoolRequest: telemetry.PoolRequest{At: t0.Add(-2 * time.Hour)}, Host: "y"})
	}
	got := mergePools([][]PoolReport{one, two})[0]
	if len(got.Clients) != 2 || got.Clients[0].Client != "omp" || got.Clients[0].Requests != 5 || !got.Clients[0].Last.Equal(t0) {
		t.Fatalf("clients = %+v, want omp summed to 5, last the newer time, then pi", got.Clients)
	}
	if len(got.Recent) != poolRecentN || got.Recent[0].Host != "y" || got.Recent[1].Host != "x" {
		t.Fatalf("recent = %d rows, first hosts %q %q, want the newest %d across Hosts", len(got.Recent), got.Recent[0].Host, got.Recent[1].Host, poolRecentN)
	}
}

// GET /pools has, per member, what the Steps over the window say of the choice, and per Role that points at the Pool
// the share of its last 7 days' Steps that Vesta chose and the owner kept, whatever the window.
func TestPoolsReportHasTheSignalsOfEachMemberAndTheKeptShareOfEachRole(t *testing.T) {
	d, _ := draftDeps(t)
	cat := d.Catalog.Current()
	cat.Plans = map[string]cookbook.Plan{"max": {Provider: "anthropic", Kind: cookbook.PlanSubscription,
		Models: []string{"opus"}, Harnesses: []string{"omp"}}}
	cat.Pools = map[string]cookbook.Pool{"default": {Members: []cookbook.PoolMember{{Plan: "max", Model: "opus"}, {Alias: cookbooktest.Alias}}}}
	cat.Roles = map[string]map[string]string{"omp": {"default": "default", "task": "default"}}
	now := time.Now()
	step := func(ago time.Duration, mutate func(*telemetry.Step)) telemetry.Step {
		x := telemetry.Step{At: now.Add(-ago), Host: "test", Client: "omp", Harness: "omp", Role: "default", Pool: "default",
			Member: "max:opus", Model: "anthropic/opus", Outcome: "ok"}
		if mutate != nil {
			mutate(&x)
		}
		return x
	}
	hour := time.Hour
	for _, x := range []telemetry.Step{
		step(5*hour, nil),
		step(4*hour, func(x *telemetry.Step) { x.Outcome = "cancelled" }),
		step(3*hour, func(x *telemetry.Step) { x.Outcome = "error" }),
		step(2*hour, func(x *telemetry.Step) { x.Override, x.Model = telemetry.OverridePicked, "openai-codex/gpt" }),
		step(hour, func(x *telemetry.Step) {
			x.Role, x.Member, x.Model = "task", cookbooktest.Alias, "vesta/"+cookbooktest.Alias
		}),
		step(10*24*hour, nil), // in a 30 d window, not in the Role's 7 days
		step(hour, func(x *telemetry.Step) { x.Host = "elsewhere" }),
	} {
		if err := d.Store.AddStep(x); err != nil {
			t.Fatal(err)
		}
	}
	rec := send(t, Handler(d), http.MethodGet, "/pools?since=30d", "")
	var got PoolsReply
	if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil || rec.Code != http.StatusOK || len(got.Pools) != 1 {
		t.Fatalf("%d %s", rec.Code, rec.Body)
	}
	p := got.Pools[0]
	if want := (telemetry.Signals{Steps: 4, Overrides: 1, Cancels: 1, Errors: 1}); p.Members[0].Signals != want {
		t.Errorf("max:opus signals = %+v, want %+v", p.Members[0].Signals, want)
	}
	if want := (telemetry.Signals{Steps: 1}); p.Members[1].Signals != want {
		t.Errorf("alias signals = %+v, want %+v", p.Members[1].Signals, want)
	}
	want := []RoleShare{{Harness: "omp", Role: "default", Steps: 4, Kept: 2, Share: 0.5}, {Harness: "omp", Role: "task", Steps: 1, Kept: 1, Share: 1}}
	if !slices.Equal(p.Kept, want) {
		t.Errorf("kept = %+v, want %+v", p.Kept, want)
	}
	if !strings.Contains(rec.Body.String(), `"signals":{"steps":4,"overrides":1,"cancels":1,"retries":0,"errors":1}`) {
		t.Errorf("JSON lacks the signals: %s", rec.Body)
	}
}

func TestMergePoolsSumsSignalsAndKeptStepsOverTheHosts(t *testing.T) {
	report := func(sig telemetry.Signals, steps, kept int) []PoolReport {
		return []PoolReport{{Name: "default", Members: []PoolMember{
			{Alias: "inkling", Host: "alpaca", Recipe: "r/i", Requests: map[string]int{}, Signals: sig},
			{Alias: "max:opus", Plan: "max", Signals: sig},
		}, Kept: []RoleShare{{Harness: "omp", Role: "default", Steps: steps, Kept: kept}}, Roles: []roles.Choice{{Harness: "omp", Role: "default"}}}}
	}
	got := mergePools([][]PoolReport{report(telemetry.Signals{Steps: 3, Overrides: 1}, 4, 1), report(telemetry.Signals{Steps: 1, Errors: 2, Retries: 1}, 4, 3)})
	want := telemetry.Signals{Steps: 4, Overrides: 1, Errors: 2, Retries: 1}
	if got[0].Members[0].Signals != want || got[0].Members[1].Signals != want {
		t.Errorf("signals = %+v and %+v, want %+v summed", got[0].Members[0].Signals, got[0].Members[1].Signals, want)
	}
	if k := got[0].Kept; len(k) != 1 || k[0].Steps != 8 || k[0].Kept != 4 || k[0].Share != 0.5 {
		t.Errorf("kept = %+v, want 4 of 8", k)
	}
}

func TestMergePoolsKeepsThePoolsStrategy(t *testing.T) {
	m := func() []PoolMember { return []PoolMember{{Alias: "a", Requests: map[string]int{}}} }
	own := []PoolReport{{Name: "by-order", Order: true, Members: m()}, {Name: "anywhere", Fleet: true, Members: m()}}
	got := mergePools([][]PoolReport{own, own})
	if !got[0].Order || got[0].Fleet || !got[1].Fleet || got[1].Order {
		t.Fatalf("merged = order %v/%v fleet %v/%v", got[0].Order, got[1].Order, got[0].Fleet, got[1].Fleet)
	}
}
