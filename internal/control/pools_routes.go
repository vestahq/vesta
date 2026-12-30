package control

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"maps"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/vestahq/vesta/internal/cookbook"
	"github.com/vestahq/vesta/internal/deploy"
	"github.com/vestahq/vesta/internal/fit"
	"github.com/vestahq/vesta/internal/fleet"
	"github.com/vestahq/vesta/internal/httpjson"
	"github.com/vestahq/vesta/internal/peerapi"
	"github.com/vestahq/vesta/internal/quota"
	"github.com/vestahq/vesta/internal/roles"
	"github.com/vestahq/vesta/internal/telemetry"
)

// poolRecentN is how many of a Pool's newest requests GET /pools lists.
const poolRecentN = 10

// peerPoolsTimeout bounds one peer's GET /pools when the report spans the Fleet.
const peerPoolsTimeout = 2 * time.Second

// defaultPoolWindow is how far back GET /pools looks when its since is not given.
const defaultPoolWindow = "30d"

// PoolsReply is the GET /pools body: every Pool over the window, and the peers that did not answer when the report
// spans the Fleet.
type PoolsReply struct {
	Window      string       `json:"window"` // as asked, e.g. "7d"
	Pools       []PoolReport `json:"pools"`
	Unreachable []Unreached  `json:"unreachable"` // each with the reason from peerapi.Error
	// Cookbook is this Host's Cookbook as the editor starts from it; null when the Host does not write its Cookbook.
	Cookbook *CookbookBlock `json:"cookbook"`
}

// CookbookBlock is the state of this Host's Cookbook a Pool edit starts from: its HEAD, the hash of each Pool's entry in
// vesta/pools.json as the file holds it (POST /pools/edit's base; a Registry's Pool has none), each of those entries
// as it is written, and whether that file has uncommitted changes.
type CookbookBlock struct {
	Head      string              `json:"head"`
	PoolsBase map[string]string   `json:"pools_base"`
	Pools     map[string]PoolSpec `json:"pools"`
	Dirty     bool                `json:"dirty"`
}

// PoolSpec is a Pool as vesta/pools.json writes it, the shape POST /pools/edit takes: its members (an Alias is a
// string, a Provider member an object), the Strategies it applies, and its step Strategy's settings.
type PoolSpec struct {
	Members     []cookbook.PoolMember `json:"members"`
	Strategies  []string              `json:"strategies"`
	MinVerdicts int                   `json:"min_verdicts"`
	Unknown     string                `json:"unknown"`
	Reserve     bool                  `json:"reserve"`
}

// PoolReport is one Pool: its members in order, what each did over the window, the switches it would have avoided,
// and advice drawn from that (ADR 0011, 0012).
type PoolReport struct {
	Name    string       `json:"name"`
	Members []PoolMember `json:"members"`
	// Avoidable counts, per client, the switches from one member to another that requests naming an Alias caused when
	// the member the card held takes what the request needed: asked through the Pool, they would have stayed.
	Avoidable map[string]int `json:"avoidable"`
	Advice    []string       `json:"advice"`
	// Reserve: the Pool may spend the quota a Plan keeps for the main session.
	Reserve bool `json:"reserve"`
	// Order: the Pool applies the order Strategy, so its first member that can answer does, loaded or not (ADR 0027). Then
	// Avoidable is empty and no advice asks for a faster member first: the owner's order is the point.
	Order bool `json:"order,omitempty"`
	// Fleet: the Pool applies the fleet Strategy, so the first loaded member in its list answers, on whichever Host (ADR 0028).
	Fleet bool `json:"fleet,omitempty"`
	// Roles are the Roles of the Harnesses that point at this Pool, each with the member the Strategies keep for it now
	// and the ones they drop on the way.
	Roles []roles.Choice `json:"roles"`
	// Kept is, for each of those Roles, the share of its Steps over the last 7 days (not the window) that Vesta chose and
	// the owner kept, in the same order.
	Kept []RoleShare `json:"kept"`
	// Step is what the Pool's step Strategy did over the window; nil when the Pool has none.
	Step *StepReport `json:"step,omitempty"`
	// Proposal is the order the saved Auditions and Exams favour for the members, when it differs from the Pool's; the
	// UI's "Apply order" and POST /pools/order write it. Empty otherwise.
	Proposal []string `json:"proposal,omitempty"`
	// Clients are who asked this Pool over the window, the most active first.
	Clients []telemetry.PoolClient `json:"clients"`
	// Recent are its newest requests over the window, newest first, from every Host the report reached.
	Recent []PoolRecent `json:"recent"`
}

