package telemetry

import (
	"database/sql"
	"errors"
	"fmt"
	"time"
)

// readPage caps the rows one EventsAfter or RequestsAfter call returns. A client that is behind reads the rest in
// further calls.
const readPage = 500

// StoredEvent is an Event with its row id.
type StoredEvent struct {
	ID int64 `json:"id"`
	Event
}

// StoredRequest is a Request with its row id.
type StoredRequest struct {
	ID int64 `json:"id"`
	Request
}

// Series is column data for one Host, oldest first. T is Unix seconds and Step is in seconds. A gap is a jump longer
// than max(3 steps, 30 s) and gets one row of nils, at the first missing bucket.
type Series struct {
	Step           int        `json:"step"`
	T              []int64    `json:"t"`
	VRAMUsed       []*uint64  `json:"vram_used"`
	VRAMTotal      []*uint64  `json:"vram_total"`
	DeploymentVRAM []*uint64  `json:"deployment_vram"`
	Deployment     []string   `json:"deployment"`
	PowerW         []*float64 `json:"power_w"`
	TempC          []*float64 `json:"temp_c"`
	UtilPct        []*float64 `json:"util_pct"`
	RAMUsed        []*uint64  `json:"ram_used"`
	RAMTotal       []*uint64  `json:"ram_total"`
	// Holdings is, per row, the card bytes each Deployment held while the card was shared (ADR 0021), by Deployment
	// name; null where it was not, and for rows older than the day the holdings are kept.
	Holdings []map[string]uint64 `json:"holdings"`
}

// add appends the row of bucket t. A nil x is a gap: every column gets a nil.
func (s *Series) add(t int64, x *Sample, deployment string) {
	s.T = append(s.T, t)
	s.Deployment = append(s.Deployment, deployment)
	s.Holdings = append(s.Holdings, nil)
	if x == nil {
		s.VRAMUsed = append(s.VRAMUsed, nil)
		s.VRAMTotal = append(s.VRAMTotal, nil)
		s.DeploymentVRAM = append(s.DeploymentVRAM, nil)
		s.PowerW = append(s.PowerW, nil)
		s.TempC = append(s.TempC, nil)
		s.UtilPct = append(s.UtilPct, nil)
		s.RAMUsed = append(s.RAMUsed, nil)
		s.RAMTotal = append(s.RAMTotal, nil)
		return
	}
	s.VRAMUsed = append(s.VRAMUsed, &x.VRAMUsed)
	s.VRAMTotal = append(s.VRAMTotal, &x.VRAMTotal)
	s.DeploymentVRAM = append(s.DeploymentVRAM, &x.DeploymentVRAM)
	s.PowerW = append(s.PowerW, &x.PowerW)
	s.TempC = append(s.TempC, &x.TempC)
	s.UtilPct = append(s.UtilPct, &x.UtilPct)
	s.RAMUsed = append(s.RAMUsed, &x.RAMUsed)
	s.RAMTotal = append(s.RAMTotal, &x.RAMTotal)
}

// newSeries returns an empty Series whose columns are non-nil, so it encodes as arrays rather than null.
func newSeries(step int) Series {
	return Series{
		Step:           step,
		T:              []int64{},
		VRAMUsed:       []*uint64{},
		VRAMTotal:      []*uint64{},
		DeploymentVRAM: []*uint64{},
		Deployment:     []string{},
		PowerW:         []*float64{},
		TempC:          []*float64{},
		UtilPct:        []*float64{},
		RAMUsed:        []*uint64{},
		RAMTotal:       []*uint64{},
		Holdings:       []map[string]uint64{},
	}
}

