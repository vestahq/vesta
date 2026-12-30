// Package deploy owns the lifecycle of engine Deployments: start on request, readiness, switch,
// drain on claims, resume, stop, and the hold that vesta free takes on the cards.
package deploy

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/vestahq/vesta/internal/atomicfile"
	"github.com/vestahq/vesta/internal/config"
	"github.com/vestahq/vesta/internal/cookbook"
	"github.com/vestahq/vesta/internal/duration"
	"github.com/vestahq/vesta/internal/executor"
	"github.com/vestahq/vesta/internal/fit"
	"github.com/vestahq/vesta/internal/launch"
	"github.com/vestahq/vesta/internal/telemetry"
	"github.com/vestahq/vesta/internal/yield"
)

// ErrHeld is returned by Ensure while vesta free holds the cards.
var ErrHeld = errors.New("cards are held by vesta free; " + nextFor(heldNext, ""))

// ErrGPULost is wrapped by a start's error when a card of this Host fell off the bus: nothing can load until the Host
// reboots, so a start fails at once (cause CauseGPULost) instead of waiting for a card that never comes back.
var ErrGPULost = errors.New("a GPU of this Host fell off the bus; the Host needs a reboot")

// ErrGPUUnusable is wrapped by a start's error when no card of this Host can be used: nvidia-smi cannot start NVML (the
// kernel module and the libraries are two versions, the driver is not loaded). A start fails at once (cause
// CauseGPUUnusable) instead of waiting for a card that nothing can grant.
var ErrGPUUnusable = errors.New("no GPU of this Host can be used")

// IsCardDown reports whether err is a start refused because the Host's cards cannot take any engine until the Host is
// repaired: a card that fell off the bus, or a driver that does not work. Waiting does not help; a Pool moves on.
func IsCardDown(err error) bool {
	return errors.Is(err, ErrGPULost) || errors.Is(err, ErrGPUUnusable)
}

// IsCardContested reports whether err is a start refused because other applications hold the card's memory: another
// Host that serves the model may take the request, and the same start fails again until what they hold drops.
func IsCardContested(err error) bool {
	_, ok := errors.AsType[cardContestedError](err)
	return ok
}

// ErrNoRoom is wrapped by Ensure's error when the Host lacks the host RAM or disk the recipe's launch needs.
var ErrNoRoom = errors.New("this Host lacks the RAM or disk it needs")

// ErrImageRefused is wrapped by a start's error when a Registry recipe's container image is not in host.json's
// images.allow and the start did not allow it.
var ErrImageRefused = errors.New("the recipe's image is not in images.allow")

// errCancelledByDown is the cancel cause Down and Free give a start still waiting for the cards.
var errCancelledByDown = errors.New("cancelled by down")

// ErrUnknownModel is cookbook.ErrNoRecipe: a model name that does not resolve for this Host's cards.
// Resolve's error wraps it, so errors.Is(err, ErrUnknownModel) holds. An ambiguous name wraps
// cookbook.ErrAmbiguous instead.
var ErrUnknownModel = cookbook.ErrNoRecipe

// timing holds a Manager's waits. New takes it from the Host (timingOf); tests shorten them before the Manager is used.
type timing struct {
	readyTimeout time.Duration // how long a Deployment may take to report a loaded model
	// cardWait is how long a start may wait for the card, with nothing of vesta's ahead of it, before its Status says so.
	cardWait  time.Duration
	pollEvery time.Duration // readiness poll interval
	// drainGrace is how long reap waits, after a live engine exits with no claim active, for the event that would
	// explain the exit: executor.EventLag, the contract's bound.
	drainGrace time.Duration
	// backoffMin and backoffMax bound Watch's retry of a failed subscribe: it starts at backoffMin and doubles.
	backoffMin, backoffMax time.Duration
	// switchWait bounds how long a switch waits for the requests using the Deployment it stops (see awaitIdle).
	switchWait time.Duration
	// grantWait bounds how long a switch whose client left waits for the card (see startOp.commit).
	grantWait time.Duration
	// orderEvery, orderFailMax and orderDrain bound the switches a Pool's order asks for (see order.go).
	orderEvery, orderFailMax, orderDrain time.Duration
	// sampleWait bounds how long a start waits for a telemetry sample taken after it stopped an orphan (awaitSample).
	sampleWait time.Duration
	// readingLag is how stale the card reading of a sample can be: while a Deployment is active the Sampler reads the
	// latest line of an nvidia-smi that prints every second, so a sample taken at t may show the card before t.
	readingLag time.Duration
}

