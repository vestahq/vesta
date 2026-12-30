package main

import (
	"bytes"
	"cmp"
	"flag"
	"fmt"
	"io"
	"maps"
	"net/http"
	"net/url"
	"os"
	"slices"
	"strings"
	"text/tabwriter"
	"time"
	"unicode/utf8"

	"github.com/vestahq/vesta/internal/control"
	"github.com/vestahq/vesta/internal/cookbook"
	"github.com/vestahq/vesta/internal/duration"
	"github.com/vestahq/vesta/internal/explain"
	"github.com/vestahq/vesta/internal/strictjson"
)

func init() {
	commands["pools"] = command{usage: poolsUsage, json: true, run: runPools, flags: func(sub string) *flag.FlagSet {
		if sub == "explain" {
			fs, _ := explainFlags()
			return fs
		}
		fs, _ := poolsFlags()
		return fs
	}}
}

const poolsUsage = `pools [--since 30d]
pools explain MODEL [--prompt-tokens N] [--reply-tokens N] [--images N] [--tools] [--effort LEVEL] [--harness H] [--role R] [--client NAME] [--pool-file FILE] [--local] [--fresh] [--card-taken] [--loaded M,...] [--unloaded M,...] [--host-down M,...] [--over-pace M,...] [--group-partner-loaded M,...]`

// poolsFlags defines the flags of pools. The daemon's default window is 30d, so the flag's default is empty.
func poolsFlags() (fs *flag.FlagSet, since *string) {
	fs = newFlagSet("pools")
	since = fs.String("since", "", "report the last `WINDOW`: days as 7d or a duration as 12h (default 30d)")
	return fs, since
}

// runPools prints each Pool across the Fleet over a window (GET /pools?fleet=1&since=), then the peers that did not
// answer. --since takes days as 7d or a duration as 12h; the daemon's default is 30d. --json prints the reply as is.
// "pools explain" is the dry run of a request (runPoolsExplain).
func runPools(args []string, out io.Writer) error {
	if len(args) > 0 && args[0] == "explain" {
		return runPoolsExplain(args[1:], out)
	}
	fs, since := poolsFlags()
	if err := fs.Parse(args); err != nil {
		return usageWhy("pools", "", err.Error())
	}
	if fs.NArg() != 0 {
		return usageWhy("pools", "", fmt.Sprintf("unexpected arguments %q", fs.Args()))
	}
	path := "/pools?fleet=1"
	if *since != "" {
		if err := checkSince(*since); err != nil {
			return err
		}
		path += "&since=" + url.QueryEscape(*since)
	}
	var reply control.PoolsReply
	if err := call(http.MethodGet, path, nil, &reply); err != nil {
		return err
	}
	if jsonOut {
		return printJSON(out, reply)
	}
	if len(reply.Pools) == 0 {
		fmt.Fprintln(out, "no Pools: the Cookbook has no vesta/pools.json")
		return nil
	}
	fmt.Fprintf(out, "last %s\n", reply.Window)
	printWrapped(out, "", "  ", poolLegend)
	fmt.Fprintln(out)
	for i, rep := range reply.Pools {
		if i > 0 {
			fmt.Fprintln(out)
		}
		printPool(out, rep)
	}
	if len(reply.Unreachable) > 0 {
		fmt.Fprintln(out, "\nnot reached: "+control.JoinUnreached(reply.Unreachable))
	}
	return nil
}

// poolReasons are the reasons a Pool chose a member, in the order printPool shows their counts: READY, FIRST and
// CONTEXT columns.
var poolReasons = []string{"ready", "first", "context"}

// poolLegend says what the request columns of a Pool's table count.
const poolLegend = "READY, FIRST and CONTEXT count the Pool's requests each member answered, by why the Pool chose it: " +
	"ready (it held its card), first (the first in order that fit; it loaded), context (the most context). " +
	"LOADS counts the times it became ready, whoever asked. A plan row shows the calls Harnesses made to it instead; " +
	"\"no Host\" means no Host the report reached serves the alias. " +
	"STEPS counts the calls Harnesses made on a member for a Role; OVERRIDES the steps where the owner put another model " +
	"in its place (/model, --model, /vesta off); CANCELS and ERRORS the steps that ended so; RETRIES the cancelled or " +
	"failed ones tried again within a minute. KEPT is each Role's share of its last 7 days' steps that Vesta chose " +
	"and the owner kept: not overridden, cancelled or retried."

