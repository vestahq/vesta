package telemetry

import (
	"math"
	"slices"
	"testing"
	"time"
)

// actBase is a whole five minutes, about half an hour ago: recent enough that a short range is read by the second.
func actBase() time.Time { return time.Now().Add(-30 * time.Minute).Truncate(5 * time.Minute) }

func addLoad(t *testing.T, st *Store, from time.Time, seconds int, load float64) {
	t.Helper()
	for i := range seconds {
		if err := st.AddSample(Sample{At: from.Add(time.Duration(i) * time.Second), Host: "h", Deployment: "m1",
			VRAMUsed: 20, VRAMTotal: 24, DeploymentVRAM: 18, UtilPct: load, PowerW: 200, TempC: 70}); err != nil {
			t.Fatal(err)
		}
	}
}

func addServed(t *testing.T, st *Store, client, dep string, at time.Time, dur time.Duration, mutate func(*Request)) {
	t.Helper()
	r := Request{At: at, Host: "h", Client: client, Deployment: dep, Recipe: "card/" + dep, API: "chat", Status: 200, Outcome: "ok",
		DurationMS: dur.Milliseconds(), OutputTokens: 100, TTFTMS: 500, DecodeTPS: 50}
	if mutate != nil {
		mutate(&r)
	}
	if err := st.AddRequest(r); err != nil {
		t.Fatal(err)
	}
}

// inFolder says a request was made in a Harness session that runs in cwd.
func inFolder(session, cwd string) func(*Request) {
	return func(r *Request) { r.Session, r.Cwd = session, cwd }
}

func activity(t *testing.T, st *Store, from, to time.Time, client string, open ...InFlight) Activity {
	t.Helper()
	a, err := st.Activity("h", from, to, Who{Client: client}, open)
	if err != nil {
		t.Fatal(err)
	}
	for _, n := range []int{len(a.Load), len(a.PowerW), len(a.TempC), len(a.VRAMUsed), len(a.VRAMTotal), len(a.Outside)} {
		if n != len(a.T) {
			t.Fatalf("a column has %d buckets, want %d", n, len(a.T))
		}
	}
	return a
}

func near(a, b float64) bool { return math.Abs(a-b) < 0.6 }

func useBy(a Activity, client string) Use {
	for _, u := range a.Users {
		if u.Client == client {
			return u
		}
	}
	return Use{}
}

