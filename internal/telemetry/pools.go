package telemetry

import (
	"fmt"
	"slices"
	"time"
)

// PoolUse counts host's requests that named pool since since, per recipe and per reason ("ready", "first",
// "context"); every outcome counts, since a switch costs the same whether the answer then failed or not.
func (s *Store) PoolUse(host, pool string, since time.Time) (map[string]map[string]int, error) {
	rows, err := s.read.Query(`SELECT recipe, pool_reason, count(*) FROM requests
		WHERE pool = ? AND host = ? AND at >= ? GROUP BY recipe, pool_reason`, pool, host, since.UnixMilli())
	if err != nil {
		return nil, fmt.Errorf("telemetry: pool use: %w", err)
	}
	defer rows.Close()
	use := map[string]map[string]int{}
	for rows.Next() {
		var recipe, reason string
		var n int
		if err := rows.Scan(&recipe, &reason, &n); err != nil {
			return nil, fmt.Errorf("telemetry: pool use: %w", err)
		}
		if use[recipe] == nil {
			use[recipe] = map[string]int{}
		}
		use[recipe][reason] = n
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("telemetry: pool use: %w", err)
	}
	return use, nil
}

// ProviderUse is what the Provider calls of one Pool member added up to on one Host.
type ProviderUse struct {
	Calls      int   `json:"calls"`
	Tokens     int   `json:"tokens"` // prompt and output
	DurationMS int64 `json:"duration_ms"`
}

// ProviderUse adds up host's Provider calls that pool chose since since, per member (plan:model).
func (s *Store) ProviderUse(host, pool string, since time.Time) (map[string]ProviderUse, error) {
	rows, err := s.read.Query(`SELECT recipe, count(*), sum(prompt_tokens + output_tokens), sum(duration_ms) FROM requests
		WHERE pool = ? AND host = ? AND api = 'provider' AND at >= ? GROUP BY recipe`, pool, host, since.UnixMilli())
	if err != nil {
		return nil, fmt.Errorf("telemetry: provider use: %w", err)
	}
	defer rows.Close()
	out := map[string]ProviderUse{}
	for rows.Next() {
		var member string
		var u ProviderUse
		if err := rows.Scan(&member, &u.Calls, &u.Tokens, &u.DurationMS); err != nil {
			return nil, fmt.Errorf("telemetry: provider use: %w", err)
		}
		out[member] = u
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("telemetry: provider use: %w", err)
	}
	return out, nil
}

// PoolClient is what one Client asked of a Pool: how many requests, and when it last did.
type PoolClient struct {
	Client   string    `json:"client"`
	Requests int       `json:"requests"`
	Last     time.Time `json:"last"`
}

// PoolClients lists the Clients whose requests named pool on host since since, the most active first (ties by name).
func (s *Store) PoolClients(host, pool string, since time.Time) ([]PoolClient, error) {
	rows, err := s.read.Query(`SELECT client, count(*), max(at) FROM requests WHERE pool = ? AND host = ? AND at >= ?
		GROUP BY client ORDER BY count(*) DESC, client`, pool, host, since.UnixMilli())
	if err != nil {
		return nil, fmt.Errorf("telemetry: pool clients: %w", err)
	}
	defer rows.Close()
	out := []PoolClient{}
	for rows.Next() {
		var c PoolClient
		var last int64
		if err := rows.Scan(&c.Client, &c.Requests, &last); err != nil {
			return nil, fmt.Errorf("telemetry: pool clients: %w", err)
		}
		c.Last = time.UnixMilli(last)
		out = append(out, c)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("telemetry: pool clients: %w", err)
	}
	return out, nil
}

