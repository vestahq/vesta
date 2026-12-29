package endpoint

import (
	"context"
	"encoding/json"
	"net/http"
	"strings"
	"time"

	"github.com/vestahq/vesta/internal/httpjson"
	"github.com/vestahq/vesta/internal/quota"
	"github.com/vestahq/vesta/internal/roles"
	"github.com/vestahq/vesta/internal/telemetry"
)

// chooseRequest is the POST /v1/vesta/choose body: the Role of the calling Client's Harness to choose a model for.
type chooseRequest struct {
	Role string `json:"role"`
	// Shape is the shape of the step the Harness is about to take, so that a Pool's step Strategy classifies it; nil
	// asks for the Role's Choice without it.
	Shape *chooseShape `json:"shape,omitempty"`
}

// chooseShape is what a Harness knows of its next step: whether it offers tools, and its context in tokens.
type chooseShape struct {
	Tools  bool `json:"tools"`
	Tokens int  `json:"tokens"`
}

// choose answers which model the calling Harness gives one of its Roles now (ADR 0013): the first member of the
// Role's Pool the Strategies keep, in the Harness's terms, with why and the members dropped, and as Current the model
// the Harness's own config gives the Role on this Host ("" when unknown), so the Harness can tell a model its user
// picked. A Model of "" means keep what the Role uses. A Role roles.json does not claim for the Client's Harness is a
// 404. Vesta calls nothing: the Harness calls the model, and reports each call to /v1/vesta/report.
func (s *Server) choose(w http.ResponseWriter, r *http.Request) {
	var req chooseRequest
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<16)).Decode(&req); err != nil || req.Role == "" {
		writeError(w, r, http.StatusBadRequest, "the body must be {\"role\": \"...\"}")
		return
	}
	harness := clientFrom(r.Context()).Harness
	cat := s.deps.Catalog.Current()
	var st *roles.StepRequest
	if req.Shape != nil {
		st = &roles.StepRequest{Shape: roles.Shape{Tools: req.Shape.Tools, Tokens: req.Shape.Tokens},
			Evidence: func(pool string) map[string]roles.MemberEvidence { return s.stepEvidence(cat, pool) }}
	}
	c, ok := roles.DecideStep(cat, s.planStates(r.Context()), harness, req.Role, st)
	if !ok {
		writeError(w, r, http.StatusNotFound, "the Cookbook claims no Role "+req.Role+" of "+harness)
		return
	}
	if s.deps.HarnessRoles != nil {
		current, _ := s.deps.HarnessRoles()
		c.Current = current[harness][req.Role]
	}
	httpjson.Write(w, http.StatusOK, c)
}

// reportRequest is the POST /v1/vesta/report body: one call a Harness made, and the Pool member it came from when
// /v1/vesta/choose chose it. A call the owner redirected (override) names the Choice it displaced in Pool and Member.
type reportRequest struct {
	Model        string `json:"model"`    // provider/model the call went to
	Pool         string `json:"pool"`     // the Pool that chose it; "" when none did
	Member       string `json:"member"`   // that Pool's member, alias or plan:model
	Why          string `json:"why"`      // the Plan's state when the Pool chose it
	Role         string `json:"role"`     // the Harness Role the call was made for; "" when unknown
	Override     string `json:"override"` // "picked" or "off" when the owner replaced Vesta's Choice; "" otherwise
	Status       int    `json:"status"`
	Outcome      string `json:"outcome"` // "ok", "error", "cancelled"
	PromptTokens int    `json:"prompt_tokens"`
	CachedTokens int    `json:"cached_tokens"`
	OutputTokens int    `json:"output_tokens"`
	TTFTMS       int64  `json:"ttft_ms"`
	DurationMS   int64  `json:"duration_ms"`
	Effort       string `json:"effort"`
	Session      string `json:"session"` // the Harness session the call belonged to, when it says
	Cwd          string `json:"cwd"`     // the directory the session ran in
}

// report records one call a Harness made, never its content: as a Step when it names its Role, and, for a Provider
// call, as a Request record with API "provider". Calls to Vesta's own models are no Request: the endpoint records those
// as it serves them.
func (s *Server) report(w http.ResponseWriter, r *http.Request) {
	var req reportRequest
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<16)).Decode(&req); err != nil || req.Model == "" {
		writeError(w, r, http.StatusBadRequest, "the body must name the model the call went to")
		return
	}
	if req.Override != "" && req.Override != telemetry.OverridePicked && req.Override != telemetry.OverrideOff {
		writeError(w, r, http.StatusBadRequest, "override must be \"picked\" or \"off\"")
		return
	}
	if !sessionFits(w, r, req.Session, req.Cwd) {
		return
	}
	now, client := time.Now(), clientFrom(r.Context())
	// A report declares its session too, so an omp that was running before its extension did (session) is placed as well.
	if req.Session != "" && req.Cwd != "" {
		if err := s.deps.Store.SetSession(client.Name, req.Session, req.Cwd, now); err != nil {
			writeError(w, r, http.StatusInternalServerError, err.Error())
			return
		}
	}
	if req.Role != "" {
		x := telemetry.Step{At: now, Host: s.deps.Host.Name, Client: client.Name, Harness: client.Harness, Role: req.Role,
			Pool: req.Pool, Member: req.Member, Model: req.Model, Override: req.Override, Outcome: req.Outcome,
			DurationMS: req.DurationMS, Session: req.Session, Cwd: req.Cwd}
		if err := s.deps.Store.AddStep(x); err != nil {
			writeError(w, r, http.StatusInternalServerError, err.Error())
			return
		}
	}
	if strings.HasPrefix(req.Model, "vesta/") {
		w.WriteHeader(http.StatusNoContent)
		return
	}
	q := telemetry.Request{
		At: now, Host: s.deps.Host.Name, RequestID: requestIDFrom(r.Context()), Recipe: req.Model, Client: client.Name,
		API: "provider", Status: req.Status, Outcome: req.Outcome, PromptTokens: req.PromptTokens,
		CachedTokens: req.CachedTokens, OutputTokens: req.OutputTokens, TTFTMS: req.TTFTMS, DurationMS: req.DurationMS,
		Effort: req.Effort, Session: req.Session, Cwd: req.Cwd,
	}
	if req.Pool != "" && req.Member != "" && req.Override == "" {
		q.Recipe, q.Pool, q.PoolReason, q.PoolWhy = req.Member, req.Pool, "first", req.Why
	}
	if err := s.deps.Store.AddRequest(q); err != nil {
		writeError(w, r, http.StatusInternalServerError, err.Error())
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// planStates is every Plan's state across the Fleet, none without PlanStates.
func (s *Server) planStates(ctx context.Context) []quota.PlanState {
	if s.deps.PlanStates == nil {
		return nil
	}
	return s.deps.PlanStates(ctx)
}