// timingOf is h's timing: host.json's ready_timeout and switch_wait, the defaults for the rest.
func timingOf(h config.Host) timing {
	return timing{
		readyTimeout: h.ReadyTimeout(),
		cardWait:     h.CardWait(),
		pollEvery:    time.Second,
		drainGrace:   executor.EventLag,
		backoffMin:   time.Second,
		backoffMax:   30 * time.Second,
		switchWait:   h.SwitchWait(),
		grantWait:    time.Minute,
		orderEvery:   10 * time.Minute,
		orderFailMax: 2 * time.Hour,
		orderDrain:   min(time.Minute, h.SwitchWait()),
		sampleWait:   5 * time.Second,
		readingLag:   1200 * time.Millisecond,
	}
}

// State is a Deployment's lifecycle state. Its values are part of the control API.
type State string

// Deployment states.
const (
	Starting State = "starting"
	Ready    State = "ready"
	Drained  State = "drained"
	Stopped  State = "stopped"
	Failed   State = "failed"
)

// Status is a snapshot of one Deployment. The JSON names are part of the control API.
type Status struct {
	Name   string    `json:"name"`
	Recipe string    `json:"recipe"`
	Alias  string    `json:"alias"`
	State  State     `json:"state"`
	URL    string    `json:"url"`
	Served string    `json:"served"`
	PID    int       `json:"pid"`
	Since  time.Time `json:"since"`
	Cause  Cause     `json:"cause"`
	// Detail is the line of the error or engine log that says why a Failed run failed; for a Starting run that has
	// waited for the card past host.json's timings.card_wait with nothing ahead of it, the sentence saying so; "" otherwise.
	Detail string `json:"detail"`
	// Log is the file the engine's output goes to, "" when the run never got that far.
	Log string `json:"log"`
	// Key is the key the engine requires, which every request vesta sends it carries as a Bearer token; "" when the
	// engine runs open (its launch has no api_key). It never leaves the process: it is not in the control API.
	Key string `json:"-"`
}

// Manager runs at most one live Deployment per Host (Ensure stops the others). It is safe for
// concurrent use.
type Manager struct {
	host   config.Host
	cat    *cookbook.Live
	ex     executor.Executor
	st     *telemetry.Store
	render func(config.Host, *cookbook.Catalog, cookbook.Recipe) (executor.Spec, string, error)
	// fit is the Host's Fit of a recipe (fit.Of on this machine): whether it is installed and has room.
	fit func(config.Host, *cookbook.Catalog, *telemetry.Store, cookbook.Recipe) (fit.Verdict, error)
	// unsteady is fit.Unsteady: why a card with room on fit's reading has none on a steady one, for a start by order.
	unsteady func(config.Host, *cookbook.Catalog, *telemetry.Store, fit.Verdict) string
	logDir   string
	timing   timing

	// opMu serializes Ensure, Down, Free, and Release. mu guards every field below it and every run in
	// runs, whose methods require it. Readiness polling holds neither lock.
	opMu sync.Mutex
	mu   sync.Mutex

	runs    map[string]*run
	wanted  string   // Deployment name the client last asked for; "" when none
	claims  []string // active claim rule names, oldest first; the last one is the most recent
	release func() error
	// cancelStart cancels the Executor.Start in flight, or is nil, and startKey is the Deployment that
	// start is for. Down cancels it when it names startKey; Free and Down("") always cancel it.
	cancelStart context.CancelCauseFunc
	startKey    string
	// halting counts, per Deployment name ("" for all), the Down and Free calls that have cancelled the pending start
	// and still wait for opMu. A start that begins meanwhile is cancelled at once (beginStart), or it would hold them
	// until its card is granted.
	halting map[string]int
	// oom holds, per Deployment name, the engine that ran out of GPU memory and has not been started again (see
	// oomMark). otherHolds reads what other processes hold on the card now (fit.OtherHolds).
	oom        map[string]oomMark
	otherHolds func() (uint64, bool)
	// order holds, per Deployment name, what limits its next start by a Pool's order (see orderMark).
	order map[string]orderMark
	// gpuLost lists the PCI bus ids of this Host's lost cards, or is nil when the Host does not track them (SetGPULost).
	gpuLost func() []string
	// gpuUnusable is why no card of this Host can be used, "" when they can, or nil when the Host does not track it
	// (SetGPUUnusable).
	gpuUnusable func() string
	// samplePoke asks the sampler for a sample now, or is nil (SetSamplePoke).
	samplePoke func()
	// yielder stops the units host.json's yield lists when a start's card is contested; yielded records the stops.
	yielder Yielder
	yielded []Yielded
	// kept is the card reserved for units (Keep); unit caches the units' active state (Units); now is the clock.
	kept keepState
	unit unitCache
	now  func() time.Time
	// hurry ends the wait of a switch for the requests using Deployment waitKey, or is nil. Down ends it when it
	// names waitKey, as it stops that Deployment anyway.
	hurry   func()
	waitKey string
	// past holds the holding spans of runs a newer start under the same name replaced, newest last, for SharedDuring.
	past []span
	// stale holds the executor IDs of starts a newer start under the same name replaced: late events about them are
	// not about the current run.
	stale map[string]bool
	// holdFile records a Free so it outlasts a restart (see PersistHold); "" keeps it in this process only.
	// base is the context a hold's keeper lives under (see keepHold), or nil for Background.
	holdFile string
	base     context.Context
	// holdRetry overrides the first and last wait between attempts to take the hold when set (tests).
	holdRetry [2]time.Duration
}