// StepReport is the step Strategy of one Pool: how it is set and, per class, what it did over the window.
type StepReport struct {
	Mode        string              `json:"mode"` // "on" or "shadow"
	MinVerdicts int                 `json:"min_verdicts"`
	Unknown     string              `json:"unknown"` // "keep" or "drop"
	Classes     []telemetry.StepUse `json:"classes"` // by class, the classes that saw a request
	// Evidence is, per member and class, what the Cookbook's evidence says: "fit", "unfit" or "unknown".
	Evidence map[string]map[string]string `json:"evidence"`
}

// keptWindow is how far back the share of Steps Vesta chose and the owner kept looks, whatever the report's window.
const keptWindow = 7 * 24 * time.Hour

// RoleShare is the headline measure of one Role: of its Steps over keptWindow, how many Vesta chose and the owner kept
// (not overridden, cancelled or retried), and that over Steps, 0 to 1; 0 with no Steps.
type RoleShare struct {
	Harness string  `json:"harness"`
	Role    string  `json:"role"`
	Steps   int     `json:"steps"`
	Kept    int     `json:"kept"`
	Share   float64 `json:"share"`
}

func roleShare(harness, role string, steps, kept int) RoleShare {
	k := telemetry.RoleKept{Harness: harness, Role: role, Steps: steps, Kept: kept}
	return RoleShare{harness, role, steps, kept, k.Share()}
}

// PoolRecent is one request that named the Pool: what it resolved to and the reason the Pool recorded. Member is the
// Pool member it went to (alias, or plan:model), or the recipe as recorded when it is no longer a member.
type PoolRecent struct {
	telemetry.PoolRequest
	Host   string `json:"host"`
	Member string `json:"member"`
}

// PoolMember is one member of a Pool. An Alias member is as the Host that serves it reports it: Host and Recipe are ""
// when no Host the report reached serves it, and the fields after them are then zero. A Provider member (Plan set,
// Alias plan:model) has the calls the Fleet's Harnesses reported instead (ADR 0013).
type PoolMember struct {
	Alias       string         `json:"alias"`
	Plan        string         `json:"plan"` // the Plan of a Provider member; "" for an Alias member
	Host        string         `json:"host"`
	Recipe      string         `json:"recipe"`
	CannotStart string         `json:"cannot_start"` // why it cannot start on Host; "" when it can
	Vision      bool           `json:"vision"`
	Ctx         int            `json:"ctx"`
	DecodeTPS   float64        `json:"decode_tps"` // median over the window; 0 when unmeasured
	Requests    map[string]int `json:"requests"`   // the Pool's requests it answered, per reason
	Loads       int            `json:"loads"`      // times it became Ready on Host, whoever asked for it
	// Signals are what the Steps Harnesses made on it over the window say of the choice: overrides, cancels, retries
	// and errors (ADR 0020).
	Signals    telemetry.Signals `json:"signals"`
	Calls      int               `json:"calls"`       // a Provider member's calls
	Tokens     int               `json:"tokens"`      // their prompt and output tokens
	DurationMS int64             `json:"duration_ms"` // their time
	// Now is where the member stands on the Host that serves it: "ready" holds the card, "loading" is starting,
	// "idle" would load when asked, "kept" is a Provider member the Strategies keep, "dropped" one they drop.
	Now string `json:"now"`
	// Checks are what each Strategy says of it now, in the order they apply; a member is dropped when one does not keep it.
	Checks []roles.Check `json:"checks"`
	// Holders are the Harnesses that hold a Provider member's Plan, so may call it.
	Holders []string `json:"holders"`
	// Exams are what the Exam covering each Role of this Pool says of the member: passed, failed, missing or stale
	// against the Role's bar (the reference, the model the Role uses now, is marked so). Empty for a Role no Exam covers.
	Exams []MemberExam `json:"exams"`
}

