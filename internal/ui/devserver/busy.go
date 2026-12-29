//go:build uidev

package main

import (
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/vestahq/vesta/internal/telemetry"
)

// seedBusy makes the last hour look like a Host that Harnesses lean on: Provider calls a Harness reported (some chosen
// by a Pool, some not), Local answers that Pools chose for different reasons, from several Clients, and a run of failed
// starts of coder-3d that repeats for minutes. It is the Fleet fixtures' Telemetry, so the screens that stay readable
// with a handful of rows are tried with hundreds.
func seedBusy(st *telemetry.Store, now time.Time, self string, local fakeModel, peerClient string) error {
	var all []telemetry.Request
	id := 0
	add := func(r telemetry.Request) {
		id++
		r.Host = self
		r.RequestID = fmt.Sprintf("req_%012x", r.At.UnixNano()/1000%(1<<48)+int64(id))
		all = append(all, r)
	}
	provider := func(at time.Time, i int, member, pool, why, client string) telemetry.Request {
		r := telemetry.Request{At: at, Recipe: member, Client: client, API: "provider", Status: 200, Outcome: "ok",
			PromptTokens: 6000 + (i*7919)%52000, CachedTokens: 4000 + (i*3571)%40000, OutputTokens: 150 + (i*613)%1500,
			TTFTMS: int64(900 + (i*389)%2600), DurationMS: int64(5000 + (i*1301)%26000)}
		if pool != "" {
			r.Pool, r.PoolReason, r.PoolWhy = pool, "first", why
		}
		if i%23 == 22 {
			r.Status, r.Outcome = 529, "error"
		}
		return r
	}
	// A Provider call every 40 s for 58 minutes, three in five of them chosen by the Pools.
	for i := range 87 {
		at := now.Add(-58*time.Minute + time.Duration(i)*40*time.Second)
		switch i % 5 {
		case 0, 3:
			add(provider(at, i, "max:claude-sonnet-5-5", "auto", "plan max: ahead of Pace by 14 points", "omp"))
		case 1:
			add(provider(at, i, "max:claude-opus-5-5", "default", "plan max: ahead of Pace by 14 points", "claude-code"))
		case 2:
			add(provider(at, i, "anthropic/claude-opus-5-5", "", "", "omp"))
		default:
			add(provider(at, i, "max:claude-haiku-4-5", "small", "plan max: ahead of Pace by 14 points", "omp"))
		}
	}
	// Local answers the Pools chose, with the reason each time, from omp, Claude Code and a peer's omp.
	reasons := []string{"ready", "first", "ready", "ready", "context"}
	clients := []string{"omp", "claude-code", peerClient, "omp"}
	for i := range 24 {
		base := request(now.Add(-34*time.Minute+time.Duration(i)*70*time.Second), local, i)
		base.Client = clients[i%len(clients)]
		base.Pool, base.PoolReason = []string{"auto", "default", "auto"}[i%3], reasons[i%len(reasons)]
		base.API = "chat"
		base.Shared = i%8 == 7 // served while a Group kept another Deployment on the card
		all = append(all, base)
	}
	if err := addRequests(st, all); err != nil {
		return err
	}
	if err := seedSteps(st, now, self); err != nil {
		return err
	}
	// coder-3d fails to start every 13 s for eight minutes: a Harness retries a Start that cannot fit.
	coder := fakeModels[1]
	for i := range 36 {
		at := now.Add(-27*time.Minute + time.Duration(i)*13*time.Second)
		for _, e := range []telemetry.Event{
			{At: at, Deployment: coder.stem, Recipe: coder.recipeID(), Kind: telemetry.KindRequested, Cause: "client:omp"},
			{At: at.Add(2 * time.Second), Deployment: coder.stem, Recipe: coder.recipeID(), Kind: telemetry.KindFailed, Cause: "oom",
				Detail: "out of memory loading " + coder.stem},
		} {
			e.Host = self
			if err := st.AddEvent(e); err != nil {
				return err
			}
		}
	}
	return nil
}

