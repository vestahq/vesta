package main

import (
	"bytes"
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/vestahq/vesta/internal/control"
	"github.com/vestahq/vesta/internal/cookbook"
	"github.com/vestahq/vesta/internal/explain"
	"github.com/vestahq/vesta/internal/telemetry"
)

func TestPrintPoolLabelsItsColumnsAndShowsWindowsAsTheCookbookNamesThem(t *testing.T) {
	var out bytes.Buffer
	printPool(&out, control.PoolReport{Name: "auto", Members: []control.PoolMember{
		{Alias: "qwen", Host: "vicuna", Recipe: "r", Ctx: 150000, DecodeTPS: 59, Requests: map[string]int{"ready": 1168, "first": 10}, Loads: 55},
		{Alias: "inkling", Host: "alpaca", Recipe: "r", Ctx: 262144, Vision: true, Requests: map[string]int{"context": 3}},
		{Alias: "qwen4-3090", Host: "vicuna", Recipe: "r", Ctx: 262144, DecodeTPS: 67, CannotStart: "not installed"},
		{Alias: "qwen4-4060"},
		{Alias: "max:claude-opus-5-5", Plan: "max", Calls: 215, Tokens: 47_700_000, DurationMS: 1_232_000},
	}, Avoidable: map[string]int{"omp": 41, "pi": 1}, Advice: []string{"qwen4-3090 cannot start on vicuna: not installed"}})
	got := out.String()
	for _, want := range []string{
		"ALIAS", "READY  FIRST  CONTEXT  LOADS", "150k", "256k", "59 tok/s", "unmeasured", "cannot start (see advice)",
		"no Host", "plan max", "called by Harnesses: 215 calls, 47.7M tokens, 20m32s", "switches it would have avoided: 42 (omp 41, pi 1)",
		"  advice: qwen4-3090 cannot start",
	} {
		if !strings.Contains(got, want) {
			t.Errorf("pool output lacks %q:\n%s", want, got)
		}
	}
	for _, l := range strings.Split(got, "\n") {
		if l != strings.TrimRight(l, " ") || utf8.RuneCountInString(l) > maxCols {
			t.Errorf("line %q has trailing blanks or passes %d columns", l, maxCols)
		}
	}
}

func TestPrintPoolSaysAPoolGoesByItsOrder(t *testing.T) {
	var out bytes.Buffer
	rep := control.PoolReport{Name: "local-smart", Order: true, Members: []control.PoolMember{{Alias: "flash", Host: "alpaca", Recipe: "r"}}, Avoidable: map[string]int{}}
	printPool(&out, rep)
	if got := out.String(); !strings.Contains(got, "order Strategy: the first member that can answer") || strings.Contains(got, "would have avoided") {
		t.Errorf("a Pool in order:\n%s", got)
	}
	rep.Order, rep.Fleet = false, true
	out.Reset()
	printPool(&out, rep)
	if got := out.String(); !strings.Contains(got, "fleet Strategy: the first loaded member in the list") || !strings.Contains(got, "would have avoided: 0") {
		t.Errorf("a Pool across the Fleet:\n%s", got)
	}
	rep.Fleet = false
	out.Reset()
	printPool(&out, rep)
	if got := out.String(); strings.Contains(got, "order Strategy") || strings.Contains(got, "fleet Strategy") || !strings.Contains(got, "would have avoided: 0") {
		t.Errorf("a Pool without it:\n%s", got)
	}
}

func TestPrintPoolShowsTheSignalsOfTheMembersThatHaveAnyAndEachRolesKeptShare(t *testing.T) {
	var out bytes.Buffer
	printPool(&out, control.PoolReport{Name: "default", Members: []control.PoolMember{
		{Alias: "max:claude-opus-5-5", Plan: "max", Signals: telemetry.Signals{Steps: 40, Overrides: 6, Cancels: 3, Retries: 2, Errors: 1}},
		{Alias: "inkling", Host: "alpaca", Recipe: "r", Requests: map[string]int{}},
	}, Kept: []control.RoleShare{
		{Harness: "omp", Role: "default", Steps: 60, Kept: 50, Share: 50.0 / 60},
		{Harness: "omp", Role: "plan"},
	}})
	got := out.String()
	for _, want := range []string{
		"MEMBER", "STEPS  OVERRIDES  CANCELS  RETRIES  ERRORS", "max:claude-opus-5-5     40          6        3        2       1",
		"kept, omp default: 83% of 60 steps in 7 days", "kept, omp plan: no steps in 7 days",
	} {
		if !strings.Contains(got, want) {
			t.Errorf("pool output lacks %q:\n%s", want, got)
		}
	}
	if strings.Count(got, "inkling") != 1 {
		t.Errorf("a member with no steps has a row in the signals table:\n%s", got)
	}
	for _, l := range strings.Split(got, "\n") {
		if l != strings.TrimRight(l, " ") || utf8.RuneCountInString(l) > maxCols {
			t.Errorf("line %q has trailing blanks or passes %d columns", l, maxCols)
		}
	}
	out.Reset()
	printPool(&out, control.PoolReport{Name: "idle", Members: []control.PoolMember{{Alias: "inkling"}}})
	if !strings.Contains(out.String(), "no steps reported on its members") {
		t.Errorf("a Pool with no steps says so:\n%s", out.String())
	}
}

