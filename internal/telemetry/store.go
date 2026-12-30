package telemetry

import (
	"database/sql"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"time"

	_ "modernc.org/sqlite"
)

// Store is the telemetry database. SQLite admits one writer at a time, and the Sampler and the Endpoint both write, so
// db is the writer: one connection, which every INSERT, transaction and migration goes through. Reads go through read,
// a small pool of read-only connections on the same WAL file, so a slow query (the UI's 7 d Series took ~430 ms) never
// holds up the 1 s sample or a request's record(). A WAL reader sees every transaction committed before it started, so
// a row written by db is visible to the next read.
type Store struct {
	db   *sql.DB
	read *sql.DB
}

// readConns is the size of the read pool: the UI polls several routes at once, and each query needs a connection of
// its own while it runs.
const readConns = 4

// schema runs on every Open. Every statement is idempotent. transcripts holds the per-Deployment opt-in content log;
// nothing writes to it yet.
var schema = []string{
	`CREATE TABLE IF NOT EXISTS events (
		id         INTEGER PRIMARY KEY,
		at         INTEGER NOT NULL,
		host       TEXT NOT NULL,
		deployment TEXT NOT NULL,
		recipe     TEXT NOT NULL,
		kind       TEXT NOT NULL,
		cause      TEXT NOT NULL,
		vram       INTEGER NOT NULL,
		ram        INTEGER NOT NULL,
		load_ms    INTEGER NOT NULL,
		detail     TEXT NOT NULL
	)`,
	`CREATE INDEX IF NOT EXISTS events_recipe ON events (recipe, kind, at)`,
	`CREATE TABLE IF NOT EXISTS requests (
		id             INTEGER PRIMARY KEY,
		at             INTEGER NOT NULL,
		host           TEXT NOT NULL,
		deployment     TEXT NOT NULL,
		recipe         TEXT NOT NULL,
		client         TEXT NOT NULL,
		api            TEXT NOT NULL,
		status         INTEGER NOT NULL,
		outcome        TEXT NOT NULL,
		prompt_tokens  INTEGER NOT NULL,
		cached_tokens  INTEGER NOT NULL,
		output_tokens  INTEGER NOT NULL,
		ttft_ms        INTEGER NOT NULL,
		duration_ms    INTEGER NOT NULL,
		prefill_tps    REAL NOT NULL,
		decode_tps     REAL NOT NULL,
		draft_offered  INTEGER NOT NULL,
		draft_accepted INTEGER NOT NULL,
		effort         TEXT NOT NULL
	)`,
	`CREATE INDEX IF NOT EXISTS requests_recipe ON requests (recipe, at)`,
	`CREATE TABLE IF NOT EXISTS samples (
		id              INTEGER PRIMARY KEY,
		at              INTEGER NOT NULL,
		resolution      TEXT NOT NULL CHECK (resolution IN ('1s', '1m')),
		host            TEXT NOT NULL,
		deployment      TEXT NOT NULL,
		gpu             INTEGER NOT NULL,
		vram_used       INTEGER NOT NULL,
		vram_total      INTEGER NOT NULL,
		deployment_vram INTEGER NOT NULL,
		util_pct        REAL NOT NULL,
		power_w         REAL NOT NULL,
		temp_c          REAL NOT NULL,
		ram_used        INTEGER NOT NULL,
		ram_total       INTEGER NOT NULL
	)`,
	`CREATE INDEX IF NOT EXISTS samples_resolution_at ON samples (resolution, at)`,
	`CREATE TABLE IF NOT EXISTS holdings (
		at         INTEGER NOT NULL,
		host       TEXT NOT NULL,
		deployment TEXT NOT NULL,
		vram       INTEGER NOT NULL
	)`,
	`CREATE INDEX IF NOT EXISTS holdings_host_at ON holdings (host, at)`,
	`CREATE TABLE IF NOT EXISTS transcripts (
		id         INTEGER PRIMARY KEY,
		request_id INTEGER NOT NULL,
		at         INTEGER NOT NULL,
		body       TEXT NOT NULL
	)`,
	`CREATE TABLE IF NOT EXISTS verdicts (
		id      INTEGER PRIMARY KEY,
		at      INTEGER NOT NULL,
		sample  TEXT NOT NULL,
		model   TEXT NOT NULL,
		pick    TEXT NOT NULL,
		verdict TEXT NOT NULL,
		note    TEXT NOT NULL
	)`,
	`CREATE INDEX IF NOT EXISTS verdicts_pair ON verdicts (sample, model, id)`,
	`CREATE TABLE IF NOT EXISTS steps (
		id          INTEGER PRIMARY KEY,
		at          INTEGER NOT NULL,
		host        TEXT NOT NULL,
		client      TEXT NOT NULL,
		harness     TEXT NOT NULL,
		role        TEXT NOT NULL,
		pool        TEXT NOT NULL,
		member      TEXT NOT NULL,
		model       TEXT NOT NULL,
		override    TEXT NOT NULL,
		outcome     TEXT NOT NULL,
		duration_ms INTEGER NOT NULL
	)`,
	`CREATE INDEX IF NOT EXISTS steps_at ON steps (host, at)`,
	// The folder each Harness session said it runs in, by the Client that said it.
	`CREATE TABLE IF NOT EXISTS sessions (
		client  TEXT NOT NULL,
		session TEXT NOT NULL,
		at      INTEGER NOT NULL,
		cwd     TEXT NOT NULL,
		PRIMARY KEY (client, session)
	) WITHOUT ROWID`,
}

