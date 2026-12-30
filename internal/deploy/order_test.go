package deploy

import (
	"context"
	"errors"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/vestahq/vesta/internal/config"
	"github.com/vestahq/vesta/internal/cookbook"
	"github.com/vestahq/vesta/internal/executor"
	"github.com/vestahq/vesta/internal/fit"
	"github.com/vestahq/vesta/internal/telemetry"
)

const (
	firstName = "inkling-2-mini.basalt.256k"            // "inkling", the member the Pool's order asks for
	laterName = "inkling-2-mini-3d-coder.llama.cpp.64k" // "coder-3d", the later member, which holds the card
)

// orderManager is a Manager with coder-3d Ready, a drain of 100 ms, and a clock the test moves.
func orderManager(t *testing.T) (*Manager, *fakeExec, *time.Time) {
	t.Helper()
	ex := newFakeExec()
	m, _ := newTestManager(t, ex, newEngine(t, "x", 0).URL)
	m.timing.orderDrain = 100 * time.Millisecond
	now := time.Now()
	m.now = func() time.Time { return now }
	if _, err := m.Ensure(context.Background(), "coder-3d", "cli"); err != nil {
		t.Fatal(err)
	}
	now = now.Add(time.Hour)
	return m, ex, &now
}

func loadedNames(m *Manager) []string {
	var out []string
	for _, s := range m.Loaded() {
		out = append(out, s.Name)
	}
	return out
}

func inOrder(m *Manager) error {
	_, release, err := m.AcquireInOrder(context.Background(), "inkling", "client:a")
	release()
	return err
}

func recipeOf(t *testing.T, m *Manager, name string) cookbook.Recipe {
	t.Helper()
	r, err := m.cat.Current().Resolve(name, m.host.Cards)
	if err != nil {
		t.Fatal(err)
	}
	return r
}

func TestOrderSwitchesTheCardFromAnIdleLaterMember(t *testing.T) {
	m, _, _ := orderManager(t)
	if err := inOrder(m); err != nil {
		t.Fatal(err)
	}
	if got := loadedNames(m); !slices.Equal(got, []string{firstName}) {
		t.Fatalf("loaded %v, want %s", got, firstName)
	}
}

// The start by order waits for the requests in flight, and gives up rather than cut one off: the Deployment stays, and
// the next request does not wait again.
func TestOrderNeverCutsOffARequestInFlight(t *testing.T) {
	m, ex, now := orderManager(t)
	_, release, err := m.Acquire(context.Background(), "coder-3d", "client:b")
	if err != nil {
		t.Fatal(err)
	}
	if err := inOrder(m); !errors.Is(err, ErrNoRoom) || !strings.Contains(err.Error(), "still answering requests") {
		t.Fatalf("err %v, want a refusal that names the requests in flight", err)
	}
	if got := loadedNames(m); !slices.Equal(got, []string{laterName}) || ex.stopCount() != 0 {
		t.Fatalf("loaded %v after %d stops, want %s untouched", got, ex.stopCount(), laterName)
	}
	release()
	from := time.Now()
	if err := inOrder(m); !errors.Is(err, ErrNoRoom) || time.Since(from) > m.timing.orderDrain/2 {
		t.Fatalf("err %v after %v, want the next request refused at once", err, time.Since(from))
	}
	*now = now.Add(m.timing.orderEvery)
	if err := inOrder(m); err != nil {
		t.Fatalf("after orderEvery: %v", err)
	}
}

func TestOrderSwitchesOnceTheRequestsInFlightEnd(t *testing.T) {
	m, _, _ := orderManager(t)
	m.timing.orderDrain = 5 * time.Second
	_, release, err := m.Acquire(context.Background(), "coder-3d", "client:b")
	if err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	go func() { done <- inOrder(m) }()
	waitFor(t, "the switch to wait", func() bool { m.mu.Lock(); defer m.mu.Unlock(); return m.waitKey == laterName })
	if got := loadedNames(m); !slices.Equal(got, []string{laterName}) {
		t.Fatalf("loaded %v while a request runs", got)
	}
	release()
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	if got := loadedNames(m); !slices.Equal(got, []string{firstName}) {
		t.Fatalf("loaded %v, want %s", got, firstName)
	}
}