// The load of a moment goes to whoever had a request running then, evenly, and to nobody when none did. A bucket with
// no sample is nil, not idle.
func TestActivitySplitsTheLoadOverTheRequestsRunning(t *testing.T) {
	st := openTestStore(t)
	t0 := actBase()
	addLoad(t, st, t0, 180, 80)                             // minutes 0 to 2
	addLoad(t, st, t0.Add(4*time.Minute), 60, 0)            // minute 4; minute 3 has no samples
	addServed(t, st, "omp", "m1", t0, 119*time.Second, nil) // minutes 0 and 1
	addServed(t, st, "exam", "m1", t0.Add(time.Minute), 59*time.Second, nil)
	// Neither ran on the card: a Provider's call, and one refused before it reached an engine.
	addServed(t, st, "omp", "", t0.Add(2*time.Minute), 50*time.Second, func(r *Request) { r.API = "provider" })
	addServed(t, st, "pi", "", t0.Add(2*time.Minute), 50*time.Second, func(r *Request) { r.Outcome = "error" })

	a := activity(t, st, t0, t0.Add(time.Hour), "")
	if a.Step != 60 || a.From != t0.Unix() || len(a.T) != 60 {
		t.Fatalf("step %d from %d with %d buckets, want 60 from %d with 60", a.Step, a.From, len(a.T), t0.Unix())
	}
	if len(a.Users) != 2 || a.Users[0].Client != "omp" || a.Users[1].Client != "exam" {
		t.Fatalf("users = %+v, want omp then exam", a.Users)
	}
	omp, exam := a.Users[0], a.Users[1]
	for i, want := range []struct{ load, omp, exam, outside float64 }{{80, 80, 0, 0}, {80, 40, 40, 0}, {80, 0, 0, 80}} {
		if !near(*a.Load[i], want.load) || !near(omp.Load[i], want.omp) || !near(exam.Load[i], want.exam) || !near(a.Outside[i], want.outside) {
			t.Errorf("minute %d: load %.1f, omp %.1f, exam %.1f, outside %.1f; want %+v", i, *a.Load[i], omp.Load[i], exam.Load[i], a.Outside[i], want)
		}
	}
	if a.Load[3] != nil || a.TempC[3] != nil || a.VRAMUsed[3] != nil {
		t.Errorf("minute 3 has no samples: load %v, temp %v, vram %v, want nil", a.Load[3], a.TempC[3], a.VRAMUsed[3])
	}
	if a.Sampled[0] != 60 || a.Sampled[3] != 0 {
		t.Errorf("%d and %d s sampled in minutes 0 and 3, want 60 and 0", a.Sampled[0], a.Sampled[3])
	}
	if a.Load[4] == nil || *a.Load[4] != 0 {
		t.Errorf("minute 4 was idle: load %v, want 0", a.Load[4])
	}
	if !near(a.LoadS, 144) || !near(omp.LoadS+exam.LoadS+a.OutsideS, a.LoadS) || a.SampledS != 240 {
		t.Errorf("load %.1f s (omp %.1f, exam %.1f, outside %.1f) of %d s sampled, want 144 of 240 that adds up", a.LoadS, omp.LoadS, exam.LoadS, a.OutsideS, a.SampledS)
	}
	if a.Held["m1"][0] != 18 || *a.VRAMTotal[0] != 24 {
		t.Errorf("held %v of %d, want 18 of 24", a.Held["m1"][0], *a.VRAMTotal[0])
	}
}

// A rolled-up minute has one load: a request that ran for a quarter of it cannot have caused more than a quarter.
func TestActivityBoundsWhatARequestCausedInAMinuteRow(t *testing.T) {
	st := openTestStore(t)
	t0 := time.Now().Add(-48 * time.Hour).Truncate(time.Hour)
	addLoad(t, st, t0, 60, 90)
	if err := st.Rollup(24 * time.Hour); err != nil {
		t.Fatal(err)
	}
	addServed(t, st, "omp", "m1", t0.Add(10*time.Second), 14*time.Second, nil) // and the second a card's reading lags
	a := activity(t, st, t0, t0.Add(time.Hour), "")
	if a.Step != 60 || !near(*a.Load[0], 90) || !near(a.Users[0].Load[0], 25) || !near(a.Outside[0], 65) {
		t.Fatalf("step %d, load %v, omp %v, outside %v; want 60, 90, 25, 65", a.Step, *a.Load[0], a.Users[0].Load[0], a.Outside[0])
	}
}

// A request in flight has no record yet; its load is its Client's all the same.
func TestActivityCountsRequestsInFlight(t *testing.T) {
	st := openTestStore(t)
	t0 := time.Now().Add(-5 * time.Minute).Truncate(time.Minute)
	addLoad(t, st, t0, 120, 70)
	a := activity(t, st, t0, time.Now(), "", InFlight{At: t0.Add(-time.Minute), Client: "omp", Deployment: "m1"})
	if u := useBy(a, "omp"); u.Running != 1 || u.Requests != 1 || !near(u.LoadS, 84) || a.OutsideS != 0 {
		t.Fatalf("omp = %+v with %.1f s outside, want one running request with 84 s of load", u, a.OutsideS)
	}
}

