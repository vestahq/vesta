package telemetry

import (
	"database/sql"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"
)

func TestOpenAddsThePoolColumnsToAnOlderDatabase(t *testing.T) {
	path := filepath.Join(t.TempDir(), "telemetry.db")
	db, err := sql.Open("sqlite", "file:"+path)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(schema[2]); err != nil { // the requests table as it was before Pools
		t.Fatal(err)
	}
	if _, err := db.Exec(`INSERT INTO requests (at, host, deployment, recipe, client, api, status, outcome, prompt_tokens,
		cached_tokens, output_tokens, ttft_ms, duration_ms, prefill_tps, decode_tps, draft_offered, draft_accepted, effort)
		VALUES (1, 'h', 'd', 'r', 'c', 'chat', 200, 'ok', 0, 0, 0, 0, 0, 0, 0, 0, 0, '')`); err != nil {
		t.Fatal(err)
	}
	db.Close()
	for range 2 { // a second Open finds the columns there
		st, err := Open(path)
		if err != nil {
			t.Fatal(err)
		}
		st.Close()
	}
	st, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	var pool, reason string
	if err := st.db.QueryRow(`SELECT pool, pool_reason FROM requests`).Scan(&pool, &reason); err != nil {
		t.Fatal(err)
	}
	if pool != "" || reason != "" {
		t.Fatalf("an older row reads pool %q reason %q, want empty", pool, reason)
	}
}

func TestPoolUseCountsPerRecipeAndReason(t *testing.T) {
	st := openTestStore(t)
	now := time.Now()
	for _, q := range []Request{
		{At: now, Host: "h", Recipe: "a", Pool: "auto", PoolReason: "ready"},
		{At: now, Host: "h", Recipe: "a", Pool: "auto", PoolReason: "ready"},
		{At: now, Host: "h", Recipe: "b", Pool: "auto", PoolReason: "first"},
		{At: now, Host: "h", Recipe: "a"},                                                         // asked for by alias
		{At: now, Host: "other", Recipe: "a", Pool: "auto", PoolReason: "ready"},                  // another Host
		{At: now.Add(-48 * time.Hour), Host: "h", Recipe: "a", Pool: "auto", PoolReason: "first"}, // too old
	} {
		if err := st.AddRequest(q); err != nil {
			t.Fatal(err)
		}
	}
	got, err := st.PoolUse("h", "auto", now.Add(-time.Hour))
	if err != nil {
		t.Fatal(err)
	}
	want := map[string]map[string]int{"a": {"ready": 2}, "b": {"first": 1}}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("PoolUse = %v, want %v", got, want)
	}
}

func TestPoolClientsAndRecentListWhoAskedAndWhatItResolvedTo(t *testing.T) {
	st := openTestStore(t)
	base := time.Now().Add(-time.Hour).Truncate(time.Millisecond)
	at := func(m int) time.Time { return base.Add(time.Duration(m) * time.Minute) }
	for _, q := range []Request{
		{At: at(1), Host: "h", Recipe: "a", Client: "omp", Pool: "auto", PoolReason: "ready", Outcome: "ok", Status: 200},
		{At: at(2), Host: "h", Recipe: "b", Client: "claude-code", Pool: "auto", PoolReason: "first", Outcome: "ok", Status: 200},
		{At: at(3), Host: "h", Recipe: "max:claude-sonnet-5-5", Client: "omp", Pool: "auto", PoolReason: "first",
			PoolWhy: "plan max: on Pace", API: "provider", Outcome: "error", Status: 529},
		{At: at(4), Host: "h", Recipe: "a", Client: "omp"},                                                        // asked for an Alias
		{At: at(5), Host: "other", Recipe: "a", Client: "pi", Pool: "auto", PoolReason: "ready"},                  // another Host
		{At: base.Add(-48 * time.Hour), Host: "h", Recipe: "a", Client: "old", Pool: "auto", PoolReason: "ready"}, // too old
		{At: at(6), Host: "h", Recipe: "a", Client: "omp", Pool: "small", PoolReason: "ready"},                    // another Pool
	} {
		if err := st.AddRequest(q); err != nil {
			t.Fatal(err)
		}
	}
	since := base.Add(-time.Hour)
	clients, err := st.PoolClients("h", "auto", since)
	if err != nil {
		t.Fatal(err)
	}
	want := []PoolClient{{Client: "omp", Requests: 2, Last: at(3)}, {Client: "claude-code", Requests: 1, Last: at(2)}}
	if !reflect.DeepEqual(clients, want) {
		t.Fatalf("PoolClients = %+v, want %+v", clients, want)
	}
	recent, err := st.PoolRecent("h", "auto", since, 2)
	if err != nil {
		t.Fatal(err)
	}
	if len(recent) != 2 || recent[0].Recipe != "max:claude-sonnet-5-5" || recent[0].Why != "plan max: on Pace" || recent[0].API != "provider" ||
		recent[0].Outcome != "error" || recent[0].Status != 529 || recent[1].Recipe != "b" || recent[1].Reason != "first" {
		t.Fatalf("PoolRecent newest 2 = %+v", recent)
	}
	none, err := st.PoolRecent("h", "nope", since, 5)
	if err != nil || none == nil || len(none) != 0 {
		t.Fatalf("PoolRecent of a Pool nobody asked = %v, %v, want an empty list", none, err)
	}
}

