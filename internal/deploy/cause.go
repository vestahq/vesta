package deploy

import (
	"strings"

	"github.com/vestahq/vesta/internal/telemetry"
)

// Cause is why a Deployment was requested, stopped, drained or failed: the token Status.Cause and an Event's cause
// carry, and the key of the next step a Hint or an error text names (causeStep).
type Cause string

const (
	CauseCLI         Cause = "cli"                      // vesta up/down/free, or a client of the control API
	CauseStart       Cause = "start"                    // the executor refused to start the engine
	CauseOOM         Cause = "oom"                      // the engine ran out of GPU memory
	CauseGPULost     Cause = telemetry.CauseGPULost     // the engine died with its card
	CauseGPUUnusable Cause = telemetry.CauseGPUUnusable // no card can be used: NVML does not start
	CauseTimeout     Cause = "timeout"                  // the engine did not report a loaded model in time
	CauseStop        Cause = "stop"                     // the executor refused to stop the engine
	CauseSwitch      Cause = "switch"                   // another model took the card
	CauseBerth       Cause = "berth"                    // the executor took the card back for a reason of its own
	CauseClaimEnded  Cause = "claim-ended"              // the resume after the last claim ended
	CauseRestore     Cause = "restore"                  // the Deployment a Pool's order replaced, started again after the new one failed
	CauseOrphan      Cause = "orphan"                   // an engine no Deployment owned, stopped at start
)

// The causes that carry a value after a colon.
const (
	claimPrefix  = "claim:"  // the rule of the claim that took the cards
	exitPrefix   = "exit:"   // the engine's exit code
	clientPrefix = "client:" // the Client key that asked for the model
)

// ClaimCause is the cause of a Deployment drained, or an event recorded, for the claim rule.
func ClaimCause(rule string) Cause { return Cause(claimPrefix + rule) }

// ExitCause is the cause of an engine that exited with code.
func ExitCause(code string) Cause { return Cause(exitPrefix + code) }

// ClientCause is the cause of a start a Client's request asked for; label names the Client.
func ClientCause(label string) Cause { return Cause(clientPrefix + label) }

// Claim is the rule of the claim c names, and false when c is not a claim's cause.
func (c Cause) Claim() (rule string, ok bool) { return strings.CutPrefix(string(c), claimPrefix) }

// Exit is the exit code c names, and false when c is not an exit's cause.
func (c Cause) Exit() (code string, ok bool) { return strings.CutPrefix(string(c), exitPrefix) }

// step is what to do after a Deployment ended without being Ready: its text for an error (with HostArg, see Hint.Next), the kind of Hint a client
// offers it as, and the Hint's reason when that is not the cause and detail.
type step struct {
	kind   string // a Hint kind, "" when the step is only text
	text   string
	reason string
}

// causeStep is the one place that decides, from a Status's cause and state, what to do next. A zero step means none is
// known.
func causeStep(s Status) step {
	if rule, ok := s.Cause.Claim(); ok {
		return step{kind: HintRetry, text: "a claim (" + rule + ") took the cards: " + vesta("up", s.Name) + " once it ends"}
	}
	if code, ok := s.Cause.Exit(); ok {
		return step{kind: HintRetry, text: "the engine exited with code " + code + ": read the engine log, then " + vesta("up", s.Name) + " to try again"}
	}
	switch {
	case s.Cause == CauseOOM:
		return step{kind: HintOOM, text: "something else holds the card's memory: stop it, then " + vesta("up", "--force", s.Name)}
	case s.Cause == CauseGPULost:
		return step{kind: HintGPULost, text: "the Host needs a reboot"}
	case s.Cause == CauseGPUUnusable:
		return step{kind: HintGPUUnusable, text: "reboot the Host, or reload the nvidia module"}
	case s.Cause == CauseTimeout:
		return step{kind: HintTimeout, text: "the engine did not report a loaded model in time: read the engine log, and raise timings.ready_timeout in host.json if it only needs longer"}
	case s.Cause == CauseStop:
		return step{kind: HintStuck, text: "the engine would not stop: " + vesta("down", s.Name) + " tries again", reason: "the engine would not stop"}
	case s.Cause == CauseStart:
		return step{kind: HintRetry, text: vesta("up", s.Name) + " tries again"}
	case s.State == Drained:
		return step{kind: HintRetry, text: "the cards were taken back: " + vesta("up", s.Name) + " once they are free"}
	case s.Cause == CauseSwitch:
		return step{kind: HintRetry, text: "another model took its card: " + vesta("up", s.Name) + " switches back"}
	case s.State == Stopped:
		return step{kind: HintRetry, text: "stopped by a down or a free: " + vesta("up", s.Name) + " starts it again"}
	}
	return step{}
}