// MemberExam is one Role's Exam status of a Pool member.
type MemberExam struct {
	Harness string `json:"harness"`
	Role    string `json:"role"`
	Exam    string `json:"exam"`
	Status  string `json:"status"`
	Why     string `json:"why"`
}

// poolsRoutes registers GET /pools, the report behind vesta pools: this Host's, or with ?fleet=1 the Fleet's, which
// asks each peer's GET /pools through its control routes and merges them (ADR 0012). ?since= sets the window
// (ParseWindow); it is passed on to the peers.
func poolsRoutes(mux *http.ServeMux, d Deps) {
	mux.HandleFunc("GET /pools", poolsRoute(d))
	mux.HandleFunc("GET /pools/candidates", poolsCandidatesRoute(d))
	mux.HandleFunc("POST /pools/order", poolsOrderRoute(d))
	mux.HandleFunc("POST /pools/edit", poolsEditRoute(d))
}

func poolsRoute(d Deps) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		window := cmp.Or(r.URL.Query().Get("since"), defaultPoolWindow)
		span, err := ParseWindow(window)
		if err != nil {
			writeError(w, http.StatusBadRequest, err)
			return
		}
		fleetWide := r.URL.Query().Get("fleet") == "1" && d.Fleet != nil
		local, err := localPools(r.Context(), d, time.Now().Add(-span), fleetWide)
		if err != nil {
			writeError(w, http.StatusInternalServerError, err)
			return
		}
		if !fleetWide {
			httpjson.Write(w, http.StatusOK, PoolsReply{Window: window, Pools: local, Unreachable: []Unreached{}, Cookbook: cookbookBlock(r.Context(), d)})
			return
		}
		peers := d.Fleet.Peers()
		replies := make([][]PoolReport, len(peers))
		failures := make([]error, len(peers))
		var wg sync.WaitGroup
		for i, p := range peers {
			wg.Go(func() { replies[i], failures[i] = peerPools(r.Context(), d, p, window) })
		}
		wg.Wait()
		reply := PoolsReply{Window: window, Unreachable: []Unreached{}, Cookbook: cookbookBlock(r.Context(), d)}
		hosts := [][]PoolReport{local}
		for i, p := range peers {
			if failures[i] != nil {
				reply.Unreachable = append(reply.Unreachable, unreached(p.Name, failures[i]))
				continue
			}
			hosts = append(hosts, replies[i])
		}
		reply.Pools = mergePools(hosts)
		httpjson.Write(w, http.StatusOK, reply)
	}
}

