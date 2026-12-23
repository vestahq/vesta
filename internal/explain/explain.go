// Package explain is the types of POST /pools/explain, the dry run of a Pool request (ADR 0022): what a request of a
// given shape would do now, across the Fleet, and why. It is a leaf both the control API, which serves the route, and
// the endpoint, which decides, import. It changes nothing on a Host.
package explain

import (
	"fmt"

	"github.com/vestahq/vesta/internal/cookbook"
)

// Request is the POST /pools/explain body.
type Request struct {
	// Model is a Pool, an Alias or a recipe, as a request names it.
	Model string `json:"model"`
	Shape Shape  `json:"shape"`
	// Client is who asks; a Role makes the reply carry the Role's Choice too.
	Client Client `json:"client"`
	// Pool is a Pool as edited and not saved: it replaces the Cookbook's entry for Model, or adds one.
	Pool *cookbook.Pool `json:"pool,omitempty"`
	// WhatIf is state to read in place of the Host's.
	WhatIf *WhatIf `json:"what_if,omitempty"`
	// Fleet reads the peers; nil is true.
	Fleet *bool `json:"fleet,omitempty"`
	// Fresh skips the peers' cached state and reads it again.
	Fresh bool `json:"fresh,omitempty"`
	// Scope "local" decides on this Host alone. Only a peer Host may send it.
	Scope string `json:"scope,omitempty"`
}

// ScopeLocal is Request.Scope for a decision on one Host.
const ScopeLocal = "local"

// Shape is what the request asks of the model: tokens are Needs' directly. Effort is accepted and no rule reads it.
type Shape struct {
	PromptTokens int    `json:"prompt_tokens"`
	ReplyTokens  int    `json:"reply_tokens"`
	Images       int    `json:"images"`
	Tools        bool   `json:"tools"`
	Effort       string `json:"effort,omitempty"`
}

// Client is the Harness, and optionally Role, that asks; Name stands for a known Client, whose Harness is used.
type Client struct {
	Harness string `json:"harness,omitempty"`
	Role    string `json:"role,omitempty"`
	Name    string `json:"name,omitempty"`
}

// WhatIf is the state a scenario reads in place of the Host's. Members is keyed by a member's name: an Alias, or
// plan:model for a Provider member.
type WhatIf struct {
	// CardTaken: something outside Vesta (a game) holds this Host's card, so no recipe that is not loaded fits it.
	CardTaken bool                   `json:"card_taken,omitempty"`
	Members   map[string]MemberState `json:"members,omitempty"`
}

// MemberState overrides one member's state. A nil Loaded leaves what the Host reads.
type MemberState struct {
	Loaded *bool `json:"loaded,omitempty"` // holds its Host's card, Ready
	// HostDown: the Host that serves it cannot take an engine (a peer's cards lost; for a member here, its Fit fails).
	HostDown bool `json:"host_down,omitempty"`
	// PlanOverPace: the Plan of a Provider member is ahead of Pace.
	PlanOverPace bool `json:"plan_over_pace,omitempty"`
	// GroupPartnerLoaded: the other members of this member's Group are loaded with it.
	GroupPartnerLoaded bool `json:"group_partner_loaded,omitempty"`
}

// Member is the state the scenario sets for member name; ok is false when it sets none.
func (w *WhatIf) Member(name string) (MemberState, bool) {
	if w == nil {
		return MemberState{}, false
	}
	m, ok := w.Members[name]
	return m, ok
}

// BadRequest is a malformed explain request, which the route answers 400. A request a Pool would refuse is not one: it
// is the Reply's endpoint error.
type BadRequest struct{ Msg string }

func (e *BadRequest) Error() string { return e.Msg }

// Badf is a BadRequest with a formatted text.
func Badf(format string, a ...any) *BadRequest { return &BadRequest{Msg: fmt.Sprintf(format, a...)} }

