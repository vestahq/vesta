package deploy

import (
	"strings"
	"sync"
	"time"

	"github.com/vestahq/vesta/internal/executor"
)

// run is one Deployment's life in this process: its lifecycle state and what vesta knows about its engine. The methods
// below are the only code that changes a run, and every one of them requires Manager.mu. name, recipe, url, logPath, logOff and
// probeAs never change.
//
// The rules they keep:
//   - A run starts Starting and ends Failed, Drained or Stopped, possibly through Ready. It is live while Starting or
//     Ready (it holds its card or is taking it), and only a live run changes state.
//   - Once vesta asks to stop a run, its outcome is Stopped: it is never failed or drained afterwards.
//   - Leaving Starting releases await's waiters, exactly once.
//   - An engine the executor refused to stop, and that has not exited, is stuck: Manager starts no other engine until a
//     retried stop succeeds or the engine exits.
type run struct {
	name    string
	recipe  string
	url     string
	logPath string
	logOff  int64           // size of logPath before this run started; reap reads from here
	probeAs *executor.Ready // how the engine is probed (see Manager.probe); nil is GET /v1/models

	status    Status
	grantedAt time.Time // when Executor.Start returned: the card is held, and the load time runs from here
	lease     string    // the executor's ID for this start (Proc.ID), "" until granted or when it cannot tell
	stopping  bool
	stopCause Cause
	displaced string        // the recipe a start by a Pool's order took the card from, started again if this run fails; "" for any other start
	gaveUp    bool          // its start ended waiting for the card after whoever asked left, so its failure says nothing of the engine
	need      uint64        // card memory in MiB the engine was started to hold (Spec.NeedMiB); 0: the whole card, which no other engine shares
	lastUsed  time.Time     // when the last request using r ended, or r became Ready; what picks the longest idle member of a Group to stop
	users     int           // requests using r (see Manager.Acquire)
	idle      chan struct{} // closed when users drops to 0; nil before the first use
	exited    bool
	exitWhy   Cause  // cause of the engine's exit, set by engineExited
	exitTail  string // log tail read when the engine exited
	stuck     bool
	settled   chan struct{} // closed once the run leaves Starting
	once      sync.Once
}

// newRun returns a Starting run requested with cause, whose engine logs to logPath from its current end.
func newRun(name, recipe, alias, url, logPath string, cause Cause) *run {
	return &run{
		name:    name,
		recipe:  recipe,
		url:     url,
		logPath: logPath,
		logOff:  logSize(logPath),
		settled: make(chan struct{}),
		status: Status{
			Name:   name,
			Recipe: recipe,
			Alias:  alias,
			State:  Starting,
			URL:    url,
			Since:  time.Now(),
			Cause:  cause,
			Log:    logPath,
		},
	}
}

// live reports whether r holds its card or is taking it: Starting or Ready.
func (r *run) live() bool {
	return r.status.State == Starting || r.status.State == Ready
}

// routable reports whether requests may go to r: live, not being stopped, and its engine still running. A run whose
// stop was refused stays live for bookkeeping but is not routable.
func (r *run) routable() bool {
	return r.live() && !r.stopping && !r.exited
}

// loading reports whether r's readiness still matters: Starting and not being stopped.
func (r *run) loading() bool {
	return r.status.State == Starting && !r.stopping
}

// exitedOnItsOwn reports whether r's engine exited while r is live and nobody stopped it. Until an event explains the
// exit (a claim drains r) or the grace runs out (r fails), r stays live but is not routable.
func (r *run) exitedOnItsOwn() bool {
	return r.live() && !r.stopping && r.exited
}

// exit returns the cause and log tail of r's engine exit, and whether it has exited.
func (r *run) exit() (why Cause, tail string, exited bool) {
	return r.exitWhy, r.exitTail, r.exited
}

// isStuck reports whether r's engine may still run after the executor refused to stop it.
func (r *run) isStuck() bool { return r.stuck }

// granted records that Executor.Start returned with the engine's process and the executor's ID for this start: the
// load time runs from now. A run drained while Start waited keeps its PID cleared.
func (r *run) granted(pid int, lease string) {
	r.grantedAt = time.Now()
	r.lease = lease
	if r.live() {
		r.status.PID = pid
	}
}

// about reports whether an event with executor ID id may be about r: an event names r's Deployment, but a late one
// may be about an earlier start under that name. stale holds the IDs of starts r replaced.
func (r *run) about(id string, stale map[string]bool) bool {
	if id == "" {
		return true
	}
	if stale[id] {
		return false
	}
	return r.lease == "" || r.lease == id
}

// use records one more request using r.
func (r *run) use() {
	if r.users == 0 {
		r.idle = make(chan struct{})
	}
	r.users++
}