func TestSwitchesNeedAStopForASwitchBetweenTheRequests(t *testing.T) {
	st := openTestStore(t)
	base := time.Now().Add(-time.Hour).Truncate(time.Second)
	at := func(ms int64) time.Time { return base.Add(time.Duration(ms) * time.Millisecond) }
	for _, q := range []Request{
		{At: at(1000), Host: "h", Deployment: "a", Recipe: "a", Client: "omp", DurationMS: 100},
		{At: at(2000), Host: "h", Deployment: "a", Recipe: "a", Client: "omp", DurationMS: 100},
		{At: at(2500), Host: "h", Recipe: "b", Client: "x"}, // never served
		{At: at(3000), Host: "h", Deployment: "b", Recipe: "b", Client: "pi", DurationMS: 500, PromptTokens: 7, OutputTokens: 3},
		{At: at(4000), Host: "h", Deployment: "b", Recipe: "b", Client: "pi", DurationMS: 100},
		{At: at(5000), Host: "h", Deployment: "a", Recipe: "a", Client: "omp", DurationMS: 100}, // after a restart: no switch stop
		{At: at(6000), Host: "h", Deployment: "b", Recipe: "b", Client: "omp", Pool: "auto", DurationMS: 200},
		{At: at(6500), Host: "other", Deployment: "c", Recipe: "c", Client: "omp", DurationMS: 100},
	} {
		if err := st.AddRequest(q); err != nil {
			t.Fatal(err)
		}
	}
	for _, e := range []Event{
		{At: at(3050), Host: "h", Deployment: "a", Recipe: "a", Kind: "stopped", Cause: "switch"},
		{At: at(4500), Host: "h", Deployment: "b", Recipe: "b", Kind: "stopped", Cause: "shutdown"},
		{At: at(6100), Host: "h", Deployment: "a", Recipe: "a", Kind: "stopped", Cause: "switch"},
	} {
		if err := st.AddEvent(e); err != nil {
			t.Fatal(err)
		}
	}
	got, err := st.Switches("h", base)
	if err != nil {
		t.Fatal(err)
	}
	want := []Switch{
		{At: at(3000), From: "a", To: "b", Client: "pi", Tokens: 10},
		{At: at(6000), From: "a", To: "b", Client: "omp", Pool: "auto"},
	}
	if len(got) != len(want) {
		t.Fatalf("Switches = %+v, want %+v", got, want)
	}
	for i := range want {
		if !got[i].At.Equal(want[i].At) || got[i].From != want[i].From || got[i].To != want[i].To ||
			got[i].Client != want[i].Client || got[i].Pool != want[i].Pool || got[i].Tokens != want[i].Tokens {
			t.Fatalf("Switches[%d] = %+v, want %+v", i, got[i], want[i])
		}
	}
}