// Reply is the POST /pools/explain answer.
type Reply struct {
	Host  string `json:"host"`
	At    string `json:"at"` // RFC 3339, UTC
	Pool  string `json:"pool"`
	Kind  string `json:"kind"`  // "pool", "alias" or "recipe"
	Scope string `json:"scope"` // "fleet" or "local"
	Needs Needs  `json:"needs"`
	// Unused are the inputs no rule reads.
	Unused   []string   `json:"unused"`
	Endpoint Endpoint   `json:"endpoint"`
	Choice   *Choice    `json:"choice,omitempty"`
	Members  []Member   `json:"members"`
	Peers    []PeerRead `json:"peers"`
	Notes    []string   `json:"notes"`
}

// Needs is what the request asks of a model, as the decision read it.
type Needs struct {
	Tokens int    `json:"tokens"`
	Images bool   `json:"images"`
	Tools  bool   `json:"tools"`
	Class  string `json:"class"` // the step Strategy's class: tool-short, tool-long, reply-short or reply-long
}

// Endpoint is what a request that names the model gets.
type Endpoint struct {
	Winner *Step  `json:"winner"` // nil when none can answer
	Order  []Step `json:"order"`  // the candidates, best first, the order the endpoint tries them in
	Error  *Error `json:"error"`  // what a real request would get when none can answer
}

// Step is one candidate: the member, the Host that serves it and why it stands here.
type Step struct {
	Member string `json:"member"`
	Host   string `json:"host"`
	// Reason is "ready", "first" or "context" as the Request record keeps it; "" for a model asked for by name.
	Reason  string `json:"reason"`
	Forward bool   `json:"forward"` // the member is on a peer, so the request is forwarded
	Load    bool   `json:"load"`    // the answer would load it
}

// Error is the status and text a real request would get.
type Error struct {
	Status int    `json:"status"`
	Text   string `json:"text"`
}

// Choice is roles.DecideStep's answer for the Client's Harness and Role.
type Choice struct {
	Harness string `json:"harness"`
	Role    string `json:"role"`
	Member  string `json:"member"` // "" when the Strategies drop every member
	Model   string `json:"model"`
	Why     string `json:"why"`
	Skipped []Skip `json:"skipped"`
	Class   string `json:"class,omitempty"`
	// StepDropped are the members the step Strategy dropped, or in shadow would drop.
	StepDropped []string `json:"step_dropped,omitempty"`
}

// Skip is a member the Choice passed over, and why.
type Skip struct {
	Member string `json:"member"`
	Why    string `json:"why"`
}

// The standings of a member.
const (
	StandingWinner  = "winner"
	StandingNext    = "next"    // the first fallback
	StandingStandby = "standby" // after those
	StandingDropped = "dropped"
	StandingKept    = "kept" // a Provider member its Plan keeps
)

// The kinds of a member.
const (
	KindAlias    = "alias"
	KindProvider = "provider"
)

// Member is one member of the Pool, in the Pool's order, with every check made of it.
type Member struct {
	Member string `json:"member"`
	Kind   string `json:"kind"`
	Host   string `json:"host,omitempty"`
	Recipe string `json:"recipe,omitempty"`
	// Group is the recipe IDs of the other members of its Group, loaded with it; none for a member in no Group.
	Group     []string `json:"group,omitempty"`
	Plan      string   `json:"plan,omitempty"`
	Standing  string   `json:"standing"`
	DroppedBy string   `json:"dropped_by,omitempty"` // the id of the first check that dropped it
	Checks    []Check  `json:"checks"`
}

// The verdicts of a check.
const (
	VerdictPass    = "pass"
	VerdictFail    = "fail"
	VerdictPrefer  = "prefer" // the member goes first
	VerdictInfo    = "info"   // it does not decide here
	VerdictUnknown = "unknown"
)

// Check is what one test says of one member.
type Check struct {
	ID           string `json:"id"`
	Strategy     string `json:"strategy"`
	Verdict      string `json:"verdict"`
	NeedsRequest bool   `json:"needs_request"`
	Why          string `json:"why"`
	Source       string `json:"source,omitempty"` // the peer that said it, when not this Host
}

// PeerRead says which of a peer's reads the decision made and whether it was answered.
type PeerRead struct {
	Host     string   `json:"host"`
	Asked    []string `json:"asked"` // "ps", "status" and "explain"
	Answered bool     `json:"answered"`
	AgeMS    int64    `json:"age_ms"` // how old the cached state read was; 0 for a fresh read
}