// Series reads host's samples taken in [from, to), bucketed to step, from GPU 0 only: the card is single-GPU for now.
// A step of one second reads '1s' rows only; a longer step reads '1s' and '1m' rows. Within a bucket, MAX is taken for
// the VRAM columns and AVG for the rest. Deployment is the one named by the newest row of the bucket that names one.
func (s *Store) Series(host string, from, to time.Time, step time.Duration) (Series, error) {
	secs := int64(step / time.Second)
	if secs < 1 {
		return Series{}, fmt.Errorf("telemetry: series step %v is under one second", step)
	}
	res := `resolution = '1s'`
	if secs > 1 {
		res = `resolution IN ('1s', '1m')`
	}
	deps, err := s.bucketDeployments(host, res, secs, from, to)
	if err != nil {
		return Series{}, err
	}

	rows, err := s.read.Query(`SELECT (at / 1000 / ?) * ? AS bucket,
		MAX(vram_used), MAX(vram_total), MAX(deployment_vram),
		AVG(power_w), AVG(temp_c), AVG(util_pct), AVG(ram_used), AVG(ram_total)
		FROM samples WHERE `+res+` AND gpu = 0 AND host = ? AND at >= ? AND at < ?
		GROUP BY bucket ORDER BY bucket`, secs, secs, host, from.UnixMilli(), to.UnixMilli())
	if err != nil {
		return Series{}, fmt.Errorf("telemetry: series: %w", err)
	}
	defer rows.Close()

	out := newSeries(int(secs))
	var prev int64
	for rows.Next() {
		var b, vu, vt, dv int64
		var pw, tc, ut, ru, rt float64
		if err := rows.Scan(&b, &vu, &vt, &dv, &pw, &tc, &ut, &ru, &rt); err != nil {
			return Series{}, fmt.Errorf("telemetry: series: %w", err)
		}
		if len(out.T) > 0 && b-prev > max(3*secs, 30) {
			out.add(prev+secs, nil, "")
		}
		prev = b
		out.add(b, &Sample{
			VRAMUsed:       uint64(vu),
			VRAMTotal:      uint64(vt),
			DeploymentVRAM: uint64(dv),
			PowerW:         pw,
			TempC:          tc,
			UtilPct:        ut,
			RAMUsed:        uint64(ru),
			RAMTotal:       uint64(rt),
		}, deps[b])
	}
	if err := rows.Err(); err != nil {
		return Series{}, fmt.Errorf("telemetry: series: %w", err)
	}
	if err := s.addHoldings(&out, host, secs, from, to); err != nil {
		return Series{}, err
	}
	return out, nil
}

// bucketDeployments maps each bucket of [from, to) at step secs to the Deployment named by its newest row that names
// one. res is the resolution filter Series builds.
func (s *Store) bucketDeployments(host, res string, secs int64, from, to time.Time) (map[int64]string, error) {
	// A rolled-up minute's rows share one at, so ties on at go to the highest id: the order rollupSQL inserted them in.
	rows, err := s.read.Query(`SELECT bucket, deployment FROM (
			SELECT (at / 1000 / ?) * ? AS bucket, deployment,
				ROW_NUMBER() OVER (PARTITION BY (at / 1000 / ?) * ? ORDER BY at DESC, id DESC) AS newest
			FROM samples WHERE `+res+` AND gpu = 0 AND host = ? AND at >= ? AND at < ? AND deployment <> ''
		) WHERE newest = 1`, secs, secs, secs, secs, host, from.UnixMilli(), to.UnixMilli())
	if err != nil {
		return nil, fmt.Errorf("telemetry: series deployments: %w", err)
	}
	defer rows.Close()
	deps := map[int64]string{}
	for rows.Next() {
		var bucket int64
		var dep string
		if err := rows.Scan(&bucket, &dep); err != nil {
			return nil, fmt.Errorf("telemetry: series deployments: %w", err)
		}
		deps[bucket] = dep
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("telemetry: series deployments: %w", err)
	}
	return deps, nil
}

// EventsBetween returns host's events taken in [from, to), oldest first.
func (s *Store) EventsBetween(host string, from, to time.Time) ([]StoredEvent, error) {
	return s.queryEvents(`SELECT id, at, host, deployment, recipe, kind, cause, vram, ram, load_ms, detail
		FROM events WHERE host = ? AND at >= ? AND at < ? ORDER BY at, id`, host, from.UnixMilli(), to.UnixMilli())
}

// EventsAfter returns up to readPage of host's events with an id above id, oldest first.
func (s *Store) EventsAfter(host string, id int64) ([]StoredEvent, error) {
	return s.queryEvents(`SELECT id, at, host, deployment, recipe, kind, cause, vram, ram, load_ms, detail
		FROM events WHERE host = ? AND id > ? ORDER BY id LIMIT ?`, host, id, readPage)
}