// explainReply is the answer for the card a game holds: inkling dropped, glimmer on a peer answering twice over (it is
// ready, and when its peer says no, it would load), and a Provider member kept off by Pace.
func explainReply() explain.Reply {
	return explain.Reply{Host: "dev", At: "2026-12-22T01:58:03Z", Pool: "auto", Kind: "pool", Scope: "fleet",
		Needs:  explain.Needs{Tokens: 158192, Tools: true, Class: "tool-long"},
		Unused: []string{"effort"},
		Endpoint: explain.Endpoint{
			Winner: &explain.Step{Member: "glimmer", Host: "dev-peer", Reason: "ready", Forward: true},
			Order: []explain.Step{{Member: "glimmer", Host: "dev-peer", Reason: "ready", Forward: true},
				{Member: "glimmer", Host: "dev-peer", Reason: "first", Forward: true, Load: true}},
		},
		Choice: &explain.Choice{Harness: "omp", Role: "plan", Member: "glimmer", Model: "vesta/glimmer", Why: "a Fleet model",
			Skipped: []explain.Skip{{Member: "max:claude-sonnet-5-5", Why: "plan max: ahead of Pace by 14 points"}}},
		Members: []explain.Member{
			{Member: "inkling", Kind: "alias", Host: "dev", Recipe: "inkling-2-mini-256k", Standing: "dropped", DroppedBy: "fits",
				Checks: []explain.Check{
					{ID: "context", Strategy: "Context", Verdict: "pass", Why: "158k tokens of 256k"},
					{ID: "fits", Strategy: "Fits", Verdict: "fail", Why: "something outside Vesta holds this Host's card (what-if) and a very long explanation follows so that the line has to wrap onto another one"},
				}},
			{Member: "glimmer", Kind: "alias", Host: "dev-peer", Standing: "winner", Checks: []explain.Check{
				{ID: "fits", Strategy: "Fits", Verdict: "unknown", Why: "dev-peer decides when it arrives", Source: "dev-peer"},
				{ID: "ready_on_peer", Strategy: "Ready on a peer", Verdict: "prefer", Why: "Ready on dev-peer"},
			}},
			{Member: "claude-sonnet-5-5", Kind: "provider", Plan: "max", Standing: "dropped", DroppedBy: "pace",
				Checks: []explain.Check{{ID: "pace", Strategy: "Pace", Verdict: "fail", Why: "plan max: ahead of Pace by 14 points"}}},
		},
		Peers: []explain.PeerRead{{Host: "dev-peer", Asked: []string{"ps", "status"}, Answered: true, AgeMS: 400}},
		Notes: []string{"tokens are the shape's"},
	}
}

func TestPrintExplainSaysTheAnswerThenEachMemberWithItsChecks(t *testing.T) {
	var out bytes.Buffer
	yes := true
	printExplain(&out, explainReply(), &explain.WhatIf{CardTaken: true, Members: map[string]explain.MemberState{"glimmer": {Loaded: &yes}}})
	got := out.String()
	for _, want := range []string{
		"auto, a Pool, on dev at ", "request: 158k tokens, tools, no image, step class tool-long",
		"what if: something else holds this Host's card; glimmer is loaded",
		"answer: glimmer on dev-peer, forwarded there (ready: it holds its card)",
		"then:   glimmer on dev-peer, forwarded there (first: the first in order that fits; it would load)",
		"choice: omp Role plan uses vesta/glimmer: a Fleet model", "  skipped max:claude-sonnet-5-5: plan max: ahead of Pace",
		" 1  inkling [dropped by fits] on dev, recipe inkling-2-mini-256k",
		" 3  claude-sonnet-5-5 [dropped by pace] Provider model through plan max",
		"      fail    Fits             something outside Vesta holds",
		"      unknown Fits             dev-peer decides when it arrives (said by dev-peer)",
		"      prefer  Ready on a peer  Ready on dev-peer",
		"peer dev-peer: asked ps, status; answered, state 400 ms old", "no rule reads: effort", "note: tokens are the shape's",
		"Nothing was started or loaded",
	} {
		if !strings.Contains(got, want) {
			t.Errorf("explain output lacks %q:\n%s", want, got)
		}
	}
	for _, l := range strings.Split(got, "\n") {
		if l != strings.TrimRight(l, " ") || utf8.RuneCountInString(l) > maxCols {
			t.Errorf("line %q has trailing blanks or passes %d columns", l, maxCols)
		}
	}
}