// seedSteps adds what omp and Claude Code reported of their Roles over the last hour, so the Pools view has the signals
// of a choice: omp's default Role mostly kept on Opus through max, with a few overrides (a /model, then /vesta off), a
// cancel and a failure retried 30 s later; its task Role on haiku with cancels and an error; and Claude Code's sonnet
// Role on inkling.
func seedSteps(st *telemetry.Store, now time.Time, self string) error {
	step := func(at time.Time, harness, role, pool, member, model, override, outcome string) telemetry.Step {
		return telemetry.Step{At: at, Host: self, Client: harness, Harness: harness, Role: role, Pool: pool, Member: member,
			Model: model, Override: override, Outcome: outcome, DurationMS: 4000}
	}
	var list []telemetry.Step
	for i := range 40 {
		at := now.Add(-55*time.Minute + time.Duration(i)*80*time.Second)
		if i == 21 {
			at = at.Add(-50 * time.Second) // the retry of step 20, 30 s after it ended
		}
		x := step(at, "omp", "default", "default", "max:claude-opus-5-5", "anthropic/claude-opus-5-5", "", "ok")
		switch {
		case i >= 30 && i < 34:
			x.Override, x.Model = telemetry.OverridePicked, "openai-codex/gpt-5-codex"
		case i >= 34 && i < 36:
			x.Override, x.Model = telemetry.OverrideOff, "anthropic/claude-sonnet-5-5"
		case i == 11:
			x.Outcome = "cancelled"
		case i == 20: // failed, and tried again within a minute
			x.Outcome = "error"
		}
		list = append(list, x)
	}
	for i := range 24 {
		at := now.Add(-50*time.Minute + time.Duration(i)*110*time.Second)
		x := step(at, "omp", "task", "small", "max:claude-haiku-4-5", "anthropic/claude-haiku-4-5", "", "ok")
		switch i {
		case 3, 4, 15:
			x.Outcome = "cancelled"
		case 9:
			x.Outcome = "error"
		}
		list = append(list, x)
	}
	for i := range 12 {
		at := now.Add(-40*time.Minute + time.Duration(i)*3*time.Minute)
		list = append(list, step(at, "claude-code", "sonnet", "auto", "inkling", "vesta/inkling", "", "ok"))
	}
	slices.SortStableFunc(list, func(a, b telemetry.Step) int { return a.At.Compare(b.At) })
	for _, x := range list {
		if err := st.AddStep(x); err != nil {
			return err
		}
	}
	return nil
}

// omp's sessions of the fixture's days run in these folders, the first ones the most.
var ompFolders = []string{"/home/dev/src/atlas", "/home/dev/src/atlas", "/home/dev/worktrees/atlas/login-form", "/home/dev/src/atlas",
	"/home/dev/src/atlas", "/home/dev/src/site", "/home/dev/src/atlas", "/home/dev/worktrees/atlas/search-index", "/home/dev/src/atlas", "/home/dev/src/notes"}

// seat gives an omp request the session and folder omp declares: a session lasts half an hour, and every ninth call is
// one of a session omp declares nothing for (it names a conversation's title so).
func seat(r *telemetry.Request, i int) {
	if r.Client != "omp" && !strings.HasSuffix(r.Client, "/omp") {
		return
	}
	half := r.At.Unix() / 1800
	r.Session = fmt.Sprintf("01a2%04x-0000-7000-8000-%012x", half&0xffff, half*int64(1+len(r.Client)))
	if i%9 != 8 {
		r.Cwd = ompFolders[int(half*3+int64(len(r.Client)))%len(ompFolders)]
	}
}

// addRequests records list oldest first, so the ids Recent requests orders by follow the times.
func addRequests(st *telemetry.Store, list []telemetry.Request) error {
	slices.SortStableFunc(list, func(a, b telemetry.Request) int { return a.At.Compare(b.At) })
	for i, r := range list {
		seat(&r, i)
		if err := st.AddRequest(r); err != nil {
			return err
		}
	}
	return nil
}

// seedBusyPeer is seedBusy for the peer: Provider calls its own Harnesses reported and a few Local answers a Pool chose.
func seedBusyPeer(st *telemetry.Store, now time.Time, stem string) error {
	var list []telemetry.Request
	for i := range 30 {
		at := now.Add(-55*time.Minute + time.Duration(i)*100*time.Second)
		r := telemetry.Request{At: at, Host: peerHost, Client: "omp", API: "provider", Status: 200, Outcome: "ok",
			Recipe: "max:claude-sonnet-5-5", Pool: "auto", PoolReason: "first", PoolWhy: "plan max: ahead of Pace by 14 points",
			PromptTokens: 9000 + (i*4421)%30000, CachedTokens: 8000 + (i*911)%20000, OutputTokens: 200 + (i*307)%900,
			TTFTMS: int64(1100 + (i*251)%1900), DurationMS: int64(6000 + (i*997)%15000),
			RequestID: fmt.Sprintf("req_%012x", at.UnixNano()/1000%(1<<48)+int64(i))}
		list = append(list, r)
	}
	for i := range 8 {
		at := now.Add(-20*time.Minute + time.Duration(i)*90*time.Second)
		list = append(list, telemetry.Request{At: at, Host: peerHost, Deployment: stem, Recipe: peerCard + "/" + stem,
			Client: "omp", API: "chat", Status: 200, Outcome: "ok", Pool: "small", PoolReason: "ready",
			PromptTokens: 700, OutputTokens: 240, TTFTMS: 160, DurationMS: 2100, PrefillTPS: 2100, DecodeTPS: 129 + float64(i%3),
			RequestID: fmt.Sprintf("req_%012x", at.UnixNano()/1000%(1<<48)+int64(900+i))})
	}
	return addRequests(st, list)
}
