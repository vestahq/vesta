package deploy

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"sync"
	"time"

	"github.com/vestahq/vesta/internal/executor"
	"github.com/vestahq/vesta/internal/telemetry"
)

// Ensure makes name the live Deployment, starting it if needed, and returns once it is Ready. It
// stops any other live Deployment with CauseSwitch. cause is recorded on the requested event.
func (m *Manager) Ensure(ctx context.Context, name string, cause Cause) (Status, error) {
	st, release, err := m.acquire(ctx, name, cause, StartOpts{})
	release()
	return st, err
}

// Force is Ensure without the check that this Host has the RAM and disk the recipe's launch needs (vesta up --force).
func (m *Manager) Force(ctx context.Context, name string, cause Cause) (Status, error) {
	st, release, err := m.acquire(ctx, name, cause, StartOpts{Force: true})
	release()
	return st, err
}

// StartWith is Ensure with opts: Force skips the room check (Force), AllowImage starts a Registry recipe whose image is
// not in images.allow (vesta up --allow-image).
func (m *Manager) StartWith(ctx context.Context, name string, cause Cause, opts StartOpts) (Status, error) {
	st, release, err := m.acquire(ctx, name, cause, opts)
	release()
	return st, err
}

// StartOpts are what a start may skip (the room check, and the refusal of an image outside images.allow), and whether a
// Pool's order asks for it, with another member to answer if it does not go ahead (AcquireInOrder).
type StartOpts struct{ Force, AllowImage, Order bool }

// Acquire is Ensure for a request that then uses the Deployment: until release is called, a switch to another
// Deployment waits instead of stopping this one (see awaitIdle). The hold starts before the wait for Ready, so a
// Deployment still loading for its request is not switched away either. release is never nil, and calling it again
// does nothing; on error it holds nothing.
func (m *Manager) Acquire(ctx context.Context, name string, cause Cause) (st Status, release func(), err error) {
	return m.acquire(ctx, name, cause, StartOpts{})
}

// AcquireInOrder is Acquire for a member of a Pool with the order Strategy that has a later member to fall back to (ADR
// 0027): the start waits less for the requests on the Deployment it replaces and never cuts one off, is refused while
// OrderWait gives a reason, and one that fails puts back the Deployment it replaced. Every refusal that leaves the
// card as it was wraps ErrNoRoom or ErrHeld.
func (m *Manager) AcquireInOrder(ctx context.Context, name string, cause Cause) (st Status, release func(), err error) {
	return m.acquire(ctx, name, cause, StartOpts{Order: true})
}

// acquire is Acquire; opts says what the start skips.
func (m *Manager) acquire(ctx context.Context, name string, cause Cause, opts StartOpts) (st Status, release func(), err error) {
	if r := m.joinWaited(name); r != nil {
		return m.settle(ctx, r)
	}
	m.opMu.Lock()
	if err := ctx.Err(); err != nil {
		m.opMu.Unlock()
		return Status{}, func() {}, err
	}
	r, err := m.start(ctx, name, cause, opts)
	if err == nil {
		m.mu.Lock()
		r.use()
		m.mu.Unlock()
	}
	m.opMu.Unlock()
	if err != nil {
		return Status{}, func() {}, err
	}
	return m.settle(ctx, r)
}

