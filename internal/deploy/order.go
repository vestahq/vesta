package deploy

import (
	"context"
	"errors"
	"log/slog"
	"strings"
	"time"

	"github.com/vestahq/vesta/internal/cookbook"
	"github.com/vestahq/vesta/internal/duration"
	"github.com/vestahq/vesta/internal/fit"
)

// A Pool with the order Strategy (ADR 0027) asks for its first member even when a later one holds the card, so without
// a limit two Clients, or an engine that never gets Ready, would switch the card at every request. The limits live here,
// on the Host whose card it is, since several Hosts of the Fleet may ask. For a start by order of one Deployment:
//   - unless it is loaded, it goes ahead only timing.orderEvery (10 min) after its own last start, whoever asked for that
//     one, and whether another Deployment holds the card or none does;
//   - the card must have room for it on a steady reading (fit.Unsteady), not only on the best sample of the last seconds;
//   - after a failed start, a crash, or a card the executor took back with no claim, it waits orderEvery, doubled at each failure in a row up to orderFailMax (2 h);
//   - it waits orderDrain (1 min, or switch_wait when shorter) for the requests on the Deployment it replaces. When they
//     do not end it stops nothing, and waits orderEvery before it tries again;
//   - when its run fails, the Deployment it replaced is started again.
//
// The memory is this process's: a restart, or a Down of the Deployment, forgets it.

// orderMark is what limits the next start by order of one Deployment.
type orderMark struct {
	took   time.Time     // when its last start took the card
	until  time.Time     // no start by order before this: its last one failed, or gave up waiting
	why    string        // what until is for
	failed time.Time     // its last failure
	wait   time.Duration // how long that failure made it wait
}

// orderError is a start by order refused with the card left as it was; it wraps ErrNoRoom, so the Pool moves on.
type orderError struct{ key, why string }

func (e orderError) Error() string { return "start " + e.key + ": " + e.why }
func (e orderError) Unwrap() error { return ErrNoRoom }

// OrderWait says why a Pool's order may not start r on this Host now, "" when it may: vesta free or a Keep holds the
// card, a claim has it, r's engine ran out of GPU memory and the card has no more room since, or one of the limits above.
// It is for an r that is not loaded; a card r's Fit already refuses is the Fit's to say. It starts nothing.
func (m *Manager) OrderWait(r cookbook.Recipe) string {
	key := r.Short()
	now := m.now()
	m.mu.Lock()
	held, claims := m.release != nil, strings.Join(m.claims, ", ")
	mark := m.order[key]
	oom, ranOut := m.oom[key]
	m.mu.Unlock()
	switch {
	case held:
		return "vesta free holds this Host's card"
	case claims != "":
		return "a claim (" + claims + ") has this Host's card"
	}
	if keeps := m.Kept(); len(keeps) > 0 {
		return keptError{key: key, keeps: keeps}.reason()
	}
	again := func(t time.Time) string {
		return "; its Pool's order asks for it again after " + t.Local().Format("15:04")
	}
	switch next := mark.took.Add(m.timing.orderEvery); {
	case now.Before(mark.until):
		return mark.why + again(mark.until)
	case !mark.took.IsZero() && now.Before(next):
		return "it last took the card at " + mark.took.Local().Format("15:04") + again(next)
	case ranOut && !m.oomCleared(oom):
		return oomRefusedError{key: key, mark: oom}.reason()
	}
	cat := m.cat.Current()
	v, err := m.fit(m.host, cat, m.st, r)
	if err != nil || v.Card != "" {
		return ""
	}
	return m.unsteady(m.host, cat, m.st, v)
}

// orderRefusal refuses the start by order of key while OrderWait gives a reason. The Deployment that is already
// loaded, or loading, is never refused. Callers hold opMu.
func (m *Manager) orderRefusal(key string, rec cookbook.Recipe) error {
	m.mu.Lock()
	cur := m.runs[key]
	loaded := cur != nil && cur.routable()
	m.mu.Unlock()
	if loaded {
		return nil
	}
	if why := m.OrderWait(rec); why != "" {
		return orderError{key: key, why: why}
	}
	return nil
}

