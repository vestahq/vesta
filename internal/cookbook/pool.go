package cookbook

import (
	"bytes"
	"encoding/json"
	"fmt"
	"maps"
	"slices"
	"strings"

	"github.com/vestahq/vesta/internal/strictjson"
)

// Pool is one entry of vesta/pools.json: its members in order, strongest first, and whether it may spend the quota a
// Plan keeps for the main session (ADR 0013). A plain list of members is a Pool without the reserve.
type Pool struct {
	Members []PoolMember `json:"members"`
	Reserve bool         `json:"reserve,omitempty"`
	// Strategies are the Strategies the endpoint applies to each request beyond the built-in ones: "step" keeps the
	// members fit for what the step asks; "step?" classifies and records what it would drop, and drops nothing; "order"
	// drops nothing and makes the list order decide, ahead of the member that already holds a card (ADR 0027); "fleet"
	// drops nothing and makes a loaded member count the same on any Host, so the first loaded one in the list answers (ADR 0028).
	Strategies []string `json:"strategies,omitempty"`
	// MinVerdicts is the fewest judged pairs an Audition group needs to count as evidence for a class (0: the default,
	// DefaultMinVerdicts).
	MinVerdicts int `json:"min_verdicts,omitempty"`
	// Unknown says what the step Strategy does with a member it has no evidence for: UnknownKeep (the default) or
	// UnknownDrop.
	Unknown string `json:"unknown,omitempty"`
}

// The Strategies of Pool.Strategies, and the values of Pool.Unknown, which only the step Strategy reads.
const (
	StrategyStep       = "step"
	StrategyStepShadow = "step?"
	StrategyOrder      = "order"
	StrategyFleet      = "fleet"
	UnknownKeep        = "keep"
	UnknownDrop        = "drop"
	// DefaultMinVerdicts is Pool.MinVerdicts when it is 0.
	DefaultMinVerdicts = 5
)

// Step reports whether the Pool applies the step Strategy, and whether only in shadow (it records, it drops nothing).
func (p Pool) Step() (on, shadow bool) {
	for _, s := range p.Strategies {
		switch s {
		case StrategyStep:
			return true, false
		case StrategyStepShadow:
			on, shadow = true, true
		}
	}
	return on, shadow
}

// InOrder reports whether the Pool applies the order Strategy: the first member in the list that can answer does, even
// when a later one holds the card.
func (p Pool) InOrder() bool { return slices.Contains(p.Strategies, StrategyOrder) }

// AcrossFleet reports whether the Pool applies the fleet Strategy: a member loaded on a peer goes ahead of one loaded on
// the Host that got the request when the list has it first.
func (p Pool) AcrossFleet() bool { return slices.Contains(p.Strategies, StrategyFleet) }

// MinVerdictsOrDefault is the fewest judged pairs a group needs as evidence.
func (p Pool) MinVerdictsOrDefault() int {
	if p.MinVerdicts > 0 {
		return p.MinVerdicts
	}
	return DefaultMinVerdicts
}

// plain reports whether the Pool is only its members, which pools.json writes as a list.
func (p Pool) plain() bool {
	return !p.Reserve && len(p.Strategies) == 0 && p.MinVerdicts == 0 && p.Unknown == ""
}

// PoolMember is an Alias, served by any Host of the Fleet, or a Provider's model through one Plan. In pools.json an
// Alias is a string and a Provider member an object: {"plan": "max", "model": "claude-opus-5-5", "surplus": true}.
type PoolMember struct {
	Alias   string `json:"-"`
	Plan    string `json:"plan,omitempty"`
	Model   string `json:"model,omitempty"`
	Surplus bool   `json:"surplus,omitempty"` // kept only while its Plan has a Surplus
}

// Aliases returns the Pool's Alias members in order: the members the endpoint serves.
func (p Pool) Aliases() []string {
	var out []string
	for _, m := range p.Members {
		if m.Alias != "" {
			out = append(out, m.Alias)
		}
	}
	return out
}

// String names a member: its Alias, or plan:model.
func (m PoolMember) String() string {
	if m.Alias != "" {
		return m.Alias
	}
	return m.Plan + ":" + m.Model
}

// UnmarshalJSON reads a Pool from a list of members, or from an object with members and reserve.
func (p *Pool) UnmarshalJSON(b []byte) error {
	*p = Pool{}
	if b = bytes.TrimSpace(b); len(b) > 0 && b[0] == '[' {
		return json.Unmarshal(b, &p.Members)
	}
	type plain Pool
	return strictjson.Decode(b, (*plain)(p))
}

// MarshalJSON writes a Pool with nothing but members as its list of members.
func (p Pool) MarshalJSON() ([]byte, error) {
	if p.plain() {
		return json.Marshal(p.Members)
	}
	type plain Pool
	return json.Marshal(plain(p))
}

// UnmarshalJSON reads a member from an Alias string or a Provider member's object.
func (m *PoolMember) UnmarshalJSON(b []byte) error {
	*m = PoolMember{}
	if b = bytes.TrimSpace(b); len(b) > 0 && b[0] == '"' {
		return json.Unmarshal(b, &m.Alias)
	}
	type plain PoolMember
	return strictjson.Decode(b, (*plain)(m))
}

// MarshalJSON writes an Alias member as its string.
func (m PoolMember) MarshalJSON() ([]byte, error) {
	if m.Alias != "" {
		return json.Marshal(m.Alias)
	}
	type plain PoolMember
	return json.Marshal(plain(m))
}