// PoolRequest is one request that named a Pool: what it resolved to (Recipe: a recipe id, or plan:model for a Provider
// member) and the reason the Pool recorded.
type PoolRequest struct {
	At      time.Time `json:"at"`
	Client  string    `json:"client"`
	Recipe  string    `json:"recipe"`
	Reason  string    `json:"reason"`  // "ready", "first" or "context"
	Why     string    `json:"why"`     // for a Provider member, the Plan's state when it was chosen
	Outcome string    `json:"outcome"` // "ok", "error" or "cancelled"
	Status  int       `json:"status"`
	API     string    `json:"api"` // "provider" for a Provider call a Harness reported
	// The shape the Pool decided on, none of it content: the request's id, prompt tokens, effort and class ("" without
	// the step Strategy), the image parts it carried and the recipe that held the card ("" for none). Images and Held
	// are nil for a request recorded before they were kept.
	RequestID    string  `json:"request_id"`
	PromptTokens int     `json:"prompt_tokens"`
	Effort       string  `json:"effort"`
	Class        string  `json:"class"`
	Images       *int    `json:"images"`
	Held         *string `json:"held"`
}

// PoolRecent returns the newest n requests on host that named pool since since, newest first.
func (s *Store) PoolRecent(host, pool string, since time.Time, n int) ([]PoolRequest, error) {
	rows, err := s.read.Query(`SELECT at, client, recipe, pool_reason, pool_why, outcome, status, api,
		request_id, prompt_tokens, effort, pool_class, images, held FROM requests
		WHERE pool = ? AND host = ? AND at >= ? ORDER BY at DESC, id DESC LIMIT ?`, pool, host, since.UnixMilli(), n)
	if err != nil {
		return nil, fmt.Errorf("telemetry: pool recent: %w", err)
	}
	defer rows.Close()
	out := []PoolRequest{}
	for rows.Next() {
		var r PoolRequest
		var at int64
		if err := rows.Scan(&at, &r.Client, &r.Recipe, &r.Reason, &r.Why, &r.Outcome, &r.Status, &r.API,
			&r.RequestID, &r.PromptTokens, &r.Effort, &r.Class, &r.Images, &r.Held); err != nil {
			return nil, fmt.Errorf("telemetry: pool recent: %w", err)
		}
		r.At = time.UnixMilli(at)
		out = append(out, r)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("telemetry: pool recent: %w", err)
	}
	return out, nil
}

// Switch is one change of the Deployment on a Host that a request caused: the recipe the card held, the recipe the
// request needed, and that request.
type Switch struct {
	At     time.Time
	From   string // recipe the card held
	To     string // recipe the request needed
	Client string
	Pool   string // the Pool the request named; "" when it named an Alias or recipe
	Tokens int    // the request's prompt and output tokens
}

// Switches returns host's switches since since, oldest first: a served request whose recipe differs from the one of
// the request served before it, when a Deployment of that earlier recipe stopped for a switch between the earlier
// request's start and this one's end. A change across a restart, with no switch between, is not one.
func (s *Store) Switches(host string, since time.Time) ([]Switch, error) {
	stops := map[string][]int64{} // recipe -> ats of its switch stops, ascending
	rows, err := s.read.Query(`SELECT recipe, at FROM events WHERE host = ? AND at >= ? AND kind = 'stopped'
		AND cause = 'switch' ORDER BY at`, host, since.UnixMilli())
	if err != nil {
		return nil, fmt.Errorf("telemetry: switches: %w", err)
	}
	for rows.Next() {
		var recipe string
		var at int64
		if err := rows.Scan(&recipe, &at); err != nil {
			rows.Close()
			return nil, fmt.Errorf("telemetry: switches: %w", err)
		}
		stops[recipe] = append(stops[recipe], at)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("telemetry: switches: %w", err)
	}
	rows, err = s.read.Query(`SELECT at, duration_ms, recipe, client, pool, prompt_tokens + output_tokens FROM requests
		WHERE host = ? AND at >= ? AND deployment != '' ORDER BY at, id`, host, since.UnixMilli())
	if err != nil {
		return nil, fmt.Errorf("telemetry: switches: %w", err)
	}
	defer rows.Close()
	var out []Switch
	prevRecipe, prevAt := "", int64(0)
	for rows.Next() {
		var at, dur int64
		var sw Switch
		if err := rows.Scan(&at, &dur, &sw.To, &sw.Client, &sw.Pool, &sw.Tokens); err != nil {
			return nil, fmt.Errorf("telemetry: switches: %w", err)
		}
		if prevRecipe != "" && sw.To != prevRecipe {
			at0 := stops[prevRecipe]
			if i, _ := slices.BinarySearch(at0, prevAt); i < len(at0) && at0[i] <= at+dur {
				sw.At, sw.From = time.UnixMilli(at), prevRecipe
				out = append(out, sw)
			}
		}
		prevRecipe, prevAt = sw.To, at
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("telemetry: switches: %w", err)
	}
	return out, nil
}