// printPool writes the Pool's name, a table with a row per member in order, the switches it would have avoided by
// client (most first), then its advice.
func printPool(out io.Writer, rep control.PoolReport) {
	fmt.Fprintln(out, rep.Name)
	var table bytes.Buffer
	tw := tabwriter.NewWriter(&table, 0, 0, 2, ' ', 0)
	fmt.Fprintln(tw, "  #\tALIAS\tHOST\tINPUT\tWINDOW\tDECODE\tREADY\tFIRST\tCONTEXT\tLOADS")
	notes := make([]string, len(rep.Members)) // what goes under a row: no room for it within maxCols
	for i, m := range rep.Members {
		cells := make([]string, 10)
		cells[0], cells[1] = fmt.Sprintf("  %d", i+1), m.Alias
		switch {
		case m.Plan != "":
			cells[2] = "plan " + m.Plan
			notes[i] = fmt.Sprintf("called by Harnesses: %d calls, %s tokens, %s", m.Calls, fmtTokens(m.Tokens),
				duration.Short(time.Duration(m.DurationMS)*time.Millisecond))
		case m.Recipe == "":
			cells[2] = "no Host"
		default:
			cells[2], cells[3], cells[4] = m.Host, "text", fmtCtx(m.Ctx)
			if m.Vision {
				cells[3] = "vision"
			}
			cells[5] = "unmeasured"
			if m.DecodeTPS > 0 {
				cells[5] = fmt.Sprintf("%.0f tok/s", m.DecodeTPS)
			}
			for j, r := range poolReasons {
				cells[6+j] = fmt.Sprint(m.Requests[r])
			}
			cells[9] = fmt.Sprint(m.Loads)
			if m.CannotStart != "" {
				notes[i] = "cannot start (see advice)"
			}
		}
		fmt.Fprintln(tw, strings.Join(cells, "\t"))
	}
	_ = tw.Flush()
	for i, line := range strings.Split(strings.TrimRight(table.String(), "\n"), "\n") {
		fmt.Fprintln(out, strings.TrimRight(line, " "))
		if i > 0 && notes[i-1] != "" {
			fmt.Fprintln(out, "     "+notes[i-1])
		}
		if i > 0 {
			for _, e := range rep.Members[i-1].Exams {
				printWrapped(out, fmt.Sprintf("     exam, Role %s: %s: ", e.Role, e.Status), "       ", e.Why)
			}
		}
	}
	printSignals(out, rep)
	if rep.Order {
		printWrapped(out, "  ", "    ", "order Strategy: the first member that can answer does, even when a later one is loaded")
	}
	if rep.Fleet {
		printWrapped(out, "  ", "    ", "fleet Strategy: the first loaded member in the list answers, on whichever Host it is")
	}
	printStep(out, rep)
	total, byClient := 0, make([]string, 0, len(rep.Avoidable))
	for _, c := range slices.SortedFunc(maps.Keys(rep.Avoidable), func(a, b string) int {
		return cmp.Or(cmp.Compare(rep.Avoidable[b], rep.Avoidable[a]), cmp.Compare(a, b))
	}) {
		total += rep.Avoidable[c]
		byClient = append(byClient, fmt.Sprintf("%s %d", c, rep.Avoidable[c]))
	}
	if !rep.Order { // with its order ahead of the loaded member, a Pool avoids no switch
		line := fmt.Sprintf("switches it would have avoided: %d", total)
		if total > 0 {
			line += " (" + strings.Join(byClient, ", ") + ")"
		}
		printWrapped(out, "  ", "    ", line)
	}
	for _, k := range rep.Kept {
		printWrapped(out, "  ", "    ", keptLine(k))
	}
	for _, a := range rep.Advice {
		printWrapped(out, "  advice: ", "    ", a)
	}
}

