package deploy

import (
	"context"
	"errors"
	"log/slog"
	"slices"
	"time"

	"github.com/vestahq/vesta/internal/executor"
	"github.com/vestahq/vesta/internal/telemetry"
)

// Watch consumes the executor's events until ctx ends. It subscribes first, retrying with backoff while the executor is
// not reachable, then runs Reconcile once, so orphans left by an earlier vesta are stopped as soon as the executor can say
// what runs, and again on each stray the executor reports. It drains the live Deployment when the executor takes its
// card for a claim and resumes the wanted
// Deployment after the last active claim ends. It returns ctx.Err() on cancel. The executor's channel closes only when
// ctx ends, so a closed channel with ctx alive is an error.
func (m *Manager) Watch(ctx context.Context) error {
	events, err := m.subscribe(ctx)
	if err != nil {
		return err
	}
	if err := m.Reconcile(ctx); err != nil && ctx.Err() == nil {
		slog.Warn("reconcile deployments", "err", err)
	}
	for {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case ev, ok := <-events:
			if !ok {
				if ctx.Err() != nil {
					return ctx.Err()
				}
				return errors.New("executor event stream closed")
			}
			m.handle(ctx, ev)
		}
	}
}

// subscribe opens the executor's event stream, retrying a failed subscribe with backoff until it succeeds or ctx ends.
// Each distinct error is logged once, so an executor that stays down does not flood the log.
func (m *Manager) subscribe(ctx context.Context) (<-chan executor.Event, error) {
	backoff := m.timing.backoffMin
	var last string
	for {
		events, err := m.ex.Events(ctx)
		if err == nil {
			slog.Info("subscribed to executor events")
			return events, nil
		}
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		if msg := err.Error(); msg != last {
			slog.Warn("subscribe to executor events; retrying", "err", err, "backoff", backoff)
			last = msg
		}
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-time.After(backoff):
		}
		backoff = min(2*backoff, m.timing.backoffMax)
	}
}

// handle applies one executor event.
func (m *Manager) handle(ctx context.Context, ev executor.Event) {
	switch ev.Kind {
	case executor.EvClaimStarted:
		m.recordClaim(telemetry.KindClaimStarted, ev.Name)
		m.mu.Lock()
		// A rule that starts again becomes the most recent claim.
		m.claims = append(slices.DeleteFunc(m.claims, func(c string) bool { return c == ev.Name }), ev.Name)
		// A live engine whose process exited before this event was drained by the claim, not failed: reap waits
		// for the drain event, and this is it.
		var exited []*run
		for _, r := range m.runs {
			if r.exitedOnItsOwn() {
				exited = append(exited, r)
			}
		}
		m.mu.Unlock()
		for _, r := range exited {
			m.drain(r)
		}
	case executor.EvClaimEnded:
		m.recordClaim(telemetry.KindClaimEnded, ev.Name)
		m.mu.Lock()
		i := slices.Index(m.claims, ev.Name)
		if i < 0 {
			m.mu.Unlock()
			return
		}
		m.claims = slices.Delete(m.claims, i, i+1)
		again := len(m.claims) == 0 && m.wanted != "" && m.release == nil
		m.mu.Unlock()
		if again {
			go m.resume(ctx)
		}
	case executor.EvDraining, executor.EvFreed:
		m.mu.Lock()
		r := m.runs[ev.Name]
		if r != nil && !r.about(ev.ID, m.stale) {
			// A late event about an earlier start under this name: the current run's engine still runs.
			r = nil
		}
		m.mu.Unlock()
		if r != nil {
			m.drain(r)
		}
	case executor.EvReattached:
		// berthd restarted and the engine now holds its card under a new lease: later events carry the new ID, which
		// run.about would take for an earlier start's.
		m.mu.Lock()
		if r := m.runs[ev.Name]; r != nil && r.live() && r.lease != "" && ev.ID != "" && !m.stale[ev.ID] {
			r.lease = ev.ID
		}
		m.mu.Unlock()
	case executor.EvStray:
		slog.Debug("stray holder of card memory", "run", ev.Name, "process", ev.Detail)
		// The stray may be an engine of vesta's own that outlived its run: Reconcile stops it. It waits for opMu, so it
		// runs apart from the event loop.
		go func() {
			if err := m.Reconcile(ctx); err != nil && ctx.Err() == nil {
				slog.Warn("reconcile after a stray", "err", err)
			}
		}()
	}
}

// recordClaim writes a claim event for the rule name. A claim names no Deployment, so the event has none. It is
// written whether or not a Deployment is live.
func (m *Manager) recordClaim(kind, rule string) {
	m.record(telemetry.Event{
		At:    time.Now(),
		Host:  m.host.Name,
		Kind:  kind,
		Cause: string(ClaimCause(rule)),
	})
}

// Claims returns a copy of the active claim rules, oldest first; the last one is the most recent. It is empty, not
// nil, when no claim is active, so it encodes as [].
func (m *Manager) Claims() []string {
	m.mu.Lock()
	defer m.mu.Unlock()
	return append([]string{}, m.claims...)
}

// drain marks r Drained (see run.drain) and records the drain. The cause is claim:<rule> for the most recent active
// claim while any is active, else CauseBerth: the executor took the card back for a reason of its own (the value predates
// the Executor seam and stays, as stored Events carry it). The detail is the log tail of an engine that already exited.
func (m *Manager) drain(r *run) {
	m.mu.Lock()
	cause := CauseBerth
	if n := len(m.claims); n > 0 {
		cause = ClaimCause(m.claims[n-1])
	}
	detail, ok := r.drain(cause)
	if ok && r.exited && r.exitWhy == CauseOOM {
		// The claim explains an out-of-memory exit that reap marked before the claim began.
		delete(m.oom, r.name)
	}
	m.mu.Unlock()
	if ok {
		m.emit(r, telemetry.KindDrained, cause, detail)
		if cause == CauseBerth {
			// No claim took the card: most often the engine ended by itself and the executor said so before reap.
			m.noteOrderFailure(r)
		}
	}
}

// resume re-ensures the wanted Deployment after a claim ends, with cause claim-ended. It takes opMu and checks
// the wanted name under it, so a Down or Free that landed after claim.ended still prevents the resume. A Deployment
// whose engine ran out of memory stays down, since the resume's force skips only the room check: the next request meets
// the OOM mark (oomRefusal). Errors are
// logged; the next request or event retries.
func (m *Manager) resume(ctx context.Context) {
	m.opMu.Lock()
	m.mu.Lock()
	name := m.wanted
	_, marked := m.oom[name]
	still := name != "" && m.release == nil && len(m.claims) == 0 && !marked
	m.mu.Unlock()
	if !still {
		m.opMu.Unlock()
		return
	}
	// The resumed Deployment passed its room check, or was forced, when it was first started.
	r, err := m.start(ctx, name, CauseClaimEnded, StartOpts{Force: true, AllowImage: true})
	m.opMu.Unlock()
	if err != nil {
		slog.Error("resume deployment after claim", "deployment", name, "err", err)
		return
	}
	if _, err := m.await(ctx, r); err != nil {
		slog.Error("resume deployment after claim", "deployment", name, "err", err)
	}
}