func TestActivityTrends(t *testing.T) {
	st := openTestStore(t)
	t0 := actBase()
	speed := func(tps float64, ttft int64) func(*Request) {
		return func(r *Request) { r.DecodeTPS, r.TTFTMS = tps, ttft }
	}
	addServed(t, st, "omp", "m1", t0.Add(-time.Minute), 90*time.Second, speed(1, 1)) // asked before the range, still running in it
	for i, tps := range []float64{10, 20, 30, 40, 50} {
		addServed(t, st, "omp", "m1", t0.Add(time.Duration(i)*time.Second), time.Second, speed(tps, int64(tps)*100))
	}
	addServed(t, st, "omp", "m1", t0.Add(6*time.Second), time.Second, func(r *Request) { r.Outcome, r.Status = "error", 500 })
	addServed(t, st, "omp", "m1", t0.Add(7*time.Second), time.Second, func(r *Request) { r.Outcome = "cancelled" })
	addServed(t, st, "omp", "m1", t0.Add(8*time.Second), time.Second, func(r *Request) { r.OutputTokens, r.DecodeTPS, r.TTFTMS = 3, 900, 0 }) // too short to tell
	// vLLM reports no decode speed: 100 tokens in the 2 s after the first.
	addServed(t, st, "exam", "m2", t0.Add(8*time.Minute), 3*time.Second, speed(0, 1000))

	a := activity(t, st, t0, t0.Add(time.Hour), "")
	if len(a.Models) != 2 || a.Models[0].Deployment != "m1" || a.Models[1].Deployment != "m2" {
		t.Fatalf("models = %+v, want m1 and m2", a.Models)
	}
	m1, m2 := a.Models[0], a.Models[1]
	if m1.Answers != 6 || m1.Failed != 1 || m1.TPS != (Spread{5, 20, 30, 40}) || m1.TTFT != (Spread{5, 2, 3, 4}) || m1.LastTPS != 50 {
		t.Errorf("m1 = %d answers, %d failed, %+v tok/s, %+v s, last %v", m1.Answers, m1.Failed, m1.TPS, m1.TTFT, m1.LastTPS)
	}
	in := func(at time.Time) int { return int((at.Unix() - a.TrendT[0]) / a.TrendStep) }
	if a.TrendStep != 300 || len(m1.TPSAt) != len(a.TrendT) {
		t.Fatalf("trend step %d s with %d buckets for %d starts, want 300 s and one for each", a.TrendStep, len(m1.TPSAt), len(a.TrendT))
	}
	if v := m1.TPSAt[in(t0)]; v == nil || *v != m1.TPS || m1.TPSAt[in(t0)+1] != nil {
		t.Errorf("m1 per 5 minutes = %v then %v, want all of it then nothing", v, m1.TPSAt[in(t0)+1])
	}
	if v := m2.TPSAt[in(t0.Add(8*time.Minute))]; v == nil || v.Mid != 50 {
		t.Errorf("m2 eight minutes in = %+v, want 50 tok/s from its tokens and time", v)
	}
	if u := useBy(a, "omp"); u.Requests != 9 {
		t.Errorf("omp was served %d requests, want 9: the one asked before the range was running in it", u.Requests)
	}

	only := activity(t, st, t0, t0.Add(time.Hour), "exam")
	if len(only.Models) != 1 || only.Models[0].Deployment != "m2" || len(only.Users) != 2 {
		t.Errorf("exam alone: models %+v and %d users, want m2's trend and both users", only.Models, len(only.Users))
	}
}

func TestActivityAddsUpProviderCalls(t *testing.T) {
	st := openTestStore(t)
	t0 := actBase()
	call := func(recipe, outcome string, ttft int64) {
		addServed(t, st, "omp", "", t0, time.Second, func(r *Request) {
			r.API, r.Recipe, r.Outcome, r.TTFTMS, r.PromptTokens = "provider", recipe, outcome, ttft, 1000
		})
	}
	call("max:a", "ok", 1000)
	call("max:a", "ok", 3000)
	call("max:a", "error", 9000)
	call("x/b", "ok", 0)
	a := activity(t, st, t0, t0.Add(time.Hour), "")
	want := []ProviderModel{{Recipe: "max:a", Calls: 3, Failed: 1, TTFT: 2, TokensIn: 3000, TokensOut: 300}, {Recipe: "x/b", Calls: 1, TokensIn: 1000, TokensOut: 100}}
	if len(a.Providers) != 2 || a.Providers[0] != want[0] || a.Providers[1] != want[1] {
		t.Fatalf("providers = %+v, want %+v", a.Providers, want)
	}
	if len(a.Users) != 0 || len(a.Models) != 0 {
		t.Fatalf("a Provider call used the card: users %+v, models %+v", a.Users, a.Models)
	}
}

