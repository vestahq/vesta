package deploy

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"slices"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/vestahq/vesta/internal/config"
	"github.com/vestahq/vesta/internal/cookbook"
	"github.com/vestahq/vesta/internal/executor"
	"github.com/vestahq/vesta/internal/telemetry"
)

// exitErr is a process exit error that carries a code, like *exec.ExitError.
type exitErr int

func (e exitErr) Error() string { return "exit status" }
func (e exitErr) ExitCode() int { return int(e) }

type fakeProc struct {
	pid  int
	done chan struct{}
	once sync.Once
	err  error
}

func (p *fakeProc) PID() int { return p.pid }

// ID is the lease the fake grants this start: unique per start, as Berth's lease IDs are.
func (p *fakeProc) ID() string { return fmt.Sprintf("lease-%d", p.pid) }

func (p *fakeProc) Wait() error {
	<-p.done
	return p.err
}

// exit ends the process with err. Calling it again is harmless.
func (p *fakeProc) exit(err error) {
	p.once.Do(func() {
		p.err = err
		close(p.done)
	})
}

type fakeExec struct {
	mu       sync.Mutex
	starts   []executor.Spec
	procs    map[string]*fakeProc
	stops    []string
	holds    int
	usage    map[string]uint64
	unleased []string // Unleased's answer
	startErr error
	events   chan executor.Event

	// eventsErr, when set, decides whether the nth Events call (1-based) fails; eventCalls counts the calls.
	eventsErr  func(call int) error
	eventCalls int

	// startGate, when set, holds Start until the gate opens or its ctx ends, like a queued grant.
	// startEntered reports that a Start is waiting on the gate.
	startGate    chan struct{}
	startEntered chan struct{}

	// stopErr makes Stop fail without ending the process. stopGate, when set, holds Stop after it
	// has recorded the call and before it acts.
	stopErr  error
	stopErrs map[string]error // per-name stop failures; a name here fails with its error instead of stopErr
	stopGate chan struct{}
	overlaps int // starts of a name whose previous process had not exited

	// holdGate, when set, holds Hold until the gate opens or its ctx ends; holdReturns counts the Hold calls that
	// returned, either way.
	holdGate    chan struct{}
	holdReturns int
	// holdFails makes the next that many Hold calls fail, as when Berth is not listening yet; holdCalls counts every
	// Hold call. holdLost has, per granted hold, the channel HoldWithLoss returned: closing one ends that hold the way
	// a Berth restart does.
	holdFails int
	holdCalls int
	holdLost  []chan struct{}
}

func newFakeExec() *fakeExec {
	return &fakeExec{
		procs:  map[string]*fakeProc{},
		usage:  map[string]uint64{},
		events: make(chan executor.Event, 16),
	}
}

func (f *fakeExec) Start(ctx context.Context, s executor.Spec) (executor.Proc, error) {
	if f.startGate != nil {
		select {
		case f.startEntered <- struct{}{}:
		default:
		}
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-f.startGate:
		}
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.startErr != nil {
		return nil, f.startErr
	}
	if prev := f.procs[s.Name]; prev != nil {
		select {
		case <-prev.done:
		default:
			f.overlaps++
		}
	}
	f.starts = append(f.starts, s)
	p := &fakeProc{pid: 100 + len(f.starts), done: make(chan struct{})}
	f.procs[s.Name] = p
	return p, nil
}

// Stop ends the named process with a clean exit, like Berth's stop op. When ctx ends while it is held on stopGate, the
// process ends all the same and Stop returns ctx's error, as Berth's does once it has asked for the stop.
func (f *fakeExec) Stop(ctx context.Context, name string) error {
	f.mu.Lock()
	f.stops = append(f.stops, name)
	gate, serr := f.stopGate, f.stopErr
	if e, ok := f.stopErrs[name]; ok {
		serr = e
	}
	f.mu.Unlock()

	if gate != nil {
		select {
		case <-gate:
		case <-ctx.Done():
			serr = ctx.Err()
			f.mu.Lock()
			if p := f.procs[name]; p != nil {
				p.exit(nil)
			}
			f.mu.Unlock()
		}
	}
	if serr != nil {
		return serr
	}

	f.mu.Lock()
	defer f.mu.Unlock()
	if p := f.procs[name]; p != nil {
		p.exit(nil)
	}
	return nil
}

func (f *fakeExec) Hold(ctx context.Context, reason string) (func() error, error) {
	rel, _, err := f.HoldWithLoss(ctx, reason)
	return rel, err
}

func (f *fakeExec) HoldWithLoss(ctx context.Context, _ string) (func() error, <-chan struct{}, error) {
	f.mu.Lock()
	f.holdCalls++
	if f.holdFails > 0 {
		f.holdFails--
		f.mu.Unlock()
		return nil, nil, errors.New("berth is not listening")
	}
	f.mu.Unlock()
	if f.holdGate != nil {
		select {
		case <-ctx.Done():
			f.mu.Lock()
			f.holdReturns++
			f.mu.Unlock()
			return nil, nil, ctx.Err()
		case <-f.holdGate:
		}
	}
	lost := make(chan struct{})
	f.mu.Lock()
	f.holds++
	f.holdReturns++
	f.holdLost = append(f.holdLost, lost)
	f.mu.Unlock()
	var once sync.Once
	return func() error {
		once.Do(func() {
			f.mu.Lock()
			f.holds--
			f.mu.Unlock()
		})
		return nil
	}, lost, nil
}

