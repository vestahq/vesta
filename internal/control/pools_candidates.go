package control

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"maps"
	"net/http"
	"os"
	"path/filepath"
	"slices"

	"github.com/vestahq/vesta/internal/cookbook"
	"github.com/vestahq/vesta/internal/fleet"
	"github.com/vestahq/vesta/internal/httpjson"
)

// cookbookBlock is GET /pools' cookbook block; nil on a Host that does not write its Cookbook. A Cookbook with no
// readable pools.json or git state gives the parts it can: no bases, no head, not dirty.
func cookbookBlock(ctx context.Context, d Deps) *CookbookBlock {
	if d.Drafts == nil {
		return nil
	}
	b := &CookbookBlock{PoolsBase: map[string]string{}, Pools: map[string]PoolSpec{}}
	b.Head, _ = d.Drafts.Head(ctx)
	b.Dirty, _, _ = d.Drafts.Uncommitted(ctx, poolsFile)
	if raw, err := os.ReadFile(filepath.Join(d.Host.Cookbook, filepath.FromSlash(poolsFile))); err == nil {
		if pools, err := cookbook.ParsePools(raw); err == nil {
			for name, p := range pools {
				if base, err := cookbook.PoolBase(raw, name); err == nil {
					b.PoolsBase[name] = base
					b.Pools[name] = PoolSpec{Members: append([]cookbook.PoolMember{}, p.Members...), Strategies: append([]string{}, p.Strategies...),
						MinVerdicts: p.MinVerdicts, Unknown: p.Unknown, Reserve: p.Reserve}
				}
			}
		}
	}
	return b
}

// CandidatesReply is the GET /pools/candidates body: what the Pool's editor may add.
type CandidatesReply struct {
	Aliases []AliasCandidate `json:"aliases"`
	Models  []ModelCandidate `json:"models"`
}

// AliasCandidate is an Alias some Host of the Fleet serves, Host being the one that does (this Host's cards first, then each
// peer's, as a Pool member is routed). Why says what keeps it out when CanAdd is false.
type AliasCandidate struct {
	Alias      string `json:"alias"`
	Host       string `json:"host"`
	Capability string `json:"capability"` // "chat", "image", "transcribe" or ""
	Vision     bool   `json:"vision"`
	Ctx        int    `json:"ctx"`
	CanAdd     bool   `json:"can_add"`
	Why        string `json:"why"`
}

// ModelCandidate is a Provider model a Plan pays for. Holders are the Harnesses that hold the Plan.
type ModelCandidate struct {
	Plan    string   `json:"plan"`
	Model   string   `json:"model"`
	Holders []string `json:"holders"`
	CanAdd  bool     `json:"can_add"`
	Why     string   `json:"why"`
}

// poolsCandidatesRoute is GET /pools/candidates?pool=NAME: every Alias of this Host's Catalog that a Host of the Fleet
// serves and every Provider model of its Plans, with whether the Pool may take it. A Pool's Alias members all serve one Capability, so an Alias of
// another one cannot join; a member already listed cannot join twice; a Plan with a key is not served yet. A Pool the
// Catalog does not hold is a 404; a Registry's Pool is answered like any other.
func poolsCandidatesRoute(d Deps) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		name := r.URL.Query().Get("pool")
		if name == "" {
			writeError(w, http.StatusBadRequest, errors.New("pool is required"))
			return
		}
		cat := d.Catalog.Current()
		var pool cookbook.Pool
		ok := false
		if cat != nil {
			pool, ok = cat.Pools[name]
		}
		if !ok {
			writeError(w, http.StatusNotFound, fmt.Errorf("no Pool %q", name))
			return
		}
		peers := fleet.PeersOf(d.Fleet)
		route := func(alias string) (cookbook.Offer, string, error) {
			t, err := fleet.Route(cat, d.Host.Cards, peers, alias)
			host := d.Host.Name
			if t.Peer != nil {
				host = t.Peer.Name
			}
			return t.Offer, host, err
		}
		listed := map[string]bool{}
		poolCap, capOf := "", ""
		for _, m := range pool.Members {
			listed[m.String()] = true
			if m.Alias == "" || poolCap != "" {
				continue
			}
			if o, _, err := route(m.Alias); err == nil {
				poolCap, capOf = o.Capability(), m.Alias
			}
		}
		reply := CandidatesReply{Aliases: []AliasCandidate{}, Models: []ModelCandidate{}}
		for _, alias := range slices.Sorted(maps.Keys(cat.Aliases)) {
			o, host, err := route(alias)
			if errors.Is(err, cookbook.ErrNoRecipe) {
				continue
			}
			c := AliasCandidate{Alias: alias, Host: host}
			switch {
			case err != nil:
				c.Why = err.Error()
			default:
				c.Capability, c.Vision, c.Ctx = o.Capability(), o.Launch.Vision, o.Launch.Ctx
				switch {
				case listed[alias]:
					c.Why = "already a member"
				case capOf != "" && c.Capability != poolCap:
					c.Why = fmt.Sprintf("serves %s models; %s (%s) serves %s", cmp.Or(c.Capability, "other"), name, capOf, cmp.Or(poolCap, "other"))
				default:
					c.CanAdd = true
				}
			}
			reply.Aliases = append(reply.Aliases, c)
		}
		for _, plan := range slices.Sorted(maps.Keys(cat.Plans)) {
			p := cat.Plans[plan]
			for _, model := range p.Models {
				pm := cookbook.PoolMember{Plan: plan, Model: model}
				c := ModelCandidate{Plan: plan, Model: model, Holders: slices.Clone(p.Harnesses), CanAdd: true}
				if c.Holders == nil {
					c.Holders = []string{}
				}
				switch {
				case listed[pm.String()]:
					c.CanAdd, c.Why = false, "already a member"
				default:
					if why := cat.CheckProviderMember(pm); why != "" {
						c.CanAdd, c.Why = false, why
					}
				}
				reply.Models = append(reply.Models, c)
			}
		}
		httpjson.Write(w, http.StatusOK, reply)
	}
}