// unuse records that a request no longer uses r, and closes idle when it was the last one.
func (r *run) unuse() {
	r.users--
	r.lastUsed = time.Now()
	if r.users == 0 {
		close(r.idle)
	}
}

// beginStop marks r as being stopped with cause, so that Stopped is its outcome. It reports whether r was live, that is
// whether there is anything to stop.
func (r *run) beginStop(cause Cause) bool {
	if !r.live() {
		return false
	}
	r.stopping = true
	r.stopCause = cause
	return true
}

// stopRefused records that the executor refused to stop r's engine. running reports whether the engine may still run;
// it is false once the engine exited, which leaves nothing to stop. While it may run: a Starting run fails with cause
// CauseStop (failed is true) so its waiters return, keeping its PID as the engine may still hold it; a Ready run stays live
// and stopping, so the next stop of live runs retries it; any run that is not live is marked stuck.
func (r *run) stopRefused() (running, failed bool) {
	if r.exited {
		return false, false
	}
	switch r.status.State {
	case Ready:
		return true, false
	case Starting:
		pid := r.status.PID
		r.end(Failed, CauseStop)
		r.status.PID = pid
		failed = true
	}
	r.stuck = true
	return true, failed
}

// unstick records that a retried stop of r's engine succeeded.
func (r *run) unstick() { r.stuck = false }

// engineExited records that r's engine exited, why, and the tail of its log. An exited engine is no longer stuck. It
// reports whether r was being stopped, in which case the exit is that stop's outcome.
func (r *run) engineExited(why Cause, tail string) (stopping bool) {
	r.exited = true
	r.stuck = false
	r.exitWhy = why
	r.exitTail = tail
	return r.stopping
}

// ready moves a loading run to Ready serving model served, and returns the time it took to load since the grant.
func (r *run) ready(served string) (load time.Duration, ok bool) {
	if !r.loading() {
		return 0, false
	}
	r.status.State = Ready
	r.status.Served = served
	r.status.Since = time.Now()
	r.lastUsed = r.status.Since
	r.settle()
	return time.Since(r.grantedAt), true
}

// fail moves r to Failed with cause unless it is not live or is being stopped, so an intentional stop never turns
// into a failure. It reports whether it did. detail is the error or log tail behind cause; Status.Detail keeps the
// one line of it that says why (see headline).
func (r *run) fail(cause Cause, detail string) bool {
	if !r.live() || r.stopping {
		return false
	}
	r.status.Detail = headline(cause, detail)
	r.end(Failed, cause)
	return true
}

// headlineMax caps Status.Detail, so a log line of a runaway engine cannot fill the web UI's rail.
const headlineMax = 200

// headline picks from detail the line that says why a run failed: for an out-of-memory or lost-card cause the last
// line naming it, else the last non-empty line. It is "" when detail has none.
func headline(cause Cause, detail string) string {
	var markers []string
	switch cause {
	case CauseOOM:
		markers = oomMarkers
	case CauseGPULost:
		markers = gpuLostMarkers
	}
	last := ""
	lines := strings.Split(detail, "\n")
	for i := len(lines) - 1; i >= 0; i-- {
		line := strings.TrimSpace(lines[i])
		if line == "" {
			continue
		}
		if last == "" {
			last = line
		}
		lower := strings.ToLower(line)
		for _, marker := range markers {
			if strings.Contains(lower, marker) {
				return clip(line, headlineMax)
			}
		}
	}
	return clip(last, headlineMax)
}

// clip shortens s to at most n runes, ending in an ellipsis when it cut.
func clip(s string, n int) string {
	r := []rune(s)
	if len(r) <= n {
		return s
	}
	return string(r[:n-1]) + "…"
}

// drain moves r to Drained with cause, under the same condition as fail. detail is the log tail of an engine that
// already exited, "" otherwise.
func (r *run) drain(cause Cause) (detail string, ok bool) {
	if !r.live() || r.stopping {
		return "", false
	}
	r.end(Drained, cause)
	return r.exitTail, true
}

// stopped moves a live run to Stopped with the cause its stop was given, and returns that cause.
func (r *run) stopped() (cause Cause, ok bool) {
	if !r.live() {
		return "", false
	}
	r.end(Stopped, r.stopCause)
	return r.stopCause, true
}

// end moves r to the final state st with cause, clears its PID and releases await's waiters.
func (r *run) end(st State, cause Cause) {
	r.status.State = st
	r.status.Cause = cause
	r.status.Since = time.Now()
	r.status.PID = 0
	r.settle()
}

// settle closes settled once.
func (r *run) settle() {
	r.once.Do(func() { close(r.settled) })
}