// loseHold ends the nth granted hold (0-based) as a Berth restart does: its channel closes, the lease stays counted
// until the caller's release.
func (f *fakeExec) loseHold(n int) {
	f.mu.Lock()
	defer f.mu.Unlock()
	close(f.holdLost[n])
}

func (f *fakeExec) holdCallCount() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.holdCalls
}

func (f *fakeExec) Usage(_ context.Context) (map[string]uint64, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	out := make(map[string]uint64, len(f.usage))
	for k, v := range f.usage {
		out[k] = v
	}
	return out, nil
}

func (f *fakeExec) Unleased(_ context.Context) ([]string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return slices.Clone(f.unleased), nil
}

// Events fails the call numbered by eventsErr (1-based) when that returns an error; otherwise it returns the events channel.
func (f *fakeExec) Events(_ context.Context) (<-chan executor.Event, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.eventCalls++
	if f.eventsErr != nil {
		if err := f.eventsErr(f.eventCalls); err != nil {
			return nil, err
		}
	}
	return f.events, nil
}

func (f *fakeExec) eventCount() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.eventCalls
}

func (f *fakeExec) startCount() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return len(f.starts)
}

func (f *fakeExec) stopCount() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return len(f.stops)
}

func (f *fakeExec) holdCount() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.holds
}

func (f *fakeExec) overlapCount() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.overlaps
}

func (f *fakeExec) holdReturnCount() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.holdReturns
}

func (f *fakeExec) proc(name string) *fakeProc {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.procs[name]
}

// testCatalog has two recipes on one card, each with an alias.
func testCatalog() *cookbook.Catalog {
	const card = "rtx-5090-32gb"
	return &cookbook.Catalog{
		Recipes: []cookbook.Recipe{
			{ID: card + "/inkling-2-mini-3d-coder.llama.cpp.64k", Card: card},
			{ID: card + "/inkling-2-mini.basalt.256k", Card: card},
		},
		Aliases: map[string]string{
			"coder-3d": card + "/inkling-2-mini-3d-coder.llama.cpp.64k",
			"inkling":  card + "/inkling-2-mini.basalt.256k",
		},
	}
}

func testHost() config.Host {
	return config.Host{Name: "test", Cards: []string{"rtx-5090-32gb"}}
}

// newEngine serves GET /v1/models. The first notReady calls answer 503; after that it reports id loaded.
func newEngine(t *testing.T, id string, notReady int32) *httptest.Server {
	t.Helper()
	var calls atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/models" {
			http.NotFound(w, r)
			return
		}
		if calls.Add(1) <= notReady {
			http.Error(w, `{"error":"loading"}`, http.StatusServiceUnavailable)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"data": []map[string]any{{"id": id, "status": map[string]string{"value": "loaded"}}},
		})
	}))
	t.Cleanup(srv.Close)
	return srv
}

// newToggleEngine serves GET /v1/models for id. It answers 503 until the returned flag is set.
func newToggleEngine(t *testing.T, id string) (*httptest.Server, *atomic.Bool) {
	t.Helper()
	var ready atomic.Bool
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/models" {
			http.NotFound(w, r)
			return
		}
		if !ready.Load() {
			http.Error(w, `{"error":"loading"}`, http.StatusServiceUnavailable)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"data": []map[string]any{{"id": id, "status": map[string]string{"value": "loaded"}}},
		})
	}))
	t.Cleanup(srv.Close)
	return srv, &ready
}

// setReadiness sets m's readiness poll interval and timeout, and a short drain grace and sample wait. Call it before m
// is used.
func setReadiness(m *Manager, every, timeout time.Duration) {
	m.timing.pollEvery, m.timing.readyTimeout, m.timing.drainGrace = every, timeout, 20*time.Millisecond
	m.timing.sampleWait = 20 * time.Millisecond
}

// newTestManager builds a Manager over fakeExec with an injected render, a temp log dir, a temp
// telemetry store, and a fast readiness poll. Every engine URL is engineURL.
func newTestManager(t *testing.T, ex *fakeExec, engineURL string) (*Manager, string) {
	t.Helper()
	dbPath := filepath.Join(t.TempDir(), "telemetry.db")
	st, err := telemetry.Open(dbPath)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })
	m := New(testHost(), cookbook.NewLive(testCatalog()), ex, st)
	m.logDir = t.TempDir()
	m.render = func(_ config.Host, _ *cookbook.Catalog, r cookbook.Recipe) (executor.Spec, string, error) {
		return executor.Spec{Name: r.Short(), Argv: []string{"engine", r.Short()}}, engineURL, nil
	}
	setReadiness(m, 5*time.Millisecond, 2*time.Second)
	return m, dbPath
}

// waitFor polls cond for up to two seconds.
func waitFor(t *testing.T, what string, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		if cond() {
			return
		}
		time.Sleep(time.Millisecond)
	}
	t.Fatalf("timed out waiting for %s", what)
}

// statusOf returns the status of the named Deployment, or the zero Status if there is none.
func (m *Manager) statusOf(name string) Status {
	m.mu.Lock()
	defer m.mu.Unlock()
	if r := m.runs[name]; r != nil {
		return r.status
	}
	return Status{}
}