// columns are added after the schema to tables created before them: Open adds each one a table lacks. Each
// declaration has a default, so rows written before it read as that.
var columns = []struct{ table, name, decl string }{
	{"requests", "pool", "TEXT NOT NULL DEFAULT ''"},
	{"requests", "pool_reason", "TEXT NOT NULL DEFAULT ''"},
	{"requests", "pool_why", "TEXT NOT NULL DEFAULT ''"},
	{"requests", "request_id", "TEXT NOT NULL DEFAULT ''"},
	{"requests", "pool_class", "TEXT NOT NULL DEFAULT ''"},
	{"requests", "pool_dropped", "TEXT NOT NULL DEFAULT ''"},
	{"requests", "images", "INTEGER"},
	{"requests", "held", "TEXT"},
	{"requests", "shared", "INTEGER NOT NULL DEFAULT 0"},
	{"requests", "session", "TEXT NOT NULL DEFAULT ''"},
	{"requests", "cwd", "TEXT NOT NULL DEFAULT ''"},
	{"samples", "holders", "INTEGER NOT NULL DEFAULT 0"},
	{"steps", "session", "TEXT NOT NULL DEFAULT ''"},
	{"steps", "cwd", "TEXT NOT NULL DEFAULT ''"},
}

// indexes run after columns, since they may name one. samples_deployment indexed every row by its Deployment name, 18 MB
// at 515k rows, for PeakFor alone; samples_deployment_named replaces it with the rows that name one, which PeakFor
// reads.
var indexes = []string{
	`CREATE INDEX IF NOT EXISTS requests_pool ON requests (pool, at) WHERE pool != ''`,
	`CREATE INDEX IF NOT EXISTS requests_request_id ON requests (request_id) WHERE request_id != ''`,
	`CREATE INDEX IF NOT EXISTS samples_host_at ON samples (host, gpu, at)`,
	`DROP INDEX IF EXISTS samples_deployment`,
	`CREATE INDEX IF NOT EXISTS samples_deployment_named ON samples (deployment) WHERE deployment <> ''`,
}

// incrementalVacuum is auto_vacuum=INCREMENTAL: freed pages go to the freelist and PRAGMA incremental_vacuum hands them
// back to the file system. The mode can only be changed by a VACUUM, which Open runs once on a database made before it.
const incrementalVacuum = 2