// Other processes may take the card while the switch waits: it is judged again before anything stops.
func TestOrderJudgesTheCardAgainAfterItsWait(t *testing.T) {
	m, ex, _ := orderManager(t)
	m.timing.orderDrain = 5 * time.Second
	_, release, err := m.Acquire(context.Background(), "coder-3d", "client:b")
	if err != nil {
		t.Fatal(err)
	}
	reads := 0
	m.fit = func(_ config.Host, _ *cookbook.Catalog, _ *telemetry.Store, r cookbook.Recipe) (fit.Verdict, error) {
		if reads++; reads > 2 { // OrderWait's and the start's own come before the wait
			return fit.Verdict{Recipe: r, Card: "card contested: needs 29.0 GiB, 28.8 free"}, nil
		}
		return fit.Verdict{Recipe: r}, nil
	}
	done := make(chan error, 1)
	go func() { done <- inOrder(m) }()
	waitFor(t, "the switch to wait", func() bool { m.mu.Lock(); defer m.mu.Unlock(); return m.waitKey == laterName })
	release()
	if err := <-done; !IsCardContested(err) {
		t.Fatalf("err %v, want a contested card", err)
	}
	if got := loadedNames(m); !slices.Equal(got, []string{laterName}) || ex.stopCount() != 0 {
		t.Fatalf("loaded %v after %d stops, want %s untouched", got, ex.stopCount(), laterName)
	}
}

// A switch that does not come up puts back what it replaced, with nobody asking, and is not tried again at every request.
func TestOrderPutsBackWhatAFailedStartReplaced(t *testing.T) {
	for _, c := range []struct {
		name string
		fail func(t *testing.T, m *Manager, ex *fakeExec)
	}{
		{"the engine runs out of memory", func(t *testing.T, m *Manager, ex *fakeExec) {
			waitFor(t, "the first member's process", func() bool { return ex.proc(firstName) != nil })
			ex.proc(firstName).exit(exitErr(1))
		}},
		// Berth and the local Executor both say an engine that ended freed its card, often before reap reads the exit.
		{"the executor says first that the card is free", func(t *testing.T, m *Manager, ex *fakeExec) {
			waitFor(t, "the first member's process", func() bool { return ex.proc(firstName) != nil && len(loadedNames(m)) == 1 })
			m.handle(context.Background(), executor.Event{Kind: executor.EvFreed, Name: firstName})
			ex.proc(firstName).exit(exitErr(1))
		}},
		{"it is not ready in time", func(*testing.T, *Manager, *fakeExec) {}},
	} {
		t.Run(c.name, func(t *testing.T) {
			m, ex, now := orderManager(t)
			loading, _ := newToggleEngine(t, "never")
			ok := newEngine(t, "x", 0)
			m.render = func(_ config.Host, _ *cookbook.Catalog, r cookbook.Recipe) (executor.Spec, string, error) {
				url := ok.URL
				if r.Short() == firstName {
					url = loading.URL
				}
				return executor.Spec{Name: r.Short(), Argv: []string{"engine"}}, url, nil
			}
			m.timing.readyTimeout = 300 * time.Millisecond
			done := make(chan error, 1)
			go func() { done <- inOrder(m) }()
			c.fail(t, m, ex)
			if err := <-done; err == nil {
				t.Fatal("the start did not fail")
			}
			waitFor(t, "the later member to be loaded again", func() bool {
				return slices.Equal(loadedNames(m), []string{laterName}) && m.statusOf(laterName).State == Ready
			})
			if st := m.statusOf(laterName); st.Cause != CauseRestore {
				t.Fatalf("cause %q, want %q", st.Cause, CauseRestore)
			}
			starts := ex.startCount()
			for range 5 {
				if err := inOrder(m); !errors.Is(err, ErrNoRoom) {
					t.Fatalf("err %v, want a refusal", err)
				}
			}
			*now = now.Add(m.timing.orderEvery - time.Second)
			if err := inOrder(m); !errors.Is(err, ErrNoRoom) || ex.startCount() != starts {
				t.Fatalf("err %v, %d starts more, want none before orderEvery", err, ex.startCount()-starts)
			}
		})
	}
}

func TestOrderWaitsLongerAtEachFailureInARow(t *testing.T) {
	m, _, now := orderManager(t)
	r := recipeOf(t, m, "inkling")
	next := func() time.Duration {
		m.noteOrderFailure(newRun(firstName, r.ID, "inkling", "", "", "client:a"))
		return m.order[firstName].until.Sub(*now)
	}
	var got []time.Duration
	for range 6 {
		w := next()
		got = append(got, w)
		*now = now.Add(w)
	}
	want := []time.Duration{10 * time.Minute, 20 * time.Minute, 40 * time.Minute, 80 * time.Minute, 2 * time.Hour, 2 * time.Hour}
	if !slices.Equal(got, want) {
		t.Fatalf("waits %v, want %v", got, want)
	}
	*now = now.Add(5 * time.Hour)
	if w := next(); w != 10*time.Minute {
		t.Fatalf("a failure long after the last waits %v, want 10m", w)
	}
}