// New returns a Manager for h. Engine logs go to StateDir()/logs.
func New(h config.Host, cat *cookbook.Live, ex executor.Executor, st *telemetry.Store) *Manager {
	m := &Manager{
		host:   h,
		cat:    cat,
		ex:     ex,
		st:     st,
		render: launch.Render,
		fit: func(h config.Host, c *cookbook.Catalog, st *telemetry.Store, r cookbook.Recipe) (fit.Verdict, error) {
			return fit.Of(h, fit.Real, c, st, r)
		},
		unsteady: fit.Unsteady,
		logDir:   filepath.Join(config.StateDir(), "logs"),
		timing:   timingOf(h),
		runs:     map[string]*run{},
		stale:    map[string]bool{},
		oom:      map[string]oomMark{},
		order:    map[string]orderMark{},
		kept:     keepState{by: map[string]Keep{}},
		now:      time.Now,
	}
	m.yielder = yield.For(runtime.GOOS)
	m.otherHolds = func() (uint64, bool) { return fit.OtherHolds(m.st, m.host) }
	return m
}

// SetGPULost sets where the Manager reads the cards that fell off the bus (telemetry.Sampler.Lost). While any is
// lost, a start fails with ErrGPULost before anything running is stopped. Call it before the Manager serves.
func (m *Manager) SetGPULost(f func() []string) { m.gpuLost = f }

// SetMachine makes Fit read mc instead of the real machine: the dev server brings one that has the engine of a fake
// install in its Nix store.
func (m *Manager) SetMachine(mc fit.Machine) {
	m.fit = func(h config.Host, c *cookbook.Catalog, st *telemetry.Store, r cookbook.Recipe) (fit.Verdict, error) {
		return fit.Of(h, mc, c, st, r)
	}
}

// SetGPUUnusable sets where the Manager reads why no card can be used (telemetry.Sampler.Unusable). While it says
// anything, a start fails with ErrGPUUnusable before anything is stopped. Call it before the Manager serves.
func (m *Manager) SetGPUUnusable(f func() string) { m.gpuUnusable = f }

// SetSamplePoke sets what a start calls after it stopped an orphan, to have a sample taken now (telemetry.Sampler.Poke):
// with no Deployment active the Sampler samples only every few seconds, which may be later than awaitSample waits.
// Call it before the Manager serves.
func (m *Manager) SetSamplePoke(f func()) { m.samplePoke = f }