func TestLoadsCountsReadyEventsPerRecipeInTheWindow(t *testing.T) {
	st := openTestStore(t)
	now := time.Now()
	for _, e := range []Event{
		{At: now, Host: "h", Recipe: "a", Kind: "ready"},
		{At: now, Host: "h", Recipe: "a", Kind: "ready"},
		{At: now, Host: "h", Recipe: "a", Kind: "requested"}, // a request to load, not a load
		{At: now, Host: "h", Recipe: "b", Kind: "ready"},
		{At: now, Host: "other", Recipe: "a", Kind: "ready"},
		{At: now.Add(-8 * 24 * time.Hour), Host: "h", Recipe: "b", Kind: "ready"}, // before the window
	} {
		if err := st.AddEvent(e); err != nil {
			t.Fatal(err)
		}
	}
	got, err := st.Loads("h", now.Add(-7*24*time.Hour))
	if err != nil {
		t.Fatal(err)
	}
	if want := map[string]int{"a": 2, "b": 1}; !reflect.DeepEqual(got, want) {
		t.Fatalf("Loads = %v, want %v", got, want)
	}
}

func TestProviderUseAddsUpAPoolsProviderCalls(t *testing.T) {
	st := openTestStore(t)
	now := time.Now()
	for _, q := range []Request{
		{At: now, Host: "h", API: "provider", Recipe: "max:opus", Pool: "default", PromptTokens: 1000, OutputTokens: 10, DurationMS: 3000},
		{At: now, Host: "h", API: "provider", Recipe: "max:opus", Pool: "default", PromptTokens: 500, OutputTokens: 20, DurationMS: 1000},
		{At: now, Host: "h", API: "chat", Recipe: "x/inkling", Pool: "default", PromptTokens: 9, DurationMS: 9}, // served here
		{At: now, Host: "h", API: "provider", Recipe: "anthropic/opus", PromptTokens: 9},                        // no Pool chose it
		{At: now.Add(-48 * time.Hour), Host: "h", API: "provider", Recipe: "max:opus", Pool: "default"},         // too old
	} {
		if err := st.AddRequest(q); err != nil {
			t.Fatal(err)
		}
	}
	got, err := st.ProviderUse("h", "default", now.Add(-time.Hour))
	if err != nil {
		t.Fatal(err)
	}
	want := map[string]ProviderUse{"max:opus": {Calls: 2, Tokens: 1530, DurationMS: 4000}}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("ProviderUse = %v, want %v", got, want)
	}
}

func TestPoolStepUseCountsReroutedRequestsAndTheirOutcomes(t *testing.T) {
	st := openTestStore(t)
	now := time.Now()
	for _, q := range []Request{
		{At: now, Host: "h", Pool: "auto", PoolClass: "tool-short", PoolDropped: "a", Outcome: "ok"},
		{At: now, Host: "h", Pool: "auto", PoolClass: "tool-short", PoolDropped: "?a", Outcome: "error"},
		{At: now, Host: "h", Pool: "auto", PoolClass: "tool-short", PoolDropped: "none-fit", Outcome: "ok"},
		{At: now, Host: "h", Pool: "auto", PoolClass: "tool-short", Outcome: "cancelled"},
		{At: now, Host: "h", Pool: "auto", PoolClass: "reply-long", Outcome: "ok"},
		{At: now, Host: "h", Pool: "auto", Outcome: "ok"}, // no class: the Pool has no step Strategy
	} {
		if err := st.AddRequest(q); err != nil {
			t.Fatal(err)
		}
	}
	got, err := st.PoolStepUse("h", "auto", now.Add(-time.Hour))
	if err != nil {
		t.Fatal(err)
	}
	want := []StepUse{
		{Class: "reply-long", Requests: 1, OK: 1},
		{Class: "tool-short", Requests: 4, Rerouted: 2, OK: 2, Errors: 1, Cancelled: 1, ReOK: 1, ReErrors: 1},
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("PoolStepUse = %+v, want %+v", got, want)
	}
}