// printSignals writes what the Harnesses' steps said of each member that has any: a table of steps, overrides, cancels,
// retries and errors over the window, in the Pool's order.
func printSignals(out io.Writer, rep control.PoolReport) {
	var table bytes.Buffer
	tw := tabwriter.NewWriter(&table, 0, 0, 2, ' ', tabwriter.AlignRight)
	fmt.Fprintln(tw, "  #\tMEMBER\tSTEPS\tOVERRIDES\tCANCELS\tRETRIES\tERRORS\t")
	found := false
	for i, m := range rep.Members {
		g := m.Signals
		if g.Steps+g.Overrides == 0 {
			continue
		}
		found = true
		fmt.Fprintf(tw, "  %d\t%s\t%d\t%d\t%d\t%d\t%d\t\n", i+1, m.Alias, g.Steps, g.Overrides, g.Cancels, g.Retries, g.Errors)
	}
	if !found {
		printWrapped(out, "  ", "    ", "no steps reported on its members")
		return
	}
	_ = tw.Flush()
	for _, line := range strings.Split(strings.TrimRight(table.String(), "\n"), "\n") {
		fmt.Fprintln(out, strings.TrimRight(line, " "))
	}
}

// keptLine says what share of a Role's steps over the last 7 days Vesta chose and the owner kept.
func keptLine(k control.RoleShare) string {
	if k.Steps == 0 {
		return fmt.Sprintf("kept, %s %s: no steps in 7 days", k.Harness, k.Role)
	}
	return fmt.Sprintf("kept, %s %s: %.0f%% of %d steps in 7 days", k.Harness, k.Role, k.Share*100, k.Steps)
}

// stepClasses are the step Strategy's classes in the order printStep shows them.
var stepClasses = []string{"tool-short", "tool-long", "reply-short", "reply-long"}

// printStep writes what the Pool's step Strategy did: its setting, the evidence it holds per member and class (fit,
// unfit, unknown), and per class the requests it saw, those it dropped a member from (or would have, in shadow) and
// how the two groups ended. Nothing for a Pool without it.
func printStep(out io.Writer, rep control.PoolReport) {
	st := rep.Step
	if st == nil {
		return
	}
	printWrapped(out, "  ", "    ", fmt.Sprintf("step Strategy: %s; a group counts with %d judged pairs; a member with no evidence is %s",
		map[string]string{"on": "on", "shadow": "shadow (records what it would drop, drops nothing)"}[st.Mode], st.MinVerdicts, st.Unknown))
	var table bytes.Buffer
	tw := tabwriter.NewWriter(&table, 0, 0, 2, ' ', 0)
	fmt.Fprintln(tw, "  #\tMEMBER\t"+strings.ToUpper(strings.Join(stepClasses, "\t")))
	for i, m := range rep.Members {
		cells := []string{fmt.Sprintf("  %d", i+1), m.Alias}
		for _, c := range stepClasses {
			cells = append(cells, st.Evidence[m.Alias][c])
		}
		fmt.Fprintln(tw, strings.Join(cells, "\t"))
	}
	_ = tw.Flush()
	for _, line := range strings.Split(strings.TrimRight(table.String(), "\n"), "\n") {
		fmt.Fprintln(out, strings.TrimRight(line, " "))
	}
	if len(st.Classes) == 0 {
		printWrapped(out, "  ", "    ", "no request carried a class in the window")
		return
	}
	for _, u := range st.Classes {
		printWrapped(out, "  ", "    ", fmt.Sprintf("%s: %d requests, %d rerouted; ended ok/error/cancelled: all %d/%d/%d, rerouted %d/%d/%d",
			u.Class, u.Requests, u.Rerouted, u.OK, u.Errors, u.Cancelled, u.ReOK, u.ReErrors, u.ReCancels))
	}
}

// explainOpts holds what the flags of pools explain say.
type explainOpts struct {
	promptTokens, replyTokens, images int
	tools, local, fresh, cardTaken    bool
	effort, harness, role, client     string
	poolFile                          string
	loaded, unloaded, hostDown        names
	overPace, groupPartnerLoaded      names
}