// localPools reports every Pool as this Host serves it since since: its Alias members as this Host serves them, and
// its Provider members by the calls this Host's Harnesses reported (ADR 0013). The Plans' states, which the Provider
// members' Strategies and the Roles are judged by, are this Host's readings, or the freshest across the Fleet with
// fleetWide.
func localPools(ctx context.Context, d Deps, since time.Time, fleetWide bool) ([]PoolReport, error) {
	cat := d.Catalog.Current()
	states := plans(ctx, d, fleetWide).Plans
	var current map[string]map[string]string
	if d.HarnessRoles != nil {
		current, _ = d.HarnessRoles()
	}
	choices := roles.Recommend(cat, states, current)
	roles.Attach(choices, cat, d.Host.Cookbook)
	running := map[string]string{} // recipe -> "ready" or "loading", for this Host's Deployments
	for _, st := range d.Manager.List() {
		switch st.State {
		case deploy.Ready:
			running[st.Recipe] = "ready"
		case deploy.Starting:
			running[st.Recipe] = "loading"
		}
	}
	speeds, err := d.Store.RecipeSpeeds(d.Host.Name, since)
	if err != nil {
		return nil, err
	}
	switches, err := d.Store.Switches(d.Host.Name, since)
	if err != nil {
		return nil, err
	}
	loads, err := d.Store.Loads(d.Host.Name, since)
	if err != nil {
		return nil, err
	}
	signals, err := d.Store.MemberSignals(d.Host.Name, since)
	if err != nil {
		return nil, err
	}
	kept, err := d.Store.RolesKept(d.Host.Name, time.Now().Add(-keptWindow))
	if err != nil {
		return nil, err
	}
	reports := make([]PoolReport, 0, len(cat.Pools))
	for _, name := range slices.Sorted(maps.Keys(cat.Pools)) {
		rep, err := poolReport(d, cat, name, speeds, switches, loads, since, states, choices, running)
		if err != nil {
			return nil, err
		}
		for i := range rep.Members {
			rep.Members[i].Signals = signals[telemetry.MemberKey{Pool: name, Member: rep.Members[i].Alias}]
		}
		for _, c := range rep.Roles {
			var k telemetry.RoleKept
			if i := slices.IndexFunc(kept, func(k telemetry.RoleKept) bool { return k.Harness == c.Harness && k.Role == c.Role }); i >= 0 {
				k = kept[i]
			}
			rep.Kept = append(rep.Kept, roleShare(c.Harness, c.Role, k.Steps, k.Kept))
		}
		reports = append(reports, rep)
	}
	return reports, nil
}

// peerPools reads peer p's own report over window; nil when it did not answer in time or answered with an error. A
// peer that did not answer lately is not asked again at once.
func peerPools(ctx context.Context, d Deps, p fleet.Peer, window string) ([]PoolReport, error) {
	var reply PoolsReply
	path := peerapi.ControlPrefix + "/pools?since=" + url.QueryEscape(window)
	if err := d.Peers.GetUnlessDown(ctx, p, d.Fleet.Token, path, peerPoolsTimeout, &reply); err != nil {
		return nil, err
	}
	return reply.Pools, nil
}