func (s *Store) queryEvents(query string, args ...any) ([]StoredEvent, error) {
	rows, err := s.read.Query(query, args...)
	if err != nil {
		return nil, fmt.Errorf("telemetry: events: %w", err)
	}
	defer rows.Close()
	out := []StoredEvent{}
	for rows.Next() {
		var x StoredEvent
		var at int64
		if err := rows.Scan(&x.ID, &at, &x.Host, &x.Deployment, &x.Recipe, &x.Kind, &x.Cause, &x.VRAM, &x.RAM, &x.LoadMS, &x.Detail); err != nil {
			return nil, fmt.Errorf("telemetry: events: %w", err)
		}
		x.At = time.UnixMilli(at)
		out = append(out, x)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("telemetry: events: %w", err)
	}
	return out, nil
}

// Requests returns up to limit of host's requests, newest first. Only rows with an id below before are returned;
// before 0 means no bound. The caller clamps limit.
func (s *Store) Requests(host string, limit int, before int64) ([]StoredRequest, error) {
	return s.queryRequests(`SELECT id, at, host, deployment, recipe, client, api, status, outcome, prompt_tokens,
		cached_tokens, output_tokens, ttft_ms, duration_ms, prefill_tps, decode_tps, draft_offered, draft_accepted, effort, pool, pool_reason, pool_why, request_id, pool_class, pool_dropped, shared, session, cwd
		FROM requests WHERE host = ? AND (? = 0 OR id < ?) ORDER BY id DESC LIMIT ?`, host, before, before, limit)
}

// RequestsSince returns up to limit of host's requests at or after since, newest first.
func (s *Store) RequestsSince(host string, since time.Time, limit int) ([]StoredRequest, error) {
	return s.queryRequests(`SELECT id, at, host, deployment, recipe, client, api, status, outcome, prompt_tokens,
		cached_tokens, output_tokens, ttft_ms, duration_ms, prefill_tps, decode_tps, draft_offered, draft_accepted, effort, pool, pool_reason, pool_why, request_id, pool_class, pool_dropped, shared, session, cwd
		FROM requests WHERE host = ? AND at >= ? ORDER BY id DESC LIMIT ?`, host, since.UnixMilli(), limit)
}

// Who narrows requests to the ones of one Client, "" for any, and to the ones of one folder: nil for any, "" for the
// ones whose folder is not known.
type Who struct {
	Client string
	Cwd    *string
}

// is reports whether a request of client from cwd is one of w's.
func (w Who) is(client, cwd string) bool {
	return (w.Client == "" || w.Client == client) && (w.Cwd == nil || *w.Cwd == cwd)
}

// ServedFilter picks requests an engine served: Deployment "" stands for any, and Before is a row id the rows must be
// below, 0 for no bound.
type ServedFilter struct {
	From, To time.Time
	Who
	Deployment string
	Before     int64
}

// Served returns up to limit of the requests an engine of host was serving at any point of [f.From, f.To), so one asked
// before From that was still running then is among them, newest first.
func (s *Store) Served(host string, f ServedFilter, limit int) ([]StoredRequest, error) {
	return s.queryRequests(`SELECT id, at, host, deployment, recipe, client, api, status, outcome, prompt_tokens,
		cached_tokens, output_tokens, ttft_ms, duration_ms, prefill_tps, decode_tps, draft_offered, draft_accepted, effort, pool, pool_reason, pool_why, request_id, pool_class, pool_dropped, shared, session, cwd
		FROM requests WHERE host = ? AND api <> 'provider' AND deployment <> '' AND at < ? AND at + duration_ms > ?
		AND (? = '' OR client = ?) AND (? IS NULL OR cwd = ?) AND (? = '' OR deployment = ?) AND (? = 0 OR id < ?) ORDER BY id DESC LIMIT ?`,
		host, f.To.UnixMilli(), f.From.UnixMilli(), f.Client, f.Client, f.Cwd, f.Cwd, f.Deployment, f.Deployment, f.Before, f.Before, limit)
}

// RequestsAfter returns up to readPage of host's requests with an id above id, oldest first.
func (s *Store) RequestsAfter(host string, id int64) ([]StoredRequest, error) {
	return s.queryRequests(`SELECT id, at, host, deployment, recipe, client, api, status, outcome, prompt_tokens,
		cached_tokens, output_tokens, ttft_ms, duration_ms, prefill_tps, decode_tps, draft_offered, draft_accepted, effort, pool, pool_reason, pool_why, request_id, pool_class, pool_dropped, shared, session, cwd
		FROM requests WHERE host = ? AND id > ? ORDER BY id LIMIT ?`, host, id, readPage)
}