// List returns a snapshot of every Deployment this process has started, sorted by name. The result
// is never nil.
func (m *Manager) List() []Status {
	m.mu.Lock()
	defer m.mu.Unlock()
	out := make([]Status, 0, len(m.runs))
	now := time.Now()
	for _, r := range m.runs {
		st := r.status
		if why := m.stalledLocked(r, now); why != "" {
			st.Detail = why
		}
		out = append(out, st)
	}
	slices.SortFunc(out, func(a, b Status) int { return strings.Compare(a.Name, b.Name) })
	return out
}

// stalledLocked says that r has waited for the card longer than the Host's card_wait with nothing ahead of it: no other
// live Deployment, no claim, no hold, no Keep. Whatever holds the card is then outside vesta, or the card does not
// answer; "" when r is not in that state. Callers hold mu.
func (m *Manager) stalledLocked(r *run, now time.Time) string {
	if !r.loading() || !r.grantedAt.IsZero() || now.Sub(r.status.Since) < m.timing.cardWait {
		return ""
	}
	if m.release != nil || len(m.claims) > 0 {
		return ""
	}
	for _, o := range m.runs {
		if o != r && o.live() {
			return ""
		}
	}
	return "waiting for the card for " + duration.Short(now.Sub(r.status.Since)) + " with no other Deployment, claim or hold ahead of it; " +
		"something outside vesta may hold the card, or the card does not answer: check nvidia-smi and berth status"
}

// Active returns the routable Deployment, if there is one: live, not being stopped, its engine running. When a Group
// keeps several loaded, it is the one asked for last (the wanted name), else the first by name.
func (m *Manager) Active() (Status, bool) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if r := m.runs[m.wanted]; r != nil && r.routable() {
		return r.status, true
	}
	var best *run
	for _, r := range m.runs {
		if r.routable() && (best == nil || r.name < best.name) {
			best = r
		}
	}
	if best == nil {
		return Status{}, false
	}
	return best.status, true
}

// Loaded returns every routable Deployment, sorted by name: one, or several when a Group shares the card.
func (m *Manager) Loaded() []Status {
	m.mu.Lock()
	defer m.mu.Unlock()
	var out []Status
	for _, r := range m.runs {
		if r.routable() {
			out = append(out, r.status)
		}
	}
	slices.SortFunc(out, func(a, b Status) int { return strings.Compare(a.Name, b.Name) })
	return out
}

// Held reports whether vesta free holds the cards.
func (m *Manager) Held() bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.release != nil
}

// snapshot returns r's status under the lock.
func (m *Manager) snapshot(r *run) Status {
	m.mu.Lock()
	defer m.mu.Unlock()
	return r.status
}

// liveRunsLocked returns the live runs sorted by name. If only is not "", only that name is
// considered. Callers hold Manager.mu.
func (m *Manager) liveRunsLocked(only string) []*run {
	var out []*run
	for name, r := range m.runs {
		if (only == "" || name == only) && r.live() {
			out = append(out, r)
		}
	}
	slices.SortFunc(out, func(a, b *run) int { return strings.Compare(a.name, b.name) })
	return out
}

// emit records a Deployment transition. Telemetry errors are logged, not returned: the lifecycle
// must not depend on the store.
func (m *Manager) emit(r *run, kind string, cause Cause, detail string) {
	m.record(telemetry.Event{
		At:         time.Now(),
		Host:       m.host.Name,
		Deployment: r.name,
		Recipe:     r.recipe,
		Kind:       kind,
		Cause:      string(cause),
		Detail:     detail,
	})
}

func (m *Manager) record(ev telemetry.Event) {
	if err := m.st.AddEvent(ev); err != nil {
		slog.Error("record deploy event", "kind", ev.Kind, "deployment", ev.Deployment, "err", err)
	}
}

// alias returns the cookbook alias for recipeID, or "".
func (m *Manager) alias(recipeID string) string {
	return m.cat.Current().AliasFor(recipeID)
}

// ensureLogDir creates the engine log directory.
func (m *Manager) ensureLogDir() error {
	return os.MkdirAll(m.logDir, 0o755)
}