// mergePools joins the reports of several Hosts, this Host's first: per Pool, in this Host's order, each Alias member
// as the first Host that serves it reports it, each Provider member's calls summed over the Hosts, every member's
// Signals and each Role's Steps summed over the Hosts, the avoided switches summed over the Hosts, and the advice drawn
// from the merged members.
func mergePools(hosts [][]PoolReport) []PoolReport {
	out := make([]PoolReport, 0, len(hosts[0]))
	for _, own := range hosts[0] {
		rep := PoolReport{Name: own.Name, Members: slices.Clone(own.Members), Avoidable: map[string]int{}, Reserve: own.Reserve, Order: own.Order, Fleet: own.Fleet,
			Roles: own.Roles, Kept: make([]RoleShare, len(own.Kept)), Clients: []telemetry.PoolClient{}, Recent: []PoolRecent{}}
		for j, k := range own.Kept {
			rep.Kept[j] = RoleShare{Harness: k.Harness, Role: k.Role}
		}
		signals := make([]telemetry.Signals, len(rep.Members))
		clients := map[string]telemetry.PoolClient{}
		for hi, reports := range hosts {
			i := slices.IndexFunc(reports, func(r PoolReport) bool { return r.Name == own.Name })
			if i < 0 {
				continue
			}
			for c, n := range reports[i].Avoidable {
				rep.Avoidable[c] += n
			}
			for _, c := range reports[i].Clients {
				m := clients[c.Client]
				m.Client, m.Requests = c.Client, m.Requests+c.Requests
				if c.Last.After(m.Last) {
					m.Last = c.Last
				}
				clients[c.Client] = m
			}
			rep.Recent = append(rep.Recent, reports[i].Recent...)
			for j, k := range rep.Kept {
				if n := slices.IndexFunc(reports[i].Kept, func(o RoleShare) bool { return o.Harness == k.Harness && o.Role == k.Role }); n >= 0 {
					rep.Kept[j].Steps += reports[i].Kept[n].Steps
					rep.Kept[j].Kept += reports[i].Kept[n].Kept
				}
			}
			for j, m := range rep.Members {
				k := slices.IndexFunc(reports[i].Members, func(o PoolMember) bool { return o.Alias == m.Alias })
				if k >= 0 {
					signals[j] = signals[j].Add(reports[i].Members[k].Signals)
				}
				switch {
				case k < 0:
				case m.Plan != "" && hi > 0:
					o := reports[i].Members[k]
					rep.Members[j].Calls += o.Calls
					rep.Members[j].Tokens += o.Tokens
					rep.Members[j].DurationMS += o.DurationMS
				case m.Plan == "" && m.Recipe == "" && reports[i].Members[k].Recipe != "":
					rep.Members[j] = reports[i].Members[k]
				}
			}
		}
		for j := range rep.Members {
			rep.Members[j].Signals = signals[j]
		}
		rep.fillExams()
		for j, k := range rep.Kept {
			rep.Kept[j] = roleShare(k.Harness, k.Role, k.Steps, k.Kept)
		}
		rep.Advice = rep.advice()
		rep.Proposal = own.Proposal
		if own.Proposal != nil {
			rep.Advice = append(rep.Advice, own.Advice[len(own.Advice)-1])
		}
		if own.Step != nil {
			st := *own.Step
			st.Classes = mergeStepUse(hosts, own.Name)
			rep.Step = &st
		}
		rep.Clients = slices.SortedFunc(maps.Values(clients), func(a, b telemetry.PoolClient) int {
			return cmp.Or(cmp.Compare(b.Requests, a.Requests), cmp.Compare(a.Client, b.Client))
		})
		slices.SortStableFunc(rep.Recent, func(a, b PoolRecent) int { return b.At.Compare(a.At) })
		rep.Recent = rep.Recent[:min(len(rep.Recent), poolRecentN)]
		out = append(out, rep)
	}
	return out
}