func TestActivityStepKeepsTheBucketsFew(t *testing.T) {
	for _, c := range []struct{ span, fine, load, trend time.Duration }{
		{5 * time.Minute, time.Second, 10 * time.Second, 15 * time.Second},
		{5 * time.Minute, time.Minute, time.Minute, time.Minute},
		{time.Hour, time.Second, time.Minute, 5 * time.Minute},
		{24 * time.Hour, time.Minute, 15 * time.Minute, time.Hour},
		{7 * 24 * time.Hour, time.Minute, 2 * time.Hour, 6 * time.Hour},
		{MaxActivitySpan, time.Minute, 2 * time.Hour, 12 * time.Hour},
	} {
		if load, trend := activityStep(c.span, c.fine, activityBuckets), activityStep(c.span, c.fine, trendBuckets); load != c.load || trend != c.trend {
			t.Errorf("%v of samples %v apart: buckets of %v and %v, want %v and %v", c.span, c.fine, load, trend, c.load, c.trend)
		}
	}
	st := openTestStore(t)
	now := time.Now()
	for _, span := range []time.Duration{0, -time.Hour, MaxActivitySpan + time.Second} {
		if _, err := st.Activity("h", now.Add(-span), now, Who{}, nil); err == nil {
			t.Errorf("Activity over %v: no error", span)
		}
	}
}

// A Client's load splits by the folder its sessions run in; what came with no folder stays apart, never in another's.
func TestActivitySplitsAClientByFolder(t *testing.T) {
	st := openTestStore(t)
	t0 := actBase()
	addLoad(t, st, t0, 240, 100)
	addServed(t, st, "omp", "m1", t0, 59*time.Second, inFolder("s1", "/src/a"))
	addServed(t, st, "omp", "m1", t0.Add(time.Minute), 59*time.Second, inFolder("s2", "/src/a"))
	addServed(t, st, "omp", "m2", t0.Add(2*time.Minute), 59*time.Second, inFolder("s3", "/src/b"))
	addServed(t, st, "omp", "m1", t0.Add(3*time.Minute), 59*time.Second, nil)

	a := activity(t, st, t0, t0.Add(time.Hour), "", InFlight{At: time.Now().Add(-time.Second), Client: "omp", Deployment: "m2", Session: "s4", Cwd: "/src/b"})
	got := map[string]float64{}
	for _, u := range a.Users {
		got[u.Cwd+" "+u.Deployment] = u.LoadS
	}
	if len(got) != 3 || !near(got["/src/a m1"], 120) || !near(got["/src/b m2"], 60) || !near(got[" m1"], 60) || !near(a.LoadS, 240) {
		t.Fatalf("load by folder and model = %v of %.1f s, want /src/a 120, /src/b 60 and 60 with no folder", got, a.LoadS)
	}
	if want := []Folder{{"omp", "/src/a", 2}, {"omp", "/src/b", 2}}; !slices.Equal(a.Folders, want) {
		t.Fatalf("folders = %+v, want %+v: the session in flight counts, the row with no folder does not", a.Folders, want)
	}

	for cwd, want := range map[string]int{"/src/a": 2, "/src/b": 1, "": 1, "/src": 0} {
		only, err := st.Activity("h", t0, t0.Add(time.Hour), Who{Client: "omp", Cwd: &cwd}, nil)
		if err != nil {
			t.Fatal(err)
		}
		n := 0
		for _, m := range only.Models {
			n += m.Answers
		}
		if n != want || !near(only.LoadS, 240) {
			t.Errorf("only folder %q: %d answers and %.0f s of load, want %d of the whole 240", cwd, n, only.LoadS, want)
		}
	}
}

