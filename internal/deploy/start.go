package deploy

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"path/filepath"
	"strings"
	"time"

	"github.com/vestahq/vesta/internal/config"
	"github.com/vestahq/vesta/internal/cookbook"
	"github.com/vestahq/vesta/internal/executor"
	"github.com/vestahq/vesta/internal/fit"
	"github.com/vestahq/vesta/internal/telemetry"
)

// start resolves name, renders it, checks this Host's room for it unless force, stops the other live Deployments,
// and starts this one's engine. It returns the run in Starting state. Nothing is stopped until the render, the room
// check and the log dir succeed, so a failed switch leaves the running Deployment alone. ctx bounds the start until it
// stops something, so a client that goes away changes nothing; from then on the start goes through without it (see
// startOp.commit). Callers hold opMu.
func (m *Manager) start(ctx context.Context, name string, cause Cause, opts StartOpts) (*run, error) {
	cat := m.cat.Current()
	rec, err := cat.Resolve(name, m.host.Cards)
	if err != nil {
		return nil, err
	}
	key := rec.Short()

	if opts.Order {
		if err := m.orderRefusal(key, rec); err != nil {
			return nil, err
		}
	}
	if cur, err := m.admit(ctx, key, rec, opts.Force); cur != nil || err != nil {
		return cur, err
	}
	ps := m.beginStart(ctx, key)
	defer ps.end()

	spec, url, v, err := m.preflight(ctx, cat, rec, opts)
	if err != nil {
		return nil, err
	}
	plan, err := m.planShare(cat, rec, v, opts.Force)
	if err != nil {
		return nil, err
	}
	displaced := ""
	if opts.Order {
		if displaced, err = m.clearForOrder(ps.ctx, cat, rec, plan.keep); err != nil {
			return nil, err
		}
	}
	if err := m.drainOthers(ps, plan.keep); err != nil {
		return nil, err
	}
	spec.NeedMiB = plan.need
	return m.launchEngine(ps.ctx, rec, url, spec, cause, displaced)
}

// admit answers a start before anything is prepared: ErrHeld while a hold is on, the run already routable for key
// (and no error), a refusal while the card is kept for a unit (ErrKept, forced or not), or a refusal of a card that
// cannot take the engine. It returns nil, nil when the start goes on.
func (m *Manager) admit(ctx context.Context, key string, rec cookbook.Recipe, force bool) (*run, error) {
	m.mu.Lock()
	if m.release != nil {
		m.mu.Unlock()
		return nil, ErrHeld
	}
	if cur := m.runs[key]; cur != nil && cur.routable() {
		m.wanted = key
		m.mu.Unlock()
		return cur, nil
	}
	m.mu.Unlock()
	if keeps := m.Kept(); len(keeps) > 0 {
		return nil, keptError{key: key, keeps: keeps}
	}
	// An engine that ran out of GPU memory is not started again until the card has room; force tries anyway.
	if err := m.oomRefusal(ctx, key, rec.ID, force); err != nil {
		return nil, err
	}
	// A lost card, or a driver that does not work, is refused before anything else: no engine can get a card, and berth
	// would only wait until the request's context ends. Not forced either: a reboot is the way back.
	if m.gpuUnusable != nil {
		if why := m.gpuUnusable(); why != "" {
			return nil, m.refuse(key, rec.ID, CauseGPUUnusable, gpuUnusableError{key: key, why: why})
		}
	}
	if m.gpuLost != nil {
		if lost := m.gpuLost(); len(lost) > 0 {
			return nil, m.refuse(key, rec.ID, CauseGPULost, gpuLostError{key: key, ids: lost})
		}
	}
	return nil, nil
}

// startOp is a start of key between beginStart and end.
type startOp struct {
	m   *Manager
	key string
	// ctx ends with the client's context until commit, and by a Down or Free of key at any time.
	ctx       context.Context
	cancel    context.CancelCauseFunc
	client    context.Context
	unfollow  func() bool // stops ctx from ending with client; false when client ended first
	committed bool
	undo      []func() bool
}

// beginStart registers the cancel of a start of key that ctx's client asked for. Down and Free cancel it through
// cancelStart while it is pending. The cancel is registered before the stops of drainOthers, which can wait on an
// engine stop. A Down or Free waiting for opMu cancels the start at once. The caller ends it with end.
func (m *Manager) beginStart(ctx context.Context, key string) *startOp {
	m.mu.Lock()
	defer m.mu.Unlock()
	startCtx, cancel := context.WithCancelCause(context.WithoutCancel(ctx))
	ps := &startOp{m: m, key: key, ctx: startCtx, cancel: cancel, client: ctx}
	ps.unfollow = context.AfterFunc(ctx, func() { cancel(context.Cause(ctx)) })
	m.cancelStart = cancel
	m.startKey = key
	if m.halting[""] > 0 || m.halting[key] > 0 {
		// A Down or Free already cancelled the start that was pending and waits for opMu: this one is cancelled too.
		cancel(errCancelledByDown)
	}
	return ps
}