// poolReport reads one Pool's members on this Host: an Alias member's Fit and use, a Provider member's calls; then
// the switches it would have avoided, and the advice.
func poolReport(d Deps, cat *cookbook.Catalog, name string, speeds map[string]telemetry.Speed, switches []telemetry.Switch,
	loads map[string]int, since time.Time, states []quota.PlanState, choices []roles.Choice, running map[string]string) (PoolReport, error) {
	use, err := d.Store.PoolUse(d.Host.Name, name, since)
	if err != nil {
		return PoolReport{}, err
	}
	calls, err := d.Store.ProviderUse(d.Host.Name, name, since)
	if err != nil {
		return PoolReport{}, err
	}
	pool := cat.Pools[name]
	rep := PoolReport{Name: name, Members: []PoolMember{}, Advice: []string{}, Reserve: pool.Reserve, Order: pool.InOrder(), Fleet: pool.AcrossFleet(), Roles: []roles.Choice{}, Kept: []RoleShare{}}
	for _, c := range choices {
		if c.Pool == name {
			rep.Roles = append(rep.Roles, c)
		}
	}
	for _, pm := range pool.Members {
		if pm.Alias == "" {
			u := calls[pm.String()]
			m := PoolMember{Alias: pm.String(), Plan: pm.Plan, Requests: map[string]int{},
				Calls: u.Calls, Tokens: u.Tokens, DurationMS: u.DurationMS}
			m.Holders, m.Checks, m.Now = providerChecks(cat, pm, pool, states)
			rep.Members = append(rep.Members, m)
			continue
		}
		alias := pm.Alias
		m := PoolMember{Alias: alias, Requests: map[string]int{}, Checks: []roles.Check{}, Holders: []string{}}
		o, err := cat.Offer(alias, d.Host.Cards)
		if err == nil {
			m.Host, m.Recipe, m.Vision, m.Ctx = d.Host.Name, o.Recipe.ID, o.Launch.Vision, o.Launch.Ctx
			m.DecodeTPS, m.Loads = speeds[o.Recipe.ID].DecodeTPS, loads[o.Recipe.ID]
			maps.Copy(m.Requests, use[o.Recipe.ID])
			if v, err := fit.Of(d.Host, d.machine(), cat, d.Store, o.Recipe); err != nil {
				m.CannotStart = err.Error()
			} else {
				m.CannotStart = v.Why()
			}
			m.Now = cmp.Or(running[o.Recipe.ID], "idle")
			m.Checks = append(m.Checks, roles.Check{Strategy: roles.StrategyServed, Keep: true, Why: "served by " + d.Host.Name})
			if m.CannotStart != "" {
				m.Checks = append(m.Checks, roles.Check{Strategy: roles.StrategyFits, Keep: false, Why: "does not fit on " + d.Host.Name + ": " + m.CannotStart})
				m.Now = "dropped"
			} else {
				m.Checks = append(m.Checks, roles.Check{Strategy: roles.StrategyFits, Keep: true, Why: "fits on " + d.Host.Name})
			}
		} else {
			m.Now = "dropped"
			m.Checks = append(m.Checks, roles.Check{Strategy: roles.StrategyServed, Keep: false, Why: "no Host this report reached serves it"})
		}
		rep.Members = append(rep.Members, m)
	}
	rep.Avoidable = map[string]int{}
	if !rep.Order {
		rep.Avoidable = avoidable(rep.Members, switches)
	}
	rep.fillExams()
	rep.Advice = rep.advice()
	if on, shadow := pool.Step(); on {
		sr := &StepReport{Mode: "on", MinVerdicts: pool.MinVerdictsOrDefault(), Unknown: cmp.Or(pool.Unknown, cookbook.UnknownKeep),
			Evidence: map[string]map[string]string{}}
		if shadow {
			sr.Mode = "shadow"
		}
		if sr.Classes, err = d.Store.PoolStepUse(d.Host.Name, name, since); err != nil {
			return PoolReport{}, err
		}
		ev := roles.StepEvidence(cat, d.Host.Cookbook, name)
		for _, m := range pool.Members {
			sr.Evidence[m.String()] = map[string]string{}
			for _, c := range roles.Classes {
				f, _ := ev[m.String()].Of(c, pool.MinVerdictsOrDefault())
				sr.Evidence[m.String()][string(c)] = [...]string{"unknown", "fit", "unfit"}[f]
			}
		}
		rep.Step = sr
	}
	if order, line := roles.StepOrder(pool, name, roles.StepEvidence(cat, d.Host.Cookbook, name)); line != "" {
		rep.Proposal = order
		rep.Advice = append(rep.Advice, line)
	}
	if rep.Clients, err = d.Store.PoolClients(d.Host.Name, name, since); err != nil {
		return PoolReport{}, err
	}
	recent, err := d.Store.PoolRecent(d.Host.Name, name, since, poolRecentN)
	if err != nil {
		return PoolReport{}, err
	}
	rep.Recent = make([]PoolRecent, 0, len(recent))
	for _, r := range recent {
		member := r.Recipe
		if i := slices.IndexFunc(rep.Members, func(m PoolMember) bool {
			return (m.Plan == "" && m.Recipe == r.Recipe) || (m.Plan != "" && m.Alias == r.Recipe)
		}); i >= 0 {
			member = rep.Members[i].Alias
		}
		rep.Recent = append(rep.Recent, PoolRecent{PoolRequest: r, Host: d.Host.Name, Member: member})
	}
	return rep, nil
}