// Another Client that keeps asking for the later member by name gets it each time; the order takes the card back at most
// once per orderEvery, and until then the later member answers the Pool.
func TestOrderDoesNotPingPongWithAnotherClient(t *testing.T) {
	m, ex, now := orderManager(t)
	switches := 0
	for range 30 { // a minute apart: half an hour of both Clients
		before := ex.startCount()
		if err := inOrder(m); err != nil && !errors.Is(err, ErrNoRoom) {
			t.Fatal(err)
		}
		switches += ex.startCount() - before
		if _, err := m.Ensure(context.Background(), "coder-3d", "client:b"); err != nil {
			t.Fatal(err)
		}
		*now = now.Add(time.Minute)
	}
	if switches != 3 {
		t.Fatalf("the order switched the card %d times in 30 minutes, want 3", switches)
	}
}

// As seen live: the card was emptied 110 s after the first member's last start, and the order loaded it again at once.
// The limit holds whatever holds the card, nothing included.
func TestOrderLimitHoldsOnAnEmptyCard(t *testing.T) {
	m, ex, now := orderManager(t)
	if err := inOrder(m); err != nil {
		t.Fatal(err)
	}
	m.opMu.Lock()
	err := m.stop(context.Background(), m.runs[firstName], CauseSwitch) // the half of a switch that was given up
	m.opMu.Unlock()
	if err != nil || len(loadedNames(m)) != 0 {
		t.Fatalf("err %v, loaded %v, want an empty card", err, loadedNames(m))
	}
	starts := ex.startCount()
	*now = now.Add(110 * time.Second)
	if err := inOrder(m); !errors.Is(err, ErrNoRoom) || ex.startCount() != starts {
		t.Fatalf("err %v, %d starts, want none 110 s after the last", err, ex.startCount()-starts)
	}
	*now = now.Add(m.timing.orderEvery - 110*time.Second)
	if err := inOrder(m); err != nil {
		t.Fatalf("after orderEvery: %v", err)
	}
}

// The owner's omp: a request by name for the later member every 15 s, one in four of them given up mid-switch, beside a
// Client of the Pool. Each start by order costs at most one load of each member.
func TestOrderBoundsTheLoadsUnderAStreamOfRequestsByName(t *testing.T) {
	m, ex, now := orderManager(t)
	before, first := ex.startCount(), []time.Time{}
	for i := range 240 { // an hour
		n := ex.startCount()
		if err := inOrder(m); err != nil && !errors.Is(err, ErrNoRoom) {
			t.Fatal(err)
		}
		if ex.startCount() > n {
			first = append(first, *now)
		}
		ctx, leave := context.WithCancel(context.Background())
		if i%4 == 0 {
			ex.mu.Lock()
			ex.stopGate = make(chan struct{})
			gate, stops := ex.stopGate, len(ex.stops)
			ex.mu.Unlock()
			go func() { // leaves once the switch, if there is one, has asked for the stop
				for range 20 {
					if ex.stopCount() > stops {
						break
					}
					time.Sleep(time.Millisecond)
				}
				leave()
				time.Sleep(2 * time.Millisecond)
				close(gate)
			}()
		}
		_, _ = m.Ensure(ctx, "coder-3d", "client:omp")
		leave()
		waitFor(t, "the later member", func() bool { return slices.Equal(loadedNames(m), []string{laterName}) })
		*now = now.Add(15 * time.Second)
	}
	for i := 1; i < len(first); i++ {
		if d := first[i].Sub(first[i-1]); d < m.timing.orderEvery {
			t.Errorf("two loads by order %v apart", d)
		}
	}
	if loads := ex.startCount() - before; len(first) != 6 || loads != 12 {
		t.Fatalf("%d loads by order and %d in all in an hour, want 6 and 12", len(first), loads)
	}
}