// Down stops the named Deployment, or every live one when name is "". A start still waiting for the
// cards is cancelled first when it is for name, or always when name is "", and a switch waiting for the
// requests using name stops it at once. Down clears the wanted
// Deployment when it stops that one or everything, then retries engine stops that failed after a
// readiness timeout, so the cards are not used while such an engine may run. The stop cause is "cli". It returns the
// Deployments it stopped, in the state each was in (never nil): a start it cancelled counts as one that was Starting,
// and none is reported when name was not running.
func (m *Manager) Down(ctx context.Context, name string) ([]Halted, error) {
	key := ""
	if name != "" {
		k, err := m.downKey(name)
		if err != nil {
			return nil, err
		}
		key = k
	}
	cancelled := m.cancelPendingStart(key)
	m.opMu.Lock()
	defer m.opMu.Unlock()

	m.mu.Lock()
	m.endHalting(key)
	if key == "" || key == m.wanted {
		m.wanted = ""
	}
	// Taking a Deployment down is the operator's answer to its out-of-memory, or to an order that waits: the next start
	// is a fresh try.
	if key == "" {
		clear(m.oom)
		clear(m.order)
	} else {
		delete(m.oom, key)
		delete(m.order, key)
	}
	m.mu.Unlock()
	if err := m.retryStuck(ctx); err != nil {
		return nil, err
	}

	m.mu.Lock()
	targets := m.liveRunsLocked(key)
	m.mu.Unlock()
	halted, err := m.stopAll(ctx, targets, CauseCLI)
	return m.withCancelled(halted, cancelled), err
}

// withCancelled adds the start cancelStart named (the Deployment key, "" for none) to halted as a Starting one, unless
// halted already lists it: a start cancelled after its engine was granted is stopped as a live run too.
func (m *Manager) withCancelled(halted []Halted, key string) []Halted {
	if key == "" || slices.ContainsFunc(halted, func(h Halted) bool { return h.Name == key }) {
		return halted
	}
	alias := ""
	m.mu.Lock()
	if r := m.runs[key]; r != nil {
		alias = r.status.Alias
	}
	m.mu.Unlock()
	return append(halted, Halted{Name: key, Alias: alias, State: Starting})
}

// Halted is a Deployment that Down or Free stopped, in the state it was in when it was stopped. The JSON names are part
// of the control API.
type Halted struct {
	Name  string `json:"name"`
	Alias string `json:"alias"`
	State State  `json:"state"`
}