// Open opens or creates the telemetry database at path, in WAL mode with a 5 s busy timeout, and creates the schema,
// columns and indexes that are missing. A database made before auto_vacuum=INCREMENTAL is vacuumed once to switch it,
// which takes well under a second per 100 MB. All of that runs on the writer before the read-only pool opens, so a
// reader never meets a half-migrated file. The parent directory is created with mode 0700.
func Open(path string) (*Store, error) {
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return nil, fmt.Errorf("telemetry: %w", err)
	}
	db, err := sql.Open("sqlite", "file:"+path+"?_pragma=auto_vacuum(2)&_pragma=busy_timeout(5000)&_pragma=journal_mode(WAL)")
	if err != nil {
		return nil, fmt.Errorf("telemetry: open %s: %w", path, err)
	}
	db.SetMaxOpenConns(1)
	for _, stmt := range schema {
		if _, err := db.Exec(stmt); err != nil {
			db.Close()
			return nil, fmt.Errorf("telemetry: schema: %w", err)
		}
	}
	for _, c := range columns {
		var n int
		if err := db.QueryRow(`SELECT count(*) FROM pragma_table_info(?) WHERE name = ?`, c.table, c.name).Scan(&n); err != nil {
			db.Close()
			return nil, fmt.Errorf("telemetry: schema: %s.%s: %w", c.table, c.name, err)
		}
		if n > 0 {
			continue
		}
		if _, err := db.Exec(`ALTER TABLE ` + c.table + ` ADD COLUMN ` + c.name + ` ` + c.decl); err != nil {
			db.Close()
			return nil, fmt.Errorf("telemetry: schema: add %s.%s: %w", c.table, c.name, err)
		}
	}
	for _, stmt := range indexes {
		if _, err := db.Exec(stmt); err != nil {
			db.Close()
			return nil, fmt.Errorf("telemetry: schema: %w", err)
		}
	}
	// The pragma in the DSN only sets the mode of a database that has no tables yet; an older one needs the VACUUM.
	var mode int
	if err := db.QueryRow(`PRAGMA auto_vacuum`).Scan(&mode); err != nil {
		db.Close()
		return nil, fmt.Errorf("telemetry: auto_vacuum: %w", err)
	}
	if mode != incrementalVacuum {
		if _, err := db.Exec(`VACUUM`); err != nil {
			db.Close()
			return nil, fmt.Errorf("telemetry: vacuum: %w", err)
		}
	}
	read, err := sql.Open("sqlite", "file:"+path+"?mode=ro&_pragma=query_only(1)&_pragma=busy_timeout(5000)")
	if err != nil {
		db.Close()
		return nil, fmt.Errorf("telemetry: open %s read-only: %w", path, err)
	}
	read.SetMaxOpenConns(readConns)
	return &Store{db: db, read: read}, nil
}

// releaseFreePages hands the freelist back to the file system. It does nothing in a database that is not in
// auto_vacuum=INCREMENTAL mode. The pragma frees a page per step, so the rows are read to the end.
func (s *Store) releaseFreePages() error {
	rows, err := s.db.Query(`PRAGMA incremental_vacuum`)
	if err != nil {
		return err
	}
	for rows.Next() {
	}
	return errors.Join(rows.Err(), rows.Close())
}

// Close closes the database. Stop every writer first.
func (s *Store) Close() error {
	return errors.Join(s.read.Close(), s.db.Close())
}

// insert runs one INSERT and wraps its error with what was being written.
func (s *Store) insert(what, query string, args ...any) error {
	if _, err := s.db.Exec(query, args...); err != nil {
		return fmt.Errorf("telemetry: add %s: %w", what, err)
	}
	return nil
}

// AddEvent records one Event.
func (s *Store) AddEvent(e Event) error {
	return s.insert("event", `INSERT INTO events (at, host, deployment, recipe, kind, cause, vram, ram, load_ms, detail)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		e.At.UnixMilli(), e.Host, e.Deployment, e.Recipe, e.Kind, e.Cause, e.VRAM, e.RAM, e.LoadMS, e.Detail)
}

// AddRequest records the measurements of one inference request.
func (s *Store) AddRequest(r Request) error {
	return s.insert("request", `INSERT INTO requests (at, host, deployment, recipe, client, api, status, outcome,
		prompt_tokens, cached_tokens, output_tokens, ttft_ms, duration_ms, prefill_tps, decode_tps,
		draft_offered, draft_accepted, effort, pool, pool_reason, pool_why, request_id, pool_class, pool_dropped, shared, images, held, session, cwd)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		r.At.UnixMilli(), r.Host, r.Deployment, r.Recipe, r.Client, r.API, r.Status, r.Outcome,
		r.PromptTokens, r.CachedTokens, r.OutputTokens, r.TTFTMS, r.DurationMS, r.PrefillTPS, r.DecodeTPS,
		r.DraftOffered, r.DraftAccepted, r.Effort, r.Pool, r.PoolReason, r.PoolWhy, r.RequestID, r.PoolClass, r.PoolDropped, r.Shared, r.Images, r.Held,
		r.Session, r.Cwd)
}