// names is a flag that takes member names, comma separated or repeated.
type names []string

func (n *names) String() string { return strings.Join(*n, ",") }

func (n *names) Set(v string) error {
	for _, name := range strings.Split(v, ",") {
		if name = strings.TrimSpace(name); name != "" {
			*n = append(*n, name)
		}
	}
	return nil
}

// explainFlags defines the flags of pools explain.
func explainFlags() (fs *flag.FlagSet, o *explainOpts) {
	fs = newFlagSet("pools explain")
	o = &explainOpts{}
	fs.IntVar(&o.promptTokens, "prompt-tokens", 0, "the request's prompt size in `TOKENS`")
	fs.IntVar(&o.replyTokens, "reply-tokens", 0, "the reply the request leaves room for, in `TOKENS`")
	fs.IntVar(&o.images, "images", 0, "the request carries `COUNT` images")
	fs.BoolVar(&o.tools, "tools", false, "the request offers tools")
	fs.StringVar(&o.effort, "effort", "", "the reasoning `LEVEL` it asks for (no rule reads it yet; the output says so)")
	fs.StringVar(&o.harness, "harness", "", "the `HARNESS` that asks (omp, claude-code, codex...)")
	fs.StringVar(&o.role, "role", "", "the `ROLE` of that Harness; the output then also says the Role's choice (needs --harness or --client)")
	fs.StringVar(&o.client, "client", "", "ask as the Client `NAME`, a known Client: its Harness is used")
	fs.StringVar(&o.poolFile, "pool-file", "", "decide over the Pool in this `FILE` (the JSON of one entry of pools.json) in place of the Cookbook's entry for MODEL")
	fs.BoolVar(&o.local, "local", false, "read this Host alone: no peer is asked")
	fs.BoolVar(&o.fresh, "fresh", false, "ask the peers again now, not the state a request would read (5 s old at most for what runs, 10 s for lost cards)")
	fs.BoolVar(&o.cardTaken, "card-taken", false, "what if a game or another app held this Host's card: no member that is not loaded fits it")
	fs.Var(&o.loaded, "loaded", "what if these `MEMBERS` held their Host's card, ready (comma separated or repeated)")
	fs.Var(&o.unloaded, "unloaded", "what if these `MEMBERS` did not hold it")
	fs.Var(&o.hostDown, "host-down", "what if the Host that serves these `MEMBERS` could not take an engine")
	fs.Var(&o.overPace, "over-pace", "what if the Plan of these Provider `MEMBERS` (plan:model) were ahead of Pace")
	fs.Var(&o.groupPartnerLoaded, "group-partner-loaded", "what if the rest of the Group of these `MEMBERS` were loaded with them")
	return fs, o
}

// request is the POST /pools/explain body the flags describe for model.
func (o *explainOpts) request(model string) (explain.Request, error) {
	req := explain.Request{
		Model:  model,
		Shape:  explain.Shape{PromptTokens: o.promptTokens, ReplyTokens: o.replyTokens, Images: o.images, Tools: o.tools, Effort: o.effort},
		Client: explain.Client{Harness: o.harness, Role: o.role, Name: o.client},
		Fresh:  o.fresh,
	}
	if o.local {
		no := false
		req.Fleet = &no
	}
	if o.poolFile != "" {
		b, err := os.ReadFile(o.poolFile)
		if err != nil {
			return req, err
		}
		var p cookbook.Pool
		if err := strictjson.Decode(b, &p); err != nil {
			return req, fmt.Errorf("%s is not a Pool: %w: %w", o.poolFile, err, errUsage)
		}
		req.Pool = &p
	}
	w := &explain.WhatIf{CardTaken: o.cardTaken, Members: map[string]explain.MemberState{}}
	set := func(list names, change func(*explain.MemberState)) {
		for _, name := range list {
			m := w.Members[name]
			change(&m)
			w.Members[name] = m
		}
	}
	yes, no := true, false
	set(o.loaded, func(m *explain.MemberState) { m.Loaded = &yes })
	set(o.unloaded, func(m *explain.MemberState) { m.Loaded = &no })
	set(o.hostDown, func(m *explain.MemberState) { m.HostDown = true })
	set(o.overPace, func(m *explain.MemberState) { m.PlanOverPace = true })
	set(o.groupPartnerLoaded, func(m *explain.MemberState) { m.GroupPartnerLoaded = true })
	for _, name := range o.loaded {
		if slices.Contains(o.unloaded, name) {
			return req, usageWhy("pools", "explain", fmt.Sprintf("%s is in both --loaded and --unloaded", name))
		}
	}
	if w.CardTaken || len(w.Members) > 0 {
		req.WhatIf = w
	}
	return req, nil
}