func TestPoolRecentCarriesTheShapeAndReadsAnOlderRowAsUnknown(t *testing.T) {
	st := openTestStore(t)
	now := time.Now().Truncate(time.Millisecond)
	two, none := 2, ""
	if err := st.AddRequest(Request{At: now, Host: "h", Recipe: "a", Pool: "auto", PoolReason: "ready", RequestID: "r1",
		PromptTokens: 900, Effort: "high", PoolClass: "tool-long", Images: &two, Held: &none}); err != nil {
		t.Fatal(err)
	}
	if err := st.AddRequest(Request{At: now.Add(-time.Minute), Host: "h", Recipe: "a", Pool: "auto", PoolReason: "ready"}); err != nil {
		t.Fatal(err)
	}
	got, err := st.PoolRecent("h", "auto", now.Add(-time.Hour), 5)
	if err != nil || len(got) != 2 {
		t.Fatalf("PoolRecent = %+v, %v", got, err)
	}
	a := got[0]
	if a.RequestID != "r1" || a.PromptTokens != 900 || a.Effort != "high" || a.Class != "tool-long" ||
		a.Images == nil || *a.Images != 2 || a.Held == nil || *a.Held != "" {
		t.Fatalf("recorded shape = %+v", a)
	}
	if got[1].Images != nil || got[1].Held != nil {
		t.Fatalf("a row with no shape reads images %v held %v, want nil", got[1].Images, got[1].Held)
	}
}

func TestOpenAddsTheShapeColumnsToAnOlderRequestsTable(t *testing.T) {
	path := filepath.Join(t.TempDir(), "telemetry.db")
	old, err := sql.Open("sqlite", "file:"+path+"?_pragma=journal_mode(WAL)")
	if err != nil {
		t.Fatal(err)
	}
	for _, stmt := range schema {
		if _, err := old.Exec(stmt); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := old.Exec(`INSERT INTO requests (at, host, deployment, recipe, client, api, status, outcome, prompt_tokens,
		cached_tokens, output_tokens, ttft_ms, duration_ms, prefill_tps, decode_tps, draft_offered, draft_accepted, effort)
		VALUES (5000, 'h', 'd', 'a', 'omp', 'chat', 200, 'ok', 1, 0, 1, 1, 1, 1, 1, 0, 0, '')`); err != nil {
		t.Fatal(err)
	}
	old.Close()
	st, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	if n := count(t, st, `SELECT COUNT(*) FROM requests WHERE images IS NULL AND held IS NULL`); n != 1 {
		t.Fatalf("the older row has images and held NULL %d times, want 1", n)
	}
}

// The columns that say where a request came from only add: an older row reads as not known, and a vesta put back to the
// version before them still writes its rows.
func TestTheSessionColumnsLeaveAnOlderVestaWorking(t *testing.T) {
	path := filepath.Join(t.TempDir(), "telemetry.db")
	before := `INSERT INTO requests (at, host, deployment, recipe, client, api, status, outcome, prompt_tokens,
		cached_tokens, output_tokens, ttft_ms, duration_ms, prefill_tps, decode_tps, draft_offered, draft_accepted, effort)
		VALUES (5000, 'h', 'd', 'a', 'omp', 'chat', 200, 'ok', 1, 0, 1, 1, 1, 1, 1, 0, 0, '')`
	db, err := sql.Open("sqlite", "file:"+path)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	for _, stmt := range append(slices.Clone(schema), before) {
		if strings.Contains(stmt, "EXISTS sessions") {
			continue
		}
		if _, err := db.Exec(stmt); err != nil {
			t.Fatal(err)
		}
	}
	st, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	if err := st.SetSession("omp", "s1", "/src/a", time.Now()); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(before); err != nil {
		t.Fatalf("the older vesta's insert: %v", err)
	}
	rows, err := st.Requests("h", 10, 0)
	if err != nil || len(rows) != 2 || rows[0].Session+rows[0].Cwd+rows[1].Session+rows[1].Cwd != "" {
		t.Fatalf("rows %+v (%v), want two from no known session or folder", rows, err)
	}
}