// SetSession records that client's session runs in the folder cwd from at on. One it is already known to run in writes
// nothing.
func (s *Store) SetSession(client, session, cwd string, at time.Time) error {
	return s.insert("session", `INSERT INTO sessions (client, session, at, cwd) VALUES (?, ?, ?, ?)
		ON CONFLICT (client, session) DO UPDATE SET at = excluded.at, cwd = excluded.cwd WHERE cwd <> excluded.cwd`,
		client, session, at.UnixMilli(), cwd)
}

// SessionCwd is the folder client's session said it runs in, "" when it never said.
func (s *Store) SessionCwd(client, session string) (string, error) {
	var cwd string
	err := s.read.QueryRow(`SELECT cwd FROM sessions WHERE client = ? AND session = ?`, client, session).Scan(&cwd)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return "", fmt.Errorf("telemetry: session: %w", err)
	}
	return cwd, nil
}

// AddStep records one Step a Harness reported.
func (s *Store) AddStep(x Step) error {
	return s.insert("step", `INSERT INTO steps (at, host, client, harness, role, pool, member, model, override, outcome,
		duration_ms, session, cwd) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		x.At.UnixMilli(), x.Host, x.Client, x.Harness, x.Role, x.Pool, x.Member, x.Model, x.Override, x.Outcome, x.DurationMS,
		x.Session, x.Cwd)
}

// AddSample records one 1 s sample of one GPU.
func (s *Store) AddSample(x Sample) error {
	return s.insert("sample", `INSERT INTO samples (at, resolution, host, deployment, gpu, vram_used, vram_total,
		deployment_vram, util_pct, power_w, temp_c, ram_used, ram_total, holders)
		VALUES (?, '1s', ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		x.At.UnixMilli(), x.Host, x.Deployment, x.GPU, x.VRAMUsed, x.VRAMTotal, x.DeploymentVRAM,
		x.UtilPct, x.PowerW, x.TempC, x.RAMUsed, x.RAMTotal, x.Holders)
}

// AddHoldings records the card bytes each Deployment held at a tick of host's sampler that found the card shared (a
// Sample with Holders above 1): once per tick, not per GPU. They are kept for a day, like the 1 s samples.
func (s *Store) AddHoldings(at time.Time, host string, held map[string]uint64) error {
	for name, vram := range held {
		if err := s.insert("holding", `INSERT INTO holdings (at, host, deployment, vram) VALUES (?, ?, ?, ?)`,
			at.UnixMilli(), host, name, vram); err != nil {
			return err
		}
	}
	return nil
}

// Holdings returns the card bytes each Deployment held at the sample of host taken at at, by Deployment name; empty
// when the card was not shared then.
func (s *Store) Holdings(host string, at time.Time) (map[string]uint64, error) {
	rows, err := s.read.Query(`SELECT deployment, vram FROM holdings WHERE host = ? AND at = ?`, host, at.UnixMilli())
	if err != nil {
		return nil, fmt.Errorf("telemetry: holdings: %w", err)
	}
	defer rows.Close()
	out := map[string]uint64{}
	for rows.Next() {
		var name string
		var v uint64
		if err := rows.Scan(&name, &v); err != nil {
			return nil, fmt.Errorf("telemetry: holdings: %w", err)
		}
		out[name] = v
	}
	return out, rows.Err()
}

// LatestSample returns the newest 1 s sample of host taken at or after since. ok is false when there is none.
func (s *Store) LatestSample(host string, since time.Time) (Sample, bool, error) {
	var x Sample
	var at int64
	err := s.read.QueryRow(`SELECT at, deployment, gpu, vram_used, vram_total, deployment_vram, util_pct, power_w, temp_c, ram_used, ram_total, holders
		FROM samples WHERE resolution = '1s' AND host = ? AND at >= ? ORDER BY at DESC, id DESC LIMIT 1`,
		host, since.UnixMilli()).Scan(&at, &x.Deployment, &x.GPU, &x.VRAMUsed, &x.VRAMTotal, &x.DeploymentVRAM,
		&x.UtilPct, &x.PowerW, &x.TempC, &x.RAMUsed, &x.RAMTotal, &x.Holders)
	if errors.Is(err, sql.ErrNoRows) {
		return Sample{}, false, nil
	}
	if err != nil {
		return Sample{}, false, fmt.Errorf("telemetry: latest sample: %w", err)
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

// otherVRAM is what other processes hold in a row of samples. On a shared card (ADR 0021) that is the usage less every
// holder's, not just the sample's Deployment's.
const otherVRAM = `MAX(vram_used - deployment_vram - COALESCE((SELECT SUM(h.vram) FROM holdings h
			WHERE h.host = samples.host AND h.at = samples.at AND h.deployment <> samples.deployment), 0), 0)`

// MedianOther returns the median of the VRAM other processes held on host's card in the 1 s samples taken at or after
// since, or in the latest least samples when there are fewer, none older than oldest. Of an even count it is the higher
// of the middle two. It is 0 when there is no such sample.
func (s *Store) MedianOther(host string, since, oldest time.Time, least int) (uint64, error) {
	fail := func(err error) (uint64, error) { return 0, fmt.Errorf("telemetry: median other: %w", err) }
	rows, err := s.read.Query(`SELECT at, `+otherVRAM+` FROM samples WHERE resolution = '1s' AND host = ? AND at >= ?
		ORDER BY at DESC, id DESC`, host, oldest.UnixMilli())
	if err != nil {
		return fail(err)
	}
	defer rows.Close()
	var others []int64
	for rows.Next() {
		var at, other int64
		if err := rows.Scan(&at, &other); err != nil {
			return fail(err)
		}
		if at < since.UnixMilli() && len(others) >= least {
			break
		}
		others = append(others, other)
	}
	if err := rows.Err(); err != nil {
		return fail(err)
	}
	if len(others) == 0 {
		return 0, nil
	}
	slices.Sort(others)
	return uint64(others[len(others)/2]), nil
}

// LeastOther returns the least VRAM other processes held on host's card in the 1 s samples taken at or after since:
// each sample's usage less its deployment's (and the other holders' of a shared card), 0 when they hold it all. It is 0 when there is no such sample.
func (s *Store) LeastOther(host string, since time.Time) (uint64, error) {
	var other int64
	err := s.read.QueryRow(`SELECT COALESCE(MIN(`+otherVRAM+`), 0)
		FROM samples WHERE resolution = '1s' AND host = ? AND at >= ?`, host, since.UnixMilli()).Scan(&other)
	if err != nil {
		return 0, fmt.Errorf("telemetry: least other: %w", err)
	}
	return uint64(other), nil
}

// OtherBetween returns the least VRAM other processes held on host's card in the samples, of either resolution, taken
// from at or after from and before to: each sample's usage less its deployment's, 0 when they hold it all. ok is false
// when there is no such sample. A Deployment's own bytes are not the shared card's (ADR 0021) here, so on a shared card
// the figure runs high; it is a trend, not a fit.
func (s *Store) OtherBetween(host string, from, to time.Time) (other uint64, ok bool, err error) {
	var n int
	var least sql.NullInt64
	err = s.read.QueryRow(`SELECT COUNT(*), MIN(MAX(vram_used - deployment_vram, 0)) FROM samples
		WHERE host = ? AND at >= ? AND at < ?`, host, from.UnixMilli(), to.UnixMilli()).Scan(&n, &least)
	if err != nil {
		return 0, false, fmt.Errorf("telemetry: other between: %w", err)
	}
	return uint64(least.Int64), n > 0, nil
}