// commit is called before the start stops the first Deployment. It returns why the start must not go on when the client
// already left: nothing was stopped. Otherwise the start goes through even if the client leaves, or the card would be left
// empty: a client that gives up sooner than an engine loads asks again, and finds this one loading. Without the
// client, the wait for the card is bounded by timing.grantWait, since it holds opMu; the end of serve ends it too.
func (p *startOp) commit() error {
	if p.committed {
		return nil
	}
	if !p.unfollow() {
		<-p.ctx.Done()
		return context.Cause(p.ctx)
	}
	p.committed = true
	base := p.m.holdBase()
	p.undo = append(p.undo,
		context.AfterFunc(base, func() { p.cancel(context.Cause(base)) }),
		context.AfterFunc(p.client, func() {
			select {
			case <-p.ctx.Done():
			case <-time.After(p.m.timing.grantWait):
				p.cancel(context.Cause(p.client))
			}
		}))
	return nil
}

// end cancels the start's context and clears its registration.
func (p *startOp) end() {
	p.unfollow()
	for _, undo := range p.undo {
		undo()
	}
	p.cancel(nil)
	p.m.mu.Lock()
	defer p.m.mu.Unlock()
	p.m.cancelStart = nil
	p.m.startKey = ""
}

// preflight settles what could hold the card unseen, then checks that rec is installed, renders it and checks this
// Host's room and log dir. It returns the spec (with its log path) and the engine's URL. Nothing running is stopped
// until it succeeds, so a refused switch leaves the running Deployment alone.
func (m *Manager) preflight(ctx context.Context, cat *cookbook.Catalog, rec cookbook.Recipe, opts StartOpts) (executor.Spec, string, fit.Verdict, error) {
	key, force := rec.Short(), opts.Force
	if err := m.checkImage(cat, rec, opts); err != nil {
		return executor.Spec{}, "", fit.Verdict{}, m.refuse(key, rec.ID, "image", err)
	}
	if err := m.retryStuck(ctx); err != nil {
		return executor.Spec{}, "", fit.Verdict{}, err
	}
	// An engine vesta left without a run (see Reconcile) holds the card, and its container's name, unseen: it is stopped
	// before the card is judged, on a sample taken after it went, and before the new engine starts.
	if n, err := m.reconcileLocked(ctx); err != nil {
		slog.Warn("reconcile before a start", "deployment", key, "err", err)
	} else if n > 0 {
		m.awaitSample(ctx, time.Now())
	}
	// A recipe whose weights or Nix engine are not installed (vesta install) is refused first, forced or not: there is
	// nothing to run. A launch that does not render is left to the render to refuse.
	v, err := m.fit(m.host, cat, m.st, rec)
	if err != nil && !errors.Is(err, fit.ErrNoLaunch) {
		return executor.Spec{}, "", fit.Verdict{}, err
	}
	if why := v.Installed(); err == nil && why != nil {
		return executor.Spec{}, "", fit.Verdict{}, m.refuse(key, rec.ID, "install", notInstalledError{key: key, host: m.host.Name,
			name: rec.Short(), err: why})
	}
	// Members of a Group that stay loaded together each need a host port of their own (Catalog.Slot).
	h := m.host
	if slot := cat.Slot(rec.ID); slot > 0 {
		h.ContainerPort = h.HostPort() + slot
	}
	spec, url, err := m.render(h, cat, rec)
	if err != nil {
		return executor.Spec{}, "", fit.Verdict{}, m.refuse(key, rec.ID, "render", err)
	}
	// A card that other processes contest first loses the units host.json lets yield, then is judged again on a sample
	// taken after they went. Forced or not: a forced start that has the card sooner is the better try.
	var yielded []string
	if v.Card != "" && !v.CardUnread && len(m.host.Yield) > 0 {
		if yielded = m.yieldCard(ctx, key); len(yielded) > 0 {
			v, err = m.fit(m.host, cat, m.st, rec)
			if err != nil && !errors.Is(err, fit.ErrNoLaunch) {
				return executor.Spec{}, "", fit.Verdict{}, err
			}
		}
	}
	// Like a render failure, a Host short of RAM, disk or free card memory refuses before anything running is stopped.
	if !force && v.Room != "" {
		return executor.Spec{}, "", fit.Verdict{}, m.refuse(key, rec.ID, "room", noRoomError{key: key, why: v.Room})
	}
	if !force && v.CardUnread {
		return executor.Spec{}, "", fit.Verdict{}, m.refuse(key, rec.ID, "card", noGPUSampleError{key: key})
	}
	if !force && v.Card != "" {
		why := v.Card
		if len(yielded) > 0 {
			why += " (stopped " + strings.Join(yielded, ", ") + ", which was not enough)"
		}
		return executor.Spec{}, "", fit.Verdict{}, m.refuse(key, rec.ID, "card", NewCardContested(key, why))
	}
	if err := m.ensureLogDir(); err != nil {
		return executor.Spec{}, "", fit.Verdict{}, m.refuse(key, rec.ID, "logdir", fmt.Errorf("create log dir: %w", err))
	}
	spec.Log = filepath.Join(m.logDir, key+".log")
	// Before the run takes its log offset (newRun), or reap would read from past the end of the rotated file.
	if err := rotateLog(spec.Log); err != nil {
		return executor.Spec{}, "", fit.Verdict{}, m.refuse(key, rec.ID, "logdir", err)
	}
	return spec, url, v, nil
}