// clearForOrder waits, before a start by order of rec stops anything, until no request uses the Deployments it will stop
// (all the live ones but those in keep), for at most orderDrain in all. When one is still in use it refuses the start and
// the card stays as it was. After a wait the card is judged again, since other processes may have taken it meanwhile. It
// returns the recipe to start again if rec's run fails: the Deployment that answers now. Callers hold opMu, so no request
// can take one of the Deployments again between this and their stop.
func (m *Manager) clearForOrder(ctx context.Context, cat *cookbook.Catalog, rec cookbook.Recipe, keep map[string]bool) (displaced string, err error) {
	key := rec.Short()
	if a, ok := m.Active(); ok && !keep[a.Name] {
		displaced = a.Recipe
	}
	m.mu.Lock()
	others := m.liveRunsLocked("")
	m.mu.Unlock()
	from := time.Now()
	waited := false
	for _, o := range others {
		if keep[o.name] {
			continue
		}
		m.mu.Lock()
		waited = waited || o.users > 0
		m.mu.Unlock()
		idle, err := m.awaitIdle(ctx, o, m.timing.orderDrain-time.Since(from))
		if err != nil {
			return "", cancelledStart(key, err)
		}
		if !idle {
			why := o.name + " was still answering requests after " + duration.Short(m.timing.orderDrain)
			m.mu.Lock()
			mark := m.order[key]
			mark.until, mark.why = m.now().Add(m.timing.orderEvery), why
			m.order[key] = mark
			m.mu.Unlock()
			return "", orderError{key: key, why: why}
		}
	}
	if !waited {
		return displaced, nil
	}
	v, err := m.fit(m.host, cat, m.st, rec)
	if err != nil && !errors.Is(err, fit.ErrNoLaunch) {
		return "", err
	}
	if v.Room != "" {
		return "", noRoomError{key: key, why: v.Room}
	}
	if v.Card != "" {
		return "", NewCardContested(key, v.Card)
	}
	if err == nil {
		if why := m.unsteady(m.host, cat, m.st, v); why != "" {
			return "", orderError{key: key, why: why}
		}
	}
	return displaced, nil
}

// tookCardLocked records that a start of key takes the card now. Callers hold mu.
func (m *Manager) tookCardLocked(key string) {
	mark := m.order[key]
	mark.took = m.now()
	m.order[key] = mark
}

// noteOrderFailure makes the next start by order of r's Deployment wait, longer when it failed not long ago too, and
// starts again the Deployment r replaced, if a Pool's order started r. A start that ended waiting for the card
// after its Client left is no failure of the engine: tookCardLocked already limits the next.
func (m *Manager) noteOrderFailure(r *run) {
	m.mu.Lock()
	if !r.gaveUp {
		now := m.now()
		mark := m.order[r.name]
		wait := m.timing.orderEvery
		if !mark.failed.IsZero() && now.Sub(mark.failed) < 2*mark.wait {
			wait = min(2*mark.wait, m.timing.orderFailMax)
		}
		mark.failed, mark.wait, mark.until = now, wait, now.Add(wait)
		why := r.status.Cause
		if r.exited {
			why = r.exitWhy
		}
		mark.why = "it failed at " + now.Local().Format("15:04")
		if why != CauseBerth { // which only says that the executor told first
			mark.why += " (" + string(why) + ")"
		}
		m.order[r.name] = mark
	}
	displaced := r.displaced
	m.mu.Unlock()
	if displaced != "" {
		go m.restore(displaced)
	}
}

// restore starts recipe again after the Deployment that took its card by a Pool's order failed, unless something else is
// live by then, the cards are held or a claim has them. Forced past the room check, as resume is: it was running.
func (m *Manager) restore(recipe string) {
	m.opMu.Lock()
	defer m.opMu.Unlock()
	m.mu.Lock()
	leave := len(m.liveRunsLocked("")) > 0 || m.release != nil || len(m.claims) > 0
	m.mu.Unlock()
	if leave {
		return
	}
	if _, err := m.start(m.holdBase(), recipe, CauseRestore, StartOpts{Force: true, AllowImage: true}); err != nil {
		slog.Error("start again the deployment a Pool's order replaced", "recipe", recipe, "err", err)
	}
}