// Loads counts, per recipe, the times a Deployment of it became Ready on host since since, whoever asked for it.
func (s *Store) Loads(host string, since time.Time) (map[string]int, error) {
	rows, err := s.read.Query(`SELECT recipe, count(*) FROM events WHERE host = ? AND at >= ? AND kind = 'ready'
		GROUP BY recipe`, host, since.UnixMilli())
	if err != nil {
		return nil, fmt.Errorf("telemetry: loads: %w", err)
	}
	defer rows.Close()
	out := map[string]int{}
	for rows.Next() {
		var recipe string
		var n int
		if err := rows.Scan(&recipe, &n); err != nil {
			return nil, fmt.Errorf("telemetry: loads: %w", err)
		}
		out[recipe] = n
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("telemetry: loads: %w", err)
	}
	return out, nil
}

// StepUse is what a Pool's step Strategy did to the requests of one class over a window: how many it saw, how many it
// dropped a member from (or, in shadow, would have), and how those and the others ended.
type StepUse struct {
	Class     string `json:"class"`
	Requests  int    `json:"requests"`
	Rerouted  int    `json:"rerouted"`           // requests it dropped a member from, or would have
	OK        int    `json:"ok"`                 // of all requests
	Errors    int    `json:"errors"`             //
	Cancelled int    `json:"cancelled"`          //
	ReOK      int    `json:"rerouted_ok"`        // of the rerouted ones
	ReErrors  int    `json:"rerouted_errors"`    //
	ReCancels int    `json:"rerouted_cancelled"` //
}

// PoolStepUse reads StepUse per class for the Pool on host since the time given: requests that carry a class.
// "none-fit" is no reroute: the Strategy kept every member.
func (s *Store) PoolStepUse(host, pool string, since time.Time) ([]StepUse, error) {
	rows, err := s.read.Query(`SELECT pool_class, pool_dropped NOT IN ('', 'none-fit'), outcome, count(*) FROM requests
		WHERE pool = ? AND host = ? AND at >= ? AND pool_class != '' GROUP BY 1, 2, 3 ORDER BY 1`, pool, host, since.UnixMilli())
	if err != nil {
		return nil, fmt.Errorf("telemetry: pool step use: %w", err)
	}
	defer rows.Close()
	out := []StepUse{}
	for rows.Next() {
		var class, outcome string
		var re bool
		var n int
		if err := rows.Scan(&class, &re, &outcome, &n); err != nil {
			return nil, fmt.Errorf("telemetry: pool step use: %w", err)
		}
		if len(out) == 0 || out[len(out)-1].Class != class {
			out = append(out, StepUse{Class: class})
		}
		u := &out[len(out)-1]
		u.Requests += n
		if re {
			u.Rerouted += n
		}
		switch {
		case outcome == "ok":
			u.OK += n
			if re {
				u.ReOK += n
			}
		case outcome == "cancelled":
			u.Cancelled += n
			if re {
				u.ReCancels += n
			}
		default:
			u.Errors += n
			if re {
				u.ReErrors += n
			}
		}
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("telemetry: pool step use: %w", err)
	}
	return out, nil
}