func TestSessionCwdIsWhatItsClientLastSaid(t *testing.T) {
	st := openTestStore(t)
	for _, x := range [][3]string{{"omp", "s1", "/src/a"}, {"omp", "s1", "/src/b"}, {"pi", "s1", "/src/c"}} {
		if err := st.SetSession(x[0], x[1], x[2], time.Now()); err != nil {
			t.Fatal(err)
		}
	}
	for _, c := range [][3]string{{"omp", "s1", "/src/b"}, {"pi", "s1", "/src/c"}, {"omp", "s2", ""}, {"exam", "s1", ""}} {
		if got, err := st.SessionCwd(c[0], c[1]); err != nil || got != c[2] {
			t.Errorf("%s's %s runs in %q (%v), want %q", c[0], c[1], got, err, c[2])
		}
	}
}

// Served is what ran in a range: a request asked before it that was still running is what a busy card's bar is about.
func TestServedPicksWhatRanInTheRange(t *testing.T) {
	st := openTestStore(t)
	t0 := actBase()
	addServed(t, st, "omp", "m1", t0.Add(-time.Minute), 2*time.Minute, nil)                    // 1: running into it
	addServed(t, st, "omp", "m1", t0.Add(-time.Minute), 30*time.Second, nil)                   // 2: over before it
	addServed(t, st, "exam", "m2", t0.Add(time.Minute), time.Second, inFolder("s1", "/src/a")) // 3
	addServed(t, st, "omp", "m2", t0.Add(2*time.Minute), time.Second, nil)                     // 4
	addServed(t, st, "omp", "m1", t0.Add(10*time.Minute), time.Second, nil)                    // 5: after it
	addServed(t, st, "omp", "", t0.Add(time.Minute), time.Second, func(r *Request) { r.API = "provider" })
	in := ServedFilter{From: t0, To: t0.Add(5 * time.Minute)}
	for _, c := range []struct {
		name   string
		mutate func(*ServedFilter)
		limit  int
		want   []int64
	}{
		{"all", func(*ServedFilter) {}, 10, []int64{4, 3, 1}},
		{"a Client", func(f *ServedFilter) { f.Client = "omp" }, 10, []int64{4, 1}},
		{"a folder", func(f *ServedFilter) { f.Cwd = new("/src/a") }, 10, []int64{3}},
		{"no known folder", func(f *ServedFilter) { f.Client, f.Cwd = "omp", new("") }, 10, []int64{4, 1}},
		{"a Deployment", func(f *ServedFilter) { f.Deployment = "m2" }, 10, []int64{4, 3}},
		{"both", func(f *ServedFilter) { f.Client, f.Deployment = "omp", "m2" }, 10, []int64{4}},
		{"the next page", func(f *ServedFilter) { f.Before = 4 }, 1, []int64{3}},
	} {
		f := in
		c.mutate(&f)
		got, err := st.Served("h", f, c.limit)
		if err != nil {
			t.Fatal(err)
		}
		if ids := requestIDs(got); !slices.Equal(ids, c.want) {
			t.Errorf("%s: ids %v, want %v", c.name, ids, c.want)
		}
	}
}

func TestLiveKeepsRequestsUntilTheyEnd(t *testing.T) {
	var none *Live
	none.Begin(InFlight{Client: "omp"})()
	if got := none.List(); len(got) != 0 {
		t.Fatalf("a nil Live lists %v", got)
	}
	var l Live
	now := time.Now()
	endB := l.Begin(InFlight{At: now, Client: "b"})
	endA := l.Begin(InFlight{At: now.Add(-time.Second), Client: "a"})
	if got := l.List(); len(got) != 2 || got[0].Client != "a" || got[1].Client != "b" {
		t.Fatalf("List = %+v, want a then b", got)
	}
	endA()
	endA()
	if got := l.List(); len(got) != 1 || got[0].Client != "b" {
		t.Fatalf("after a ended, List = %+v, want b", got)
	}
	endB()
}