// providerChecks says what the Strategies do to Provider member pm of pool: the Harnesses that hold its Plan, each
// Check in order (the Plan held at all, then the Plan's state), and where it stands: "kept" or "dropped".
func providerChecks(cat *cookbook.Catalog, pm cookbook.PoolMember, pool cookbook.Pool, states []quota.PlanState) ([]string, []roles.Check, string) {
	plan, declared := cat.Plans[pm.Plan]
	holders := slices.Clone(plan.Harnesses)
	if holders == nil {
		holders = []string{}
	}
	checks := []roles.Check{}
	switch {
	case !declared:
		checks = append(checks, roles.Check{Strategy: roles.StrategyPlanHeld, Keep: false, Why: "plan " + pm.Plan + " is not declared"})
	case len(holders) == 0:
		checks = append(checks, roles.Check{Strategy: roles.StrategyPlanHeld, Keep: false, Why: "no Harness holds plan " + pm.Plan})
	default:
		checks = append(checks, roles.Check{Strategy: roles.StrategyPlanHeld, Keep: true, Why: "held by " + strings.Join(holders, ", ")})
	}
	if i := slices.IndexFunc(states, func(s quota.PlanState) bool { return s.Name == pm.Plan }); i >= 0 {
		checks = append(checks, roles.Checks(pm, pool, states[i])...)
	}
	now := "kept"
	if slices.ContainsFunc(checks, func(c roles.Check) bool { return !c.Keep }) {
		now = "dropped"
	}
	return holders, checks, now
}

// avoidable counts per client the switches from one member on this Host to another that named no Pool, when the
// member switched from takes what the request needed: vision if the other has it (whether the request carried an
// image is not recorded), and its tokens within the context (0 is unknown and takes them).
func avoidable(members []PoolMember, switches []telemetry.Switch) map[string]int {
	byRecipe := map[string]PoolMember{}
	for _, m := range members {
		if m.Recipe != "" {
			byRecipe[m.Recipe] = m
		}
	}
	out := map[string]int{}
	for _, sw := range switches {
		from, okFrom := byRecipe[sw.From]
		to, okTo := byRecipe[sw.To]
		if sw.Pool != "" || !okFrom || !okTo || (to.Vision && !from.Vision) || (from.Ctx != 0 && sw.Tokens > from.Ctx) {
			continue
		}
		out[sw.Client]++
	}
	return out
}

// fillExams sets each member's Exams from the Exam status the Pool's Roles carry (this Host's Cookbook's).
func (rep *PoolReport) fillExams() {
	for i := range rep.Members {
		rep.Members[i].Exams = []MemberExam{}
		for _, c := range rep.Roles {
			if c.Exam == nil {
				continue
			}
			for _, e := range c.Exam.Members {
				if e.InPool && e.Member == rep.Members[i].Alias {
					rep.Members[i].Exams = append(rep.Members[i].Exams,
						MemberExam{Harness: c.Harness, Role: c.Role, Exam: c.Exam.Exam, Status: e.Status, Why: e.Why})
				}
			}
		}
	}
}

// advice is poolAdvice followed by what the Exams covering the Pool's Roles advise: which candidate to add, which
// member fails its bar, and the order the reports favour.
func (rep PoolReport) advice() []string {
	out := poolAdvice(rep.Members, rep.Order)
	for _, c := range rep.Roles {
		if c.Exam == nil {
			continue
		}
		for _, a := range c.Exam.Advice {
			out = append(out, fmt.Sprintf("%s Role %s, Exam %s: %s", c.Harness, c.Role, c.Exam.Exam, a))
		}
	}
	return out
}