// runPoolsExplain asks the Host where a request of a given shape would go now (POST /pools/explain) and prints the
// answer, then each member with its checks. It starts and loads nothing. --json prints the reply as is.
func runPoolsExplain(args []string, out io.Writer) error {
	fs, o := explainFlags()
	var models []string
	for rest := args; ; {
		if err := fs.Parse(rest); err != nil {
			return usageWhy("pools", "explain", err.Error())
		}
		if fs.NArg() == 0 {
			break
		}
		models, rest = append(models, fs.Arg(0)), fs.Args()[1:]
	}
	if len(models) != 1 {
		return usageWhy("pools", "explain", "give one MODEL: a Pool, an Alias or a recipe")
	}
	req, err := o.request(models[0])
	if err != nil {
		return err
	}
	var reply explain.Reply
	if err := call(http.MethodPost, "/pools/explain", req, &reply); err != nil {
		return err
	}
	if jsonOut {
		return printJSON(out, reply)
	}
	printExplain(out, reply, req.WhatIf)
	return nil
}

// explainLegend says what the verdicts of a check mean.
const explainLegend = "pass: the member takes the request. fail: it drops out. prefer: it goes first. info: the check does not decide " +
	"here. unknown: only another Host can say. Nothing was started or loaded: this is a dry run."

// explainReasons say why the endpoint would answer with a member, as the Request record keeps it.
var explainReasons = map[string]string{
	"ready":   "it holds its card",
	"first":   "the first in order that fits",
	"context": "the most context, since none has enough",
}