func TestPrintExplainSaysWhatARefusedRequestWouldGet(t *testing.T) {
	var out bytes.Buffer
	r := explainReply()
	r.Endpoint = explain.Endpoint{Error: &explain.Error{Status: 400, Text: `pool "auto": no member takes images`}}
	printExplain(&out, r, nil)
	if want := `answer: none; a request would get 400: pool "auto": no member takes images`; !strings.Contains(out.String(), want) {
		t.Errorf("output lacks %q:\n%s", want, out.String())
	}
}

// The flags become the request's fields: the model may stand before or after them, --local reads this Host alone, and
// each what-if flag sets its member's state.
func TestPoolsExplainSendsTheRequestTheFlagsDescribe(t *testing.T) {
	var got explain.Request
	fakeControl(t, map[string]http.HandlerFunc{
		"POST /pools/explain": func(w http.ResponseWriter, r *http.Request) {
			if err := json.NewDecoder(r.Body).Decode(&got); err != nil {
				t.Error(err)
			}
			_ = json.NewEncoder(w).Encode(explainReply())
		},
	})
	file := filepath.Join(t.TempDir(), "pool.json")
	if err := os.WriteFile(file, []byte(`{"members": ["glimmer", "inkling"], "strategies": ["step?"]}`), 0o600); err != nil {
		t.Fatal(err)
	}
	var out bytes.Buffer
	args := []string{"--prompt-tokens", "150000", "auto", "--reply-tokens=8192", "--images", "1", "--tools", "--effort", "high",
		"--harness", "omp", "--role", "plan", "--local", "--fresh", "--card-taken", "--loaded", "inkling,glimmer", "--unloaded", "coder-3d",
		"--host-down", "glimmer", "--over-pace", "max:claude-sonnet-5-5", "--group-partner-loaded", "inkling", "--pool-file", file}
	if err := runPoolsExplain(args, &out); err != nil {
		t.Fatal(err)
	}
	yes, no := true, false
	want := explain.Request{
		Model:  "auto",
		Shape:  explain.Shape{PromptTokens: 150000, ReplyTokens: 8192, Images: 1, Tools: true, Effort: "high"},
		Client: explain.Client{Harness: "omp", Role: "plan"},
		Pool:   &cookbook.Pool{Members: []cookbook.PoolMember{{Alias: "glimmer"}, {Alias: "inkling"}}, Strategies: []string{"step?"}},
		Fleet:  &no, Fresh: true,
		WhatIf: &explain.WhatIf{CardTaken: true, Members: map[string]explain.MemberState{
			"inkling":               {Loaded: &yes, GroupPartnerLoaded: true},
			"glimmer":               {Loaded: &yes, HostDown: true},
			"coder-3d":              {Loaded: &no},
			"max:claude-sonnet-5-5": {PlanOverPace: true},
		}},
	}
	if !reflect.DeepEqual(got, want) {
		gj, _ := json.Marshal(got)
		wj, _ := json.Marshal(want)
		t.Errorf("request\n got %s\nwant %s", gj, wj)
	}
	if !strings.Contains(out.String(), "answer: glimmer on dev-peer") {
		t.Errorf("output lacks the answer:\n%s", out.String())
	}
}

func TestPoolsExplainRefusesWhatItCannotAskAndPrintsTheReplyAsJSON(t *testing.T) {
	fakeControl(t, map[string]http.HandlerFunc{
		"POST /pools/explain": func(w http.ResponseWriter, _ *http.Request) { _ = json.NewEncoder(w).Encode(explainReply()) },
	})
	for _, args := range [][]string{nil, {"auto", "inkling"}, {"auto", "--nope"}, {"auto", "--loaded", "x", "--unloaded", "x"}, {"auto", "--pool-file", "/nonexistent/pool.json"}} {
		var out bytes.Buffer
		err := runPoolsExplain(args, &out)
		if err == nil || out.Len() != 0 {
			t.Errorf("%q: err %v, output %q; want an error and no output", args, err, out.String())
		}
	}
	jsonOut = true
	defer func() { jsonOut = false }()
	var out bytes.Buffer
	if err := runPoolsExplain([]string{"auto"}, &out); err != nil {
		t.Fatal(err)
	}
	var back explain.Reply
	if err := json.Unmarshal(out.Bytes(), &back); err != nil || back.Pool != "auto" || back.Endpoint.Winner == nil {
		t.Errorf("--json printed %q (%v), not the reply", out.String(), err)
	}
}