func (s *Store) queryRequests(query string, args ...any) ([]StoredRequest, error) {
	rows, err := s.read.Query(query, args...)
	if err != nil {
		return nil, fmt.Errorf("telemetry: requests: %w", err)
	}
	defer rows.Close()
	out := []StoredRequest{}
	for rows.Next() {
		var x StoredRequest
		var at int64
		if err := rows.Scan(&x.ID, &at, &x.Host, &x.Deployment, &x.Recipe, &x.Client, &x.API, &x.Status, &x.Outcome,
			&x.PromptTokens, &x.CachedTokens, &x.OutputTokens, &x.TTFTMS, &x.DurationMS, &x.PrefillTPS, &x.DecodeTPS,
			&x.DraftOffered, &x.DraftAccepted, &x.Effort, &x.Pool, &x.PoolReason, &x.PoolWhy, &x.RequestID, &x.PoolClass, &x.PoolDropped, &x.Shared,
			&x.Session, &x.Cwd); err != nil {
			return nil, fmt.Errorf("telemetry: requests: %w", err)
		}
		x.At = time.UnixMilli(at)
		out = append(out, x)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("telemetry: requests: %w", err)
	}
	return out, nil
}

// LastIDs returns the newest event and request ids of host, or 0 for each when there are none.
func (s *Store) LastIDs(host string) (event, request int64, err error) {
	err = s.read.QueryRow(`SELECT COALESCE((SELECT MAX(id) FROM events WHERE host = ?), 0),
		COALESCE((SELECT MAX(id) FROM requests WHERE host = ?), 0)`, host, host).Scan(&event, &request)
	if err != nil {
		return 0, 0, fmt.Errorf("telemetry: last ids: %w", err)
	}
	return event, request, nil
}

// addHoldings fills out.Holdings from the holdings table: the most each Deployment held in each bucket.
func (s *Store) addHoldings(out *Series, host string, secs int64, from, to time.Time) error {
	rows, err := s.read.Query(`SELECT (at / 1000 / ?) * ? AS bucket, deployment, MAX(vram) FROM holdings
		WHERE host = ? AND at >= ? AND at < ? GROUP BY bucket, deployment`, secs, secs, host, from.UnixMilli(), to.UnixMilli())
	if err != nil {
		return fmt.Errorf("telemetry: series holdings: %w", err)
	}
	defer rows.Close()
	at := make(map[int64]int, len(out.T))
	for i, t := range out.T {
		at[t] = i
	}
	for rows.Next() {
		var b int64
		var name string
		var v uint64
		if err := rows.Scan(&b, &name, &v); err != nil {
			return fmt.Errorf("telemetry: series holdings: %w", err)
		}
		i, ok := at[b]
		if !ok {
			continue
		}
		if out.Holdings[i] == nil {
			out.Holdings[i] = map[string]uint64{}
		}
		out.Holdings[i][name] = v
	}
	return rows.Err()
}

// NewestSample returns the newest GPU 0 sample of host at any resolution, the last one written when several share a
// timestamp. ok is false when host has none.
func (s *Store) NewestSample(host string) (Sample, bool, error) {
	var x Sample
	var at int64
	err := s.read.QueryRow(`SELECT at, deployment, gpu, vram_used, vram_total, deployment_vram, util_pct, power_w, temp_c, ram_used, ram_total, holders
		FROM samples WHERE host = ? AND gpu = 0 ORDER BY at DESC, id DESC LIMIT 1`, host).Scan(&at, &x.Deployment, &x.GPU, &x.VRAMUsed,
		&x.VRAMTotal, &x.DeploymentVRAM, &x.UtilPct, &x.PowerW, &x.TempC, &x.RAMUsed, &x.RAMTotal, &x.Holders)
	if errors.Is(err, sql.ErrNoRows) {
		return Sample{}, false, nil
	}
	if err != nil {
		return Sample{}, false, fmt.Errorf("telemetry: newest sample: %w", err)
	}
	x.At = time.UnixMilli(at)
	x.Host = host
	if x.Holders > 1 {
		if x.Holdings, err = s.Holdings(host, x.At); err != nil {
			return Sample{}, false, err
		}
	}
	return x, true, nil
}