// The card's usage falls before the engine's own does while it frees memory, so for some seconds other processes read as
// holding less than they do. A start by order needs the steady reading, before it stops anything and after its wait.
func TestOrderNeedsASteadyReading(t *testing.T) {
	m, ex, _ := orderManager(t)
	r := recipeOf(t, m, "inkling")
	m.fit = func(_ config.Host, _ *cookbook.Catalog, _ *telemetry.Store, r cookbook.Recipe) (fit.Verdict, error) {
		return fit.Verdict{Recipe: r}, nil
	}
	m.unsteady = func(config.Host, *cookbook.Catalog, *telemetry.Store, fit.Verdict) string {
		return "only on some readings"
	}
	if why := m.OrderWait(r); why != "only on some readings" {
		t.Fatalf("OrderWait %q", why)
	}
	if err := inOrder(m); !errors.Is(err, ErrNoRoom) || ex.stopCount() != 0 {
		t.Fatalf("err %v after %d stops, want a refusal and none", err, ex.stopCount())
	}

	m.timing.orderDrain = 5 * time.Second
	reads := 0
	m.unsteady = func(config.Host, *cookbook.Catalog, *telemetry.Store, fit.Verdict) string {
		if reads++; reads > 1 {
			return "only on some readings"
		}
		return ""
	}
	_, release, err := m.Acquire(context.Background(), "coder-3d", "client:b")
	if err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	go func() { done <- inOrder(m) }()
	waitFor(t, "the switch to wait", func() bool { m.mu.Lock(); defer m.mu.Unlock(); return m.waitKey == laterName })
	release()
	if err := <-done; !errors.Is(err, ErrNoRoom) || ex.stopCount() != 0 {
		t.Fatalf("after the wait: err %v after %d stops, want a refusal and none", err, ex.stopCount())
	}
	// By name it is the Fit's best reading that counts, as before.
	if _, err := m.Ensure(context.Background(), "inkling", "client:b"); err != nil {
		t.Fatal(err)
	}
}

// A switch whose Client left and that does not get the card either did not find a bad engine, but the card is not left
// empty.
func TestOrderPutsBackWhatItReplacedWhenTheCardNeverComes(t *testing.T) {
	m, ex, _ := orderManager(t)
	m.timing.grantWait = 20 * time.Millisecond
	ex.startGate, ex.startEntered = make(chan struct{}), make(chan struct{}, 1)
	ctx, leave := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() {
		_, _, err := m.AcquireInOrder(ctx, "inkling", "client:a")
		done <- err
	}()
	<-ex.startEntered
	leave()
	<-done
	close(ex.startGate)
	waitFor(t, "the later member to be loaded again", func() bool { return slices.Equal(loadedNames(m), []string{laterName}) })
	m.mu.Lock()
	defer m.mu.Unlock()
	if mark := m.order[firstName]; !mark.failed.IsZero() || mark.took.IsZero() {
		t.Fatalf("mark %+v, want the card taken and no failure", mark)
	}
}

func TestOrderWaitNamesWhatHoldsTheCard(t *testing.T) {
	m, _, now := orderManager(t)
	r := recipeOf(t, m, "inkling")
	if why := m.OrderWait(r); why != "" {
		t.Fatalf("a card free to take: %q", why)
	}
	for _, c := range []struct {
		name, want string
		set, undo  func()
	}{
		{"claim", "a claim (steam)", func() { m.claims = []string{"steam"} }, func() { m.claims = nil }},
		{"keep", "kept for idol.service", func() { m.kept.by["idol.service"] = Keep{Unit: "idol.service", At: *now} }, func() { clear(m.kept.by) }},
		{"free", "vesta free", func() { m.release = func() error { return nil } }, func() { m.release = nil }},
		{"oom", "ran out of GPU memory", func() { m.oom[firstName] = oomMark{at: *now} }, func() { clear(m.oom) }},
	} {
		c.set()
		if why := m.OrderWait(r); !strings.Contains(why, c.want) {
			t.Errorf("%s: %q, want %q", c.name, why, c.want)
		}
		if err := inOrder(m); !errors.Is(err, ErrNoRoom) {
			t.Errorf("%s: err %v, want a refusal", c.name, err)
		}
		c.undo()
	}
	if got := loadedNames(m); !slices.Equal(got, []string{laterName}) {
		t.Fatalf("loaded %v, want %s untouched", got, laterName)
	}
}

// The limits are the order's alone: a model asked for by name starts whatever they say, and a Down forgets them.
func TestOrderLimitsOnlyTheOrder(t *testing.T) {
	m, _, now := orderManager(t)
	m.order[firstName] = orderMark{until: now.Add(time.Hour), why: "it failed"}
	r := recipeOf(t, m, "inkling")
	if why := m.OrderWait(r); !strings.Contains(why, "it failed") {
		t.Fatalf("OrderWait %q", why)
	}
	if _, err := m.Ensure(context.Background(), "inkling", "client:b"); err != nil {
		t.Fatalf("by name: %v", err)
	}
	if _, err := m.Down(context.Background(), "inkling"); err != nil {
		t.Fatal(err)
	}
	if why := m.OrderWait(r); why != "" {
		t.Fatalf("after a down: %q", why)
	}
}