// poolAdvice says what to change in a Pool's list: a member cannot start on its Host, a later member on the same Host
// decodes faster than the first there that can start and takes every request it does (vision and context), since a
// Host loads its own members in list order (ADR 0012), or no member runs on a Host the report reached. A Pool with the
// order Strategy (inOrder) is not told to list the faster member first.
func poolAdvice(members []PoolMember, inOrder bool) []string {
	advice := []string{}
	first := map[string]*PoolMember{} // per Host
	for i := range members {
		m := &members[i]
		f := first[m.Host]
		switch {
		case m.Plan != "":
		case m.Recipe == "":
		case m.CannotStart != "":
			advice = append(advice, fmt.Sprintf("%s cannot start on %s: %s", m.Alias, m.Host, m.CannotStart))
		case f == nil:
			first[m.Host] = m
		case !inOrder && m.DecodeTPS > f.DecodeTPS && f.DecodeTPS > 0 && (m.Vision || !f.Vision) && (m.Ctx >= f.Ctx || m.Ctx == 0):
			advice = append(advice, fmt.Sprintf("%s decodes faster than %s on %s (%.0f vs %.0f tok/s) and takes every request it does: list it first",
				m.Alias, f.Alias, m.Host, m.DecodeTPS, f.DecodeTPS))
		}
	}
	aliases := slices.ContainsFunc(members, func(m PoolMember) bool { return m.Plan == "" })
	if aliases && !slices.ContainsFunc(members, func(m PoolMember) bool { return m.Recipe != "" }) {
		advice = append(advice, "no member runs on a Host this report reached")
	}
	return advice
}

// mergeStepUse sums the step Strategy's use of the Pool called name over the Hosts' reports, by class.
func mergeStepUse(hosts [][]PoolReport, name string) []telemetry.StepUse {
	by := map[string]telemetry.StepUse{}
	for _, reports := range hosts {
		i := slices.IndexFunc(reports, func(r PoolReport) bool { return r.Name == name })
		if i < 0 || reports[i].Step == nil {
			continue
		}
		for _, u := range reports[i].Step.Classes {
			t := by[u.Class]
			t.Class = u.Class
			t.Requests += u.Requests
			t.Rerouted += u.Rerouted
			t.OK += u.OK
			t.Errors += u.Errors
			t.Cancelled += u.Cancelled
			t.ReOK += u.ReOK
			t.ReErrors += u.ReErrors
			t.ReCancels += u.ReCancels
			by[u.Class] = t
		}
	}
	return slices.SortedFunc(maps.Values(by), func(a, b telemetry.StepUse) int { return strings.Compare(a.Class, b.Class) })
}

// orderRequest is the POST /pools/order body: a Pool and its members in the order to write.
type orderRequest struct {
	Pool    string   `json:"pool"`
	Members []string `json:"members"`
	// IncludeLocalChanges lets the commit take the uncommitted changes vesta/pools.json already has.
	IncludeLocalChanges bool `json:"include_local_changes"`
}

// poolsOrderRoute is POST /pools/order: it rewrites the member order of a Pool in this Host's Cookbook's
// vesta/pools.json and commits it, the owner's act on a proposal, through editPool as POST /pools/edit does. The
// members must be the Pool's own, once each; a Pool the Cookbook's pools.json does not hold (a Registry's) is a 404.
func poolsOrderRoute(d Deps) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if d.Drafts == nil {
			writeError(w, http.StatusServiceUnavailable, errors.New("this Host does not write its Cookbook"))
			return
		}
		var req orderRequest
		if !decode(w, r, &req) {
			return
		}
		reply, fail := editPool(r.Context(), d, poolEdit{Name: req.Pool, IncludeLocal: req.IncludeLocalChanges,
			Make: func(cur cookbook.Pool) (cookbook.Pool, string, *editFailure) {
				p, fail := reordered(req.Pool, cur, req.Members)
				return p, fmt.Sprintf("Pool %s: order %s", req.Pool, strings.Join(req.Members, ", ")), fail
			}})
		if fail != nil {
			httpjson.Write(w, fail.status, fail.body)
			return
		}
		httpjson.Write(w, http.StatusOK, reply)
	}
}
