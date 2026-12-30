package deploy

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"os"
	"strconv"
	"strings"
	"time"

	"github.com/vestahq/vesta/internal/executor"
)

// killEngine stops r's engine after a failed readiness. The run is already Failed, so reap does
// nothing when the process exits. If the stop fails before the process exits, r is stuck and
// start retries the stop before any other engine starts.
func (m *Manager) killEngine(r *run) {
	if err := m.ex.Stop(context.Background(), r.name); err != nil {
		slog.Error("stop failed engine", "deployment", r.name, "err", err)
		m.mu.Lock()
		r.stopRefused()
		m.mu.Unlock()
	}
}

// reap waits for the engine process, then settles r. A run stopped on purpose becomes Stopped with
// its stop cause. A live run whose process exits while a claim is active was taken back for the claim,
// so it becomes Drained. Any other exit while r is live waits the drain grace (executor.EventLag) for
// the event that would explain it, then fails r with a cause from exitCause. An out-of-memory exit is marked (oomMark)
// as it happens, not after the grace: the client the OOM cut off retries within the grace, and that retry must meet
// the mark.
func (m *Manager) reap(r *run, p executor.Proc) {
	err := p.Wait()
	tail := logTail(r.logPath, r.logOff, 50)
	why := exitCause(err, tail)
	var mark oomMark
	if why == CauseOOM {
		mark.other, mark.otherKnown = m.otherHolds()
	}
	m.mu.Lock()
	stopping := r.engineExited(why, tail)
	claimed := len(m.claims) > 0
	if why == CauseOOM && !stopping && !claimed && r.live() {
		mark.at = time.Now()
		m.oom[r.name] = mark
	}
	m.mu.Unlock()
	if stopping {
		m.markStopped(r)
		return
	}
	if claimed {
		m.drain(r)
		return
	}
	time.Sleep(m.timing.drainGrace)
	m.fail(r, why, tail)
}

// oomClearMargin is how much less the other processes must hold on the card than when an engine ran out of memory for
// the card to count as having room: the reading wobbles by a few hundred MiB.
const oomClearMargin = 512 << 20

// oomMark is what a Manager remembers of an engine that ran out of GPU memory: when, and how much other processes held
// on the card then (otherKnown false when no sample said).
type oomMark struct {
	at         time.Time
	other      uint64
	otherKnown bool
}

// oomRefusal refuses the start of the Deployment key whose engine ran out of GPU memory, unless force or the card has
// room again: other processes hold at least oomClearMargin less than when it failed, so a Pool moves on and an Alias
// reports the cause at once instead of loading the same engine into the same OOM. A start that goes ahead clears the
// mark. Without a sample, on either side, nothing says the card has room: vesta down or up --force is the way out.
func (m *Manager) oomRefusal(ctx context.Context, key, recipe string, force bool) error {
	m.mu.Lock()
	mark, ok := m.oom[key]
	m.mu.Unlock()
	if !ok {
		return nil
	}
	if !force {
		cleared := func() bool { return m.oomCleared(mark) }
		// The units host.json lets yield may be what holds the card: stop them, and judge it again.
		if !cleared() && len(m.host.Yield) > 0 {
			m.yieldCard(ctx, key)
		}
		if !cleared() {
			return m.refuse(key, recipe, CauseOOM, oomRefusedError{key: key, mark: mark})
		}
	}
	return m.clearOOM(key)
}

// oomCleared reports whether the card has room again since the out-of-memory of mark.
func (m *Manager) oomCleared(mark oomMark) bool {
	other, known := m.otherHolds()
	return known && mark.otherKnown && other+oomClearMargin <= mark.other
}

// clearOOM forgets the OOM mark of key, so the start that follows goes ahead. It returns nil.
func (m *Manager) clearOOM(key string) error {
	m.mu.Lock()
	delete(m.oom, key)
	m.mu.Unlock()
	return nil
}

// oomMarkers are lowercased log fragments that engines print when GPU memory runs out.
var oomMarkers = []string{"out of memory", "cuda_error_out_of_memory", "cudaerrormemoryallocation"}

// gpuLostMarkers are lowercased log fragments that engines print when their card fell off the bus.
var gpuLostMarkers = []string{"unspecified launch failure", "gpu is lost", "fallen off the bus"}

// exitCause names why an engine exited: CauseGPULost if its log tail reports a lost card, CauseOOM if it reports out of
// memory, else ExitCause. A nil error is exit:0; an error without an exit code is exit:-1.
func exitCause(err error, tail string) Cause {
	lower := strings.ToLower(tail)
	for _, marker := range gpuLostMarkers {
		if strings.Contains(lower, marker) {
			return CauseGPULost
		}
	}
	for _, marker := range oomMarkers {
		if strings.Contains(lower, marker) {
			return CauseOOM
		}
	}
	code := 0
	var coded interface{ ExitCode() int }
	switch {
	case errors.As(err, &coded):
		code = coded.ExitCode()
	case err != nil:
		code = -1
	}
	return ExitCause(strconv.Itoa(code))
}

// logSize returns the size of the file at path, or 0 when it does not exist yet.
func logSize(path string) int64 {
	fi, err := os.Stat(path)
	if err != nil {
		return 0
	}
	return fi.Size()
}

// logMax is the size past which rotateLog moves an engine's log aside before the engine writes to it.
const logMax = 5 << 20

// rotateLog renames the log at path to path+".1", replacing an older backup, when it is past logMax, so a recipe keeps
// at most about two logs and the engine's new one starts empty. A missing log is nothing to rotate.
func rotateLog(path string) error {
	if fi, err := os.Stat(path); err != nil || fi.Size() <= logMax {
		return nil
	}
	if err := os.Rename(path, path+".1"); err != nil {
		return fmt.Errorf("rotate log: %w", err)
	}
	return nil
}

// logTailWindow bounds how much of an engine log is read when its exit is classified.
const logTailWindow = 64 << 10

// logTail returns the last n lines written to the file at path at or after byte offset from, or ""
// if it cannot be read. It reads at most logTailWindow bytes.
func logTail(path string, from int64, n int) string {
	f, err := os.Open(path)
	if err != nil {
		return ""
	}
	defer f.Close()
	fi, err := f.Stat()
	if err != nil {
		return ""
	}
	start := max(from, fi.Size()-logTailWindow)
	if start >= fi.Size() {
		return ""
	}
	buf := make([]byte, fi.Size()-start)
	if _, err := f.ReadAt(buf, start); err != nil && !errors.Is(err, io.EOF) {
		return ""
	}
	lines := strings.Split(strings.TrimRight(string(buf), "\n"), "\n")
	if len(lines) > n {
		lines = lines[len(lines)-n:]
	}
	return strings.Join(lines, "\n")
}