// joinWaited serves a request for the Deployment a switch is waiting on ahead of that switch, which holds opMu: the
// request takes a use of the run and returns it, or returns nil when no switch waits for name's Deployment, or when
// none of the requests it waits for is left: the switch is then about to stop the run. Grouping
// these requests saves the switch back and forth a strict arrival order would cost. It cannot starve the switch:
// awaitIdle ends at its limit however many requests join.
func (m *Manager) joinWaited(name string) *run {
	rec, err := m.cat.Current().Resolve(name, m.host.Cards)
	if err != nil {
		return nil
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	r := m.runs[rec.Short()]
	if r == nil || m.waitKey != r.name || m.release != nil || !r.routable() || r.users == 0 {
		return nil
	}
	r.use()
	m.wanted = r.name
	return r
}

// settle waits for r, which the caller holds a use of, to be Ready and returns the release of that use.
func (m *Manager) settle(ctx context.Context, r *run) (st Status, release func(), err error) {
	release = sync.OnceFunc(func() {
		m.mu.Lock()
		r.unuse()
		m.mu.Unlock()
	})
	st, err = m.await(ctx, r)
	if err != nil {
		release()
		return st, func() {}, err
	}
	return st, release, nil
}

// awaitSample waits until the telemetry store holds a sample of this Host taken at or after t, for at most
// timing.sampleWait: the card's free memory is judged on samples (fit), and one from before t does not show what t
// changed. It pokes the sampler (SetSamplePoke) before each look: an idle sampler would otherwise sample too late, and
// a poke is one sample however many are pending. Without a store it returns at once.
func (m *Manager) awaitSample(ctx context.Context, t time.Time) {
	if m.st == nil {
		return
	}
	deadline := time.NewTimer(m.timing.sampleWait)
	defer deadline.Stop()
	for {
		if m.samplePoke != nil {
			m.samplePoke()
		}
		if _, ok, err := m.st.LatestSample(m.host.Name, t); err != nil || ok {
			return
		}
		select {
		case <-ctx.Done():
			return
		case <-deadline.C:
			return
		case <-time.After(m.timing.pollEvery):
		}
	}
}

// awaitIdle waits, before a switch stops r, until no request uses r (see Acquire), so a switch never cuts off a
// request r is loading for or serving. The caller holds opMu, so requests that arrive meanwhile, for r's Deployment
// too, queue behind the switch: two clients on one card take turns instead of preempting each other's half-started
// engines. A run that is not routable is not waited for. The wait ends early when limit passes, which bounds
// one very long request and is the one case that reports idle false, or when Down names r (it would stop r anyway). It
// returns ctx's cause if ctx ends first.
func (m *Manager) awaitIdle(ctx context.Context, r *run, limit time.Duration) (idle bool, err error) {
	m.mu.Lock()
	unused, busy := r.idle, r.users > 0 && r.routable()
	if !busy {
		m.mu.Unlock()
		return true, nil
	}
	hurry := make(chan struct{})
	m.waitKey, m.hurry = r.name, sync.OnceFunc(func() { close(hurry) })
	m.mu.Unlock()
	defer func() {
		m.mu.Lock()
		m.waitKey, m.hurry = "", nil
		m.mu.Unlock()
	}()
	timer := time.NewTimer(limit)
	defer timer.Stop()
	select {
	case <-unused:
	case <-hurry:
	case <-timer.C:
		return false, nil
	case <-ctx.Done():
		return false, context.Cause(ctx)
	}
	return true, nil
}

// await blocks until r leaves Starting. It returns an error unless r is Ready.
func (m *Manager) await(ctx context.Context, r *run) (Status, error) {
	select {
	case <-r.settled:
	case <-ctx.Done():
		return m.snapshot(r), ctx.Err()
	}
	st := m.snapshot(r)
	if st.State != Ready {
		return st, notReadyError{st}
	}
	return st, nil
}

// fail moves r to Failed (see run.fail) and records it with detail. It reports whether it did.
func (m *Manager) fail(r *run, cause Cause, detail string) bool {
	m.mu.Lock()
	ok := r.fail(cause, detail)
	m.mu.Unlock()
	if ok {
		m.emit(r, telemetry.KindFailed, cause, detail)
		m.noteOrderFailure(r)
	}
	return ok
}

// stop asks the executor to stop r and records Stopped with cause. A run that is not live is left
// alone. If the stop fails while the engine may still run, see run.stopRefused: r is failed or stays
// live and stopping, and reap settles it once the engine exits. Callers hold opMu.
func (m *Manager) stop(ctx context.Context, r *run, cause Cause) error {
	m.mu.Lock()
	ok := r.beginStop(cause)
	m.mu.Unlock()
	if !ok {
		return nil
	}
	if err := m.ex.Stop(ctx, r.name); err != nil {
		m.mu.Lock()
		running, failed := r.stopRefused()
		m.mu.Unlock()
		if failed {
			m.emit(r, telemetry.KindFailed, CauseStop, err.Error())
		}
		if running {
			return fmt.Errorf("stop %s: %w", r.name, err)
		}
		// The engine already exited, so there is nothing left to stop.
	}
	m.markStopped(r)
	return nil
}

// markStopped moves a live r to Stopped with its stop cause and records it.
func (m *Manager) markStopped(r *run) {
	m.mu.Lock()
	cause, ok := r.stopped()
	m.mu.Unlock()
	if ok {
		m.emit(r, telemetry.KindStopped, cause, "")
	}
}

// probe polls the engine until it serves a loaded model, then marks r Ready. After the ready timeout
// it fails r with CauseTimeout and stops the engine.
func (m *Manager) probe(r *run) {
	timeout, every := m.timing.readyTimeout, m.timing.pollEvery
	client := &http.Client{Timeout: 5 * time.Second}
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		m.mu.Lock()
		loading, key := r.loading(), r.status.Key
		m.mu.Unlock()
		if !loading {
			return
		}
		if served, ok := engineServes(client, r.url, key, r.probeAs, deadline); ok {
			m.markReady(r, served)
			return
		}
		time.Sleep(every)
	}
	m.opMu.Lock()
	defer m.opMu.Unlock()
	// Holding opMu keeps a retried Ensure from starting another engine while this one is stopped.
	if m.fail(r, CauseTimeout, fmt.Sprintf("engine not ready after %s", timeout)) {
		m.killEngine(r)
	}
}