// drainOthers stops every other live Deployment, except those in keep (the members of the Group of ps's Deployment that
// stay loaded, see planShare), so its engine gets the card: each waits for its requests to end (awaitIdle on ps.ctx),
// and one whose engine exited meanwhile is failed instead of stopped. The first stop commits ps, and a stop ends with
// serve, not with the client; a Down that cancelled ps ends the start with errCancelledByDown.
func (m *Manager) drainOthers(ps *startOp, keep map[string]bool) error {
	key := ps.key
	m.mu.Lock()
	others := m.liveRunsLocked("")
	m.mu.Unlock()
	for _, o := range others {
		if keep[o.name] {
			continue
		}
		idle, err := m.awaitIdle(ps.ctx, o, m.timing.switchWait)
		if err != nil {
			return cancelledStart(key, err)
		}
		if !idle {
			slog.Warn("switch stops a deployment still in use", "deployment", o.name, "waited", m.timing.switchWait)
		}
		m.mu.Lock()
		why, tail, exited := o.exit()
		m.mu.Unlock()
		if exited {
			// The engine exited during the drain grace, so its exit is the outcome rather than a switch.
			m.fail(o, why, tail)
			continue
		}
		if err := ps.commit(); err != nil {
			return cancelledStart(key, err)
		}
		if err := m.stop(m.holdBase(), o, CauseSwitch); err != nil {
			return err
		}
	}
	if context.Cause(ps.ctx) == errCancelledByDown {
		return fmt.Errorf("start %s %w: %w", key, errCancelledByDown, context.Canceled)
	}
	return nil
}

// cancelledStart is the error of a start of key whose wait ended with err: a Down that cancelled it is named, anything
// else is err.
func cancelledStart(key string, err error) error {
	if err == errCancelledByDown {
		return fmt.Errorf("start %s %w: %w", key, errCancelledByDown, context.Canceled)
	}
	return err
}

// launchEngine registers the run for rec in Starting state, starts its engine and returns the run. startCtx bounds
// only the wait for the card grant (see executor.Start), so cancelling it once Start returns leaves the engine
// running. displaced is the recipe to start again if the run fails (see clearForOrder), "" for none.
func (m *Manager) launchEngine(startCtx context.Context, rec cookbook.Recipe, url string, spec executor.Spec, cause Cause, displaced string) (*run, error) {
	key := rec.Short()
	r := newRun(key, rec.ID, m.alias(rec.ID), url, spec.Log, cause)
	r.probeAs = spec.Ready
	r.status.Key = spec.APIKey
	r.need = spec.NeedMiB
	r.displaced = displaced
	m.mu.Lock()
	m.wanted = key
	m.tookCardLocked(key)
	if prev := m.runs[key]; prev != nil {
		if prev.lease != "" {
			// Events about the start r replaces may still arrive under the same name.
			m.stale[prev.lease] = true
		}
		m.rememberSpanLocked(prev)
	}
	m.runs[key] = r
	m.mu.Unlock()
	m.emit(r, telemetry.KindRequested, cause, "")

	proc, err := m.ex.Start(startCtx, spec)
	startCause := context.Cause(startCtx)
	if err != nil {
		if startCause == errCancelledByDown {
			m.mu.Lock()
			r.beginStop(CauseCLI)
			m.mu.Unlock()
			m.markStopped(r)
			return nil, fmt.Errorf("start %s %w: %w", key, errCancelledByDown, context.Canceled)
		}
		r.gaveUp = startCause != nil
		m.fail(r, CauseStart, err.Error())
		return nil, fmt.Errorf("start %s: %w", key, err)
	}
	m.mu.Lock()
	r.granted(proc.PID(), proc.ID())
	m.mu.Unlock()

	go m.reap(r, proc)
	go m.probe(r)
	return r, nil
}

// checkImage refuses a Registry recipe whose container image is not in images.allow, unless the start allows it. The
// Cookbook's own recipes, and those of a Registry the Host marks as its own, are the owner's and pass. A launch that does not render or runs no container is left to the render.
func (m *Manager) checkImage(cat *cookbook.Catalog, rec cookbook.Recipe, opts StartOpts) error {
	if opts.AllowImage || !m.host.Foreign(rec.Source) {
		return nil
	}
	l, err := cat.Launch(rec)
	if err != nil || l.Kind == "host" || l.Image == "" {
		return nil
	}
	if config.ImageAllowed(l.Image, m.host.ImageAllow()) {
		return nil
	}
	return imageRefusedError{key: rec.Short(), image: l.ImageRef()}
}