// The Capabilities a launch or engine profile may declare. A launch that declares none serves chat when its Dialect
// honours an effort level and is otherwise left unclassified (embeddings, rerank, classification).
const (
	CapabilityImage      = "image"      // POST /v1/images/generations
	CapabilityTranscribe = "transcribe" // POST /v1/audio/transcriptions
)

// Chats reports whether o is a chat model: its Dialect honours an effort level, and its launch does not declare
// another Capability.
func (o Offer) Chats() bool { return o.Launch.Capability == "" && len(o.Dialect.Levels()) > 0 }

// Capability is what o serves: its launch's declared Capability, else "chat" for a chat model, else "" for the
// models the Catalog cannot tell apart.
func (o Offer) Capability() string {
	switch {
	case o.Launch.Capability != "":
		return o.Launch.Capability
	case o.Chats():
		return "chat"
	}
	return ""
}

// checkCapability says what is wrong with a launch's or profile's declared Capability, "" for nothing.
func checkCapability(id, capability string) string {
	switch capability {
	case "", CapabilityImage, CapabilityTranscribe:
		return ""
	}
	return fmt.Sprintf("launch %s: capability %q is not %q or %q", id, capability, CapabilityImage, CapabilityTranscribe)
}

// checkPools reports, per Pool in pools.json: a name that is also an Alias or names a recipe, no members, a member
// listed twice, an Alias member that is not an Alias, Alias members that mix Capabilities (chat, image, transcribe, other), and a Provider
// member without a plan and a model, whose Plan plans.json does not declare or does not pay for its model, or whose
// Plan has a key (Vesta serves no keyed Plan yet). byID holds every recipe; a member whose alias points at no recipe,
// or at one it cannot offer, is the alias check's to report.
func (c *Catalog) checkPools(byID map[string]Recipe) []error {
	var errs []error
	for _, name := range slices.Sorted(maps.Keys(c.Pools)) {
		bad := func(format string, a ...any) {
			errs = append(errs, fmt.Errorf("pool %q (vesta/pools.json) "+format, append([]any{name}, a...)...))
		}
		if _, ok := c.Aliases[name]; ok {
			bad("is also an alias")
		}
		if i := slices.IndexFunc(c.Recipes, func(r Recipe) bool { return r.ID == name || r.Short() == name }); i >= 0 {
			bad("is also the name of recipe %s", c.Recipes[i].ID)
		}
		if len(c.Pools[name].Members) == 0 {
			bad("has no members")
		}
		pool := c.Pools[name]
		for _, st := range pool.Strategies {
			if st != StrategyStep && st != StrategyStepShadow && st != StrategyOrder && st != StrategyFleet {
				bad("names strategy %q: only %q, %q, %q and %q exist", st, StrategyStep, StrategyStepShadow, StrategyOrder, StrategyFleet)
			}
		}
		if pool.InOrder() && pool.AcrossFleet() {
			bad("names %q and %q: the first already goes by the list across the Fleet, loaded or not; keep one", StrategyOrder, StrategyFleet)
		}
		if pool.MinVerdicts < 0 {
			bad("has min_verdicts %d: it must not be negative", pool.MinVerdicts)
		}
		if pool.Unknown != "" && pool.Unknown != UnknownKeep && pool.Unknown != UnknownDrop {
			bad("has unknown %q: it is %q or %q", pool.Unknown, UnknownKeep, UnknownDrop)
		}
		byCap := map[string][]string{} // Capability -> the Alias members that serve it
		seen := map[string]bool{}
		for _, m := range c.Pools[name].Members {
			if seen[m.String()] {
				bad("lists %q twice", m.String())
				continue
			}
			seen[m.String()] = true
			if m.Alias == "" {
				if msg := c.CheckProviderMember(m); msg != "" {
					bad("member %q %s", m.String(), msg)
				}
				continue
			}
			id, ok := c.Aliases[m.Alias]
			if !ok {
				bad("member %q is not an alias", m.Alias)
				continue
			}
			r, ok := byID[id]
			if !ok {
				continue
			}
			o, err := c.offer(m.Alias, r)
			if err != nil {
				continue
			}
			byCap[o.Capability()] = append(byCap[o.Capability()], m.Alias)
		}
		if len(byCap) > 1 {
			var kinds []string
			for _, k := range []string{"chat", CapabilityImage, CapabilityTranscribe, ""} {
				if len(byCap[k]) == 0 {
					continue
				}
				name := k
				if name == "" {
					name = "other"
				}
				kinds = append(kinds, fmt.Sprintf("%s models (%s)", name, strings.Join(byCap[k], ", ")))
			}
			bad("mixes %s", strings.Join(kinds, " with "))
		}
	}
	return errs
}

// CheckProviderMember says what is wrong with a Provider member, "" for nothing.
func (c *Catalog) CheckProviderMember(m PoolMember) string {
	if m.Plan == "" || m.Model == "" {
		return "needs a plan and a model"
	}
	p, ok := c.Plans[m.Plan]
	switch {
	case !ok:
		return fmt.Sprintf("names plan %q, which vesta/plans.json does not declare", m.Plan)
	case !slices.Contains(p.Models, m.Model):
		return fmt.Sprintf("names model %q, which plan %q does not pay for", m.Model, m.Plan)
	case p.Kind != PlanSubscription:
		return fmt.Sprintf("names plan %q, a %s: Vesta serves no keyed Plan yet", m.Plan, p.Kind)
	}
	return ""
}