// modelServed returns the first served model id once GET base/v1/models returns 200 and the first
// model is loaded. A model with no status field counts as loaded. A key, when not "", is sent as a Bearer token.
func modelServed(c *http.Client, base, key string) (string, bool) {
	req, err := http.NewRequest(http.MethodGet, base+"/v1/models", nil)
	if err != nil {
		return "", false
	}
	if key != "" {
		req.Header.Set("Authorization", "Bearer "+key)
	}
	resp, err := c.Do(req)
	if err != nil {
		return "", false
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return "", false
	}
	var body struct {
		Data []struct {
			ID     string `json:"id"`
			Status *struct {
				Value string `json:"value"`
			} `json:"status"`
		} `json:"data"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&body); err != nil || len(body.Data) == 0 {
		return "", false
	}
	first := body.Data[0]
	if first.Status != nil && first.Status.Value != "loaded" {
		return "", false
	}
	return first.ID, true
}

// engineServes is modelServed for an engine with no ready probe, else readyServed.
func engineServes(c *http.Client, base, key string, ready *executor.Ready, deadline time.Time) (string, bool) {
	if ready == nil {
		return modelServed(c, base, key)
	}
	return readyServed(c, base, key, *ready, deadline)
}

// readyServed is the probe of an engine whose GET /v1/models says too little (executor.Ready): its health path must
// answer 200 and, when it asks for it, one one-token completion must be answered, which an engine that is still
// loading its model queues until the model is there. The completion is sent once per call, and waits until deadline.
func readyServed(c *http.Client, base, key string, ready executor.Ready, deadline time.Time) (string, bool) {
	req, err := http.NewRequest(http.MethodGet, base+ready.Health, nil)
	if err != nil {
		return "", false
	}
	if key != "" {
		req.Header.Set("Authorization", "Bearer "+key)
	}
	resp, err := c.Do(req)
	if err != nil {
		return "", false
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return "", false
	}
	if !ready.Warm {
		return ready.Model, true
	}
	body, err := json.Marshal(map[string]any{"model": ready.Model, "prompt": ".", "max_tokens": 1})
	if err != nil {
		return "", false
	}
	req, err = http.NewRequest(http.MethodPost, base+"/v1/completions", bytes.NewReader(body))
	if err != nil {
		return "", false
	}
	req.Header.Set("Content-Type", "application/json")
	if key != "" {
		req.Header.Set("Authorization", "Bearer "+key)
	}
	warm := &http.Client{Timeout: max(time.Until(deadline), time.Second)}
	resp, err = warm.Do(req)
	if err != nil {
		return "", false
	}
	defer resp.Body.Close()
	_, _ = io.Copy(io.Discard, resp.Body)
	if resp.StatusCode != http.StatusOK {
		return "", false
	}
	return ready.Model, true
}

// markReady moves r from Starting to Ready and records a ready event with VRAM and load time from the grant.
func (m *Manager) markReady(r *run, served string) {
	usage, err := m.ex.Usage(context.Background())
	if err != nil {
		slog.Warn("usage for ready event", "deployment", r.name, "err", err)
	}
	m.mu.Lock()
	load, ok := r.ready(served)
	live := len(m.liveRunsLocked(""))
	m.mu.Unlock()
	if !ok {
		return
	}
	// Beside others the engine's share is not what it needs alone (a unified Host reads it as growth since its start),
	// so a shared card records none, as an unknown reading does.
	vram := usage[r.name]
	if live > 1 {
		vram = 0
	}

	m.record(telemetry.Event{
		At:         time.Now(),
		Host:       m.host.Name,
		Deployment: r.name,
		Recipe:     r.recipe,
		Kind:       telemetry.KindReady,
		VRAM:       vram,
		LoadMS:     load.Milliseconds(),
	})
}

// refuse records that a start of key failed before any run existed. It touches neither m.runs nor
// the engine that may be running, so a failed switch leaves the current Deployment alone.
func (m *Manager) refuse(key, recipe string, cause Cause, err error) error {
	m.emit(&run{name: key, recipe: recipe}, telemetry.KindFailed, cause, err.Error())
	return err
}

// retryStuck stops engines whose stop the executor refused, so no second engine starts while the
// first may still run. Callers hold opMu.
func (m *Manager) retryStuck(ctx context.Context) error {
	m.mu.Lock()
	var stuck []*run
	for _, r := range m.runs {
		if r.isStuck() {
			stuck = append(stuck, r)
		}
	}
	m.mu.Unlock()
	for _, r := range stuck {
		if err := m.ex.Stop(ctx, r.name); err != nil {
			return fmt.Errorf("stop %s: %w", r.name, err)
		}
		m.mu.Lock()
		r.unstick()
		m.mu.Unlock()
	}
	return nil
}