// printExplain writes what a request would do: the shape the decision read, the answer and the order of fallbacks,
// the Role's choice when there is one, then each member in the Pool's order with every check made of it.
func printExplain(out io.Writer, r explain.Reply, w *explain.WhatIf) {
	kind := map[string]string{"pool": "a Pool", "alias": "an Alias", "recipe": "a recipe"}[r.Kind]
	scope := "reading the Fleet"
	if r.Scope == explain.ScopeLocal {
		scope = "this Host alone"
	}
	at := time.Time{}
	if t, err := time.Parse(time.RFC3339, r.At); err == nil {
		at = t
	}
	printWrapped(out, "", "  ", fmt.Sprintf("%s, %s, on %s at %s, %s", r.Pool, kind, r.Host, fmtTime(at), scope))
	needs := []string{fmtTokens(r.Needs.Tokens) + " tokens"}
	needs = append(needs, map[bool]string{true: "tools", false: "no tools"}[r.Needs.Tools],
		map[bool]string{true: "with images", false: "no image"}[r.Needs.Images], "step class "+r.Needs.Class)
	printWrapped(out, "request: ", "  ", strings.Join(needs, ", "))
	if w != nil {
		printWrapped(out, "what if: ", "  ", whatIfText(w))
	}
	fmt.Fprintln(out)

	switch {
	case r.Endpoint.Winner != nil:
		printWrapped(out, "answer: ", "  ", stepText(*r.Endpoint.Winner))
		for _, next := range r.Endpoint.Order[1:] {
			printWrapped(out, "then:   ", "  ", stepText(next))
		}
	case r.Endpoint.Error != nil:
		printWrapped(out, "answer: ", "  ", fmt.Sprintf("none; a request would get %d: %s", r.Endpoint.Error.Status, r.Endpoint.Error.Text))
	default:
		printWrapped(out, "answer: ", "  ", "none")
	}
	if c := r.Choice; c != nil {
		line := fmt.Sprintf("%s Role %s uses %s", c.Harness, c.Role, cmp.Or(c.Model, "no member: the Strategies drop every one"))
		if c.Why != "" {
			line += ": " + c.Why
		}
		printWrapped(out, "choice: ", "  ", line)
		for _, s := range c.Skipped {
			printWrapped(out, "  skipped ", "    ", s.Member+": "+s.Why)
		}
	}

	strategyW := 0
	for _, m := range r.Members {
		for _, c := range m.Checks {
			strategyW = max(strategyW, utf8.RuneCountInString(c.Strategy))
		}
	}
	fmt.Fprintln(out, "\nmembers, in the Pool's order")
	for i, m := range r.Members {
		printWrapped(out, fmt.Sprintf("%2d  ", i+1), "    ", memberText(m))
		for _, c := range m.Checks {
			why := c.Why
			if c.Source != "" {
				why += " (said by " + c.Source + ")"
			}
			lead := fmt.Sprintf("      %-7s %-*s  ", c.Verdict, strategyW, c.Strategy)
			printWrapped(out, lead, strings.Repeat(" ", utf8.RuneCountInString(lead)), why)
		}
	}
	if len(r.Peers) > 0 {
		fmt.Fprintln(out)
	}
	for _, p := range r.Peers {
		state := "did not answer"
		if p.Answered {
			state = "answered"
			switch {
			case p.AgeMS == 0:
				state += ", read now"
			case p.AgeMS < 1000:
				state += fmt.Sprintf(", state %d ms old", p.AgeMS)
			default:
				state += ", state " + duration.Short(time.Duration(p.AgeMS)*time.Millisecond) + " old"
			}
		}
		printWrapped(out, "peer ", "  ", fmt.Sprintf("%s: asked %s; %s", p.Host, strings.Join(p.Asked, ", "), state))
	}
	if len(r.Unused) > 0 {
		printWrapped(out, "no rule reads: ", "  ", strings.Join(r.Unused, ", "))
	}
	for _, n := range r.Notes {
		printWrapped(out, "note: ", "  ", n)
	}
	fmt.Fprintln(out)
	printWrapped(out, "", "", explainLegend)
}

// stepText says which member answers, where, and why.
func stepText(s explain.Step) string {
	line := s.Member + " on " + s.Host
	if s.Forward {
		line += ", forwarded there"
	}
	var notes []string
	if why := explainReasons[s.Reason]; why != "" {
		notes = append(notes, s.Reason+": "+why)
	}
	if s.Load {
		notes = append(notes, "it would load")
	}
	if len(notes) > 0 {
		line += " (" + strings.Join(notes, "; ") + ")"
	}
	return line
}

// memberText is the line that heads a member: its name, where it runs and where it stands.
func memberText(m explain.Member) string {
	where := "no Host serves it"
	switch {
	case m.Kind == explain.KindProvider:
		where = "Provider model through plan " + m.Plan
	case m.Host != "":
		where = "on " + m.Host
		if m.Recipe != "" {
			where += ", recipe " + m.Recipe
		}
	}
	standing := m.Standing
	if m.DroppedBy != "" {
		standing += " by " + m.DroppedBy
	}
	return fmt.Sprintf("%s [%s] %s", m.Member, standing, where)
}

// whatIfText says in a sentence the state a scenario sets.
func whatIfText(w *explain.WhatIf) string {
	var parts []string
	if w.CardTaken {
		parts = append(parts, "something else holds this Host's card")
	}
	for _, name := range slices.Sorted(maps.Keys(w.Members)) {
		m := w.Members[name]
		if m.Loaded != nil {
			parts = append(parts, name+map[bool]string{true: " is loaded", false: " is not loaded"}[*m.Loaded])
		}
		if m.HostDown {
			parts = append(parts, "the Host of "+name+" is down")
		}
		if m.PlanOverPace {
			parts = append(parts, "the Plan of "+name+" is over Pace")
		}
		if m.GroupPartnerLoaded {
			parts = append(parts, "the Group partners of "+name+" are loaded")
		}
	}
	return strings.Join(parts, "; ")
}