// downKey maps name to the Deployment Down stops: a live Deployment this process started whose name, alias or recipe ID
// is name, else the one name resolves to in the current Catalog, else (when name no longer resolves because its recipe
// left the Catalog) any Deployment this process started that matches. The live one goes first so that a Catalog
// reload, which can move an alias or drop a recipe, never strands a running engine.
func (m *Manager) downKey(name string) (string, error) {
	m.mu.Lock()
	for key, r := range m.runs {
		if r.live() && (key == name || r.recipe == name || r.status.Alias == name) {
			m.mu.Unlock()
			return key, nil
		}
	}
	m.mu.Unlock()
	rec, err := m.cat.Current().Resolve(name, m.host.Cards)
	if err == nil {
		return rec.Short(), nil
	}
	if !errors.Is(err, cookbook.ErrNoRecipe) {
		return "", err
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	for key, r := range m.runs {
		if key == name || r.recipe == name || r.status.Alias == name {
			return key, nil
		}
	}
	return "", err
}

// Free stops every live Deployment (cause "cli") and holds the cards, so no engine starts until
// Release. A start still waiting for the cards is cancelled first. It returns the Deployments it stopped (see Down) and
// whether the cards were already held, which makes it do nothing. If a stop fails, the cards are not held.
func (m *Manager) Free(ctx context.Context) (halted []Halted, alreadyHeld bool, err error) {
	cancelled := m.cancelPendingStart("")
	m.opMu.Lock()
	defer m.opMu.Unlock()
	m.mu.Lock()
	m.endHalting("")
	m.mu.Unlock()

	if m.Held() {
		return nil, true, nil
	}
	m.mu.Lock()
	m.wanted = ""
	m.mu.Unlock()
	if err := m.retryStuck(ctx); err != nil {
		return nil, false, err
	}
	m.mu.Lock()
	targets := m.liveRunsLocked("")
	m.mu.Unlock()
	halted, err = m.stopAll(ctx, targets, CauseCLI)
	halted = m.withCancelled(halted, cancelled)
	if err != nil {
		return halted, false, err
	}

	rel, lost, err := m.takeHold(ctx)
	if err != nil {
		return halted, false, fmt.Errorf("hold cards: %w", err)
	}
	release := m.keepHold(m.holdBase(), rel, lost)
	m.mu.Lock()
	m.release = release
	m.mu.Unlock()
	if m.holdFile != "" {
		if err := atomicfile.Write(m.holdFile, []byte("vesta free\n"), 0o600); err != nil {
			slog.Warn("record the hold; a restart will drop it", "path", m.holdFile, "err", err)
		}
	}
	return halted, false, nil
}

// cancelPendingStart cancels the Executor.Start in flight with errCancelledByDown when key is "" or
// names the Deployment that start is for, and ends a switch's wait for the requests using key. It
// does not take opMu, so it can run while Ensure holds it. It returns the Deployment whose start it cancelled, or "".
// It also registers key as halting: the caller calls endHalting once it holds opMu.
func (m *Manager) cancelPendingStart(key string) (cancelledKey string) {
	m.mu.Lock()
	if m.halting == nil {
		m.halting = map[string]int{}
	}
	m.halting[key]++
	cancel, hurry := m.cancelStart, m.hurry
	startKey := m.startKey
	if key != "" && key != m.startKey {
		cancel = nil
	}
	if key == "" || key != m.waitKey {
		hurry = nil
	}
	m.mu.Unlock()
	if cancel != nil {
		cancel(errCancelledByDown)
		cancelledKey = startKey
	}
	if hurry != nil {
		hurry()
	}
	return cancelledKey
}

// endHalting ends the registration cancelPendingStart made for key. Callers hold mu.
func (m *Manager) endHalting(key string) {
	if m.halting[key]--; m.halting[key] <= 0 {
		delete(m.halting, key)
	}
}

// PersistHold makes a Free outlast this process: from now on Free records its hold in path and Release removes it.
// When path shows the cards were held as vesta last stopped, PersistHold holds them again. It does not wait for that
// hold: the Manager counts as held at once, so no request starts an engine before the cards are back, and Release
// cancels the pending hold. An attempt that fails (Berth not listening yet) is retried with backoff until Release.
// serve calls it before it serves requests; ctx is the lifetime of every hold this Manager keeps.
func (m *Manager) PersistHold(ctx context.Context, path string) error {
	m.opMu.Lock()
	defer m.opMu.Unlock()
	m.holdFile = path
	m.base = ctx
	if _, err := os.Stat(path); err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil
		}
		return fmt.Errorf("read hold record: %w", err)
	}
	release := m.keepHold(ctx, nil, nil)
	m.mu.Lock()
	m.release = release
	m.mu.Unlock()
	return nil
}

// Release drops the hold taken by Free. It does nothing when nothing is held.
// It reports whether there was a hold to drop.
func (m *Manager) Release() (released bool, err error) {
	m.opMu.Lock()
	defer m.opMu.Unlock()

	m.mu.Lock()
	rel := m.release
	m.release = nil
	m.mu.Unlock()
	if rel == nil {
		return false, nil
	}
	if m.holdFile != "" {
		if err := os.Remove(m.holdFile); err != nil && !errors.Is(err, os.ErrNotExist) {
			slog.Warn("remove the hold record; a restart will hold the cards again", "path", m.holdFile, "err", err)
		}
	}
	if err := rel(); err != nil {
		return true, fmt.Errorf("release cards: %w", err)
	}
	return true, nil
}

// stopAll stops each run with cause. It tries every run, so one refused stop does not leave the
// others running, and returns the joined errors and the runs it stopped, as they stood. Callers hold opMu.
func (m *Manager) stopAll(ctx context.Context, runs []*run, cause Cause) ([]Halted, error) {
	var halted []Halted
	var errs []error
	for _, r := range runs {
		m.mu.Lock()
		h := Halted{Name: r.name, Alias: r.status.Alias, State: r.status.State}
		m.mu.Unlock()
		if err := m.stop(ctx, r, cause); err != nil {
			errs = append(errs, err)
			continue
		}
		halted = append(halted, h)
	}
	return halted, errors.Join(errs...)
}
