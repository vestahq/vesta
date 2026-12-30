// Package telemetry keeps the record of what ran on a Host and how it behaved: Events, Request records, Samples and
// their rollups, in SQLite. Times are stored as Unix milliseconds.
package telemetry

import "time"

// Event kinds: the values of Event.Kind.
const (
	KindRequested    = "requested"
	KindReady        = "ready"
	KindDrained      = "drained"
	KindStopped      = "stopped"
	KindFailed       = "failed"
	KindClaimStarted = "claim_started"
	KindClaimEnded   = "claim_ended"
	KindGPULost      = "gpu_lost" // a card that was seen has gone missing; names no Deployment
	KindGPUBack      = "gpu_back"
	KindGPUUnusable  = "gpu_unusable" // NVML does not start, so no card answers; names no Deployment
	KindGPUUsable    = "gpu_usable"
	KindMeasured     = "measured" // the peak card memory a prove run measured past load; not a run of its own
)

// CauseGPULost is the Cause of a failed Deployment whose engine died with its card, and of the gpu_lost and
// gpu_back events.
const CauseGPULost = "gpu-lost"

// CauseGPUUnusable is the Cause of a start refused because nvidia-smi cannot start NVML (a driver/library version
// mismatch, a driver not loaded), and of the gpu_unusable and gpu_usable events.
const CauseGPUUnusable = "gpu-unusable"

// CauseProve is the Cause of a measured event: the peak a prove run observed.
const CauseProve = "prove"

// Event is a change in a Deployment's life, with its cause and the resources it held. A claim event names no
// Deployment and no Recipe; its Cause is "claim:<rule>".
type Event struct {
	At         time.Time `json:"at"`
	Host       string    `json:"host"`
	Deployment string    `json:"deployment"`
	Recipe     string    `json:"recipe"`
	Kind       string    `json:"kind"`
	// Cause is one of "client:<name>", "cli", "start", "switch", "berth", "claim:<rule>", "claim-ended", "restore", "oom",
	// "gpu-lost", "gpu-unusable", "prove", "exit:<code>", "timeout".
	Cause string `json:"cause"`
	// VRAM is the card bytes held at the moment of the event, 0 if unknown.
	VRAM uint64 `json:"vram"`
	RAM  uint64 `json:"ram"`
	// LoadMS is set on Ready only: grant -> ready; the wait for the card grant is not included.
	LoadMS int64  `json:"load_ms"`
	Detail string `json:"detail"`
}

// Request is the measurement of one inference request. Its content is never stored. A Provider call a Harness made
// and reported (API "provider", ADR 0013) has no Deployment, and Recipe holds what it called: the Pool member as
// plan:model when a Pool chose it, else the Harness's provider/model.
type Request struct {
	At            time.Time `json:"at"`
	Host          string    `json:"host"`
	RequestID     string    `json:"request_id"` // the id the endpoint answered with in X-Request-Id; "" for a row made before it
	Deployment    string    `json:"deployment"`
	Recipe        string    `json:"recipe"`
	Client        string    `json:"client"`
	API           string    `json:"api"` // "chat", "completions", "embeddings", "classify", "messages", "count_tokens", "provider"
	Status        int       `json:"status"`
	Outcome       string    `json:"outcome"` // "ok", "error", "cancelled"
	PromptTokens  int       `json:"prompt_tokens"`
	CachedTokens  int       `json:"cached_tokens"`
	OutputTokens  int       `json:"output_tokens"`
	TTFTMS        int64     `json:"ttft_ms"`
	DurationMS    int64     `json:"duration_ms"`
	PrefillTPS    float64   `json:"prefill_tps"`
	DecodeTPS     float64   `json:"decode_tps"`
	DraftOffered  int       `json:"draft_offered"`
	DraftAccepted int       `json:"draft_accepted"`
	Effort        string    `json:"effort"`      // level applied after Dialect translation
	Pool          string    `json:"pool"`        // the Pool the request named; "" for an Alias or recipe
	PoolReason    string    `json:"pool_reason"` // why the Pool chose the recipe: "ready", "first" or "context"
	PoolWhy       string    `json:"pool_why"`    // for a Provider member, the Plan's state when it was chosen
	PoolClass     string    `json:"pool_class"`  // what the step Strategy took the request to ask: "tool-short", "reply-long", ...; "" without it
	// PoolDropped is the members that Strategy dropped, comma-separated; "?" before them when it only recorded what it
	// would drop (shadow), "none-fit" when it would have dropped every member and kept them all.
	PoolDropped string `json:"pool_dropped"`
	// Images is how many image parts the request carried and Held the recipe that held this Host's card when the Pool
	// decided ("" for none); nil for a request that named no Pool or was recorded before the columns. Not content.
	Images *int    `json:"-"`
	Held   *string `json:"-"`
	// Shared is true when more than one Deployment held the card at any point during the request (a Group, ADR 0021):
	// its speed is not the model's own, so speeds and peaks leave it out.
	Shared bool `json:"shared"`
	// Session is the Harness session the request was made in and Cwd the folder that session runs in, "" when the Harness
	// did not say (or the row was made before the columns). Neither is content, and neither leaves the owner's Hosts.
	Session string `json:"session"`
	Cwd     string `json:"cwd"`
}

// Override reasons: the values of Step.Override.
const (
	OverridePicked = "picked" // the owner chose the model (omp's /model or --model) over Vesta's Choice
	OverrideOff    = "off"    // the owner turned Vesta off (/vesta off)
)

// Step is one model call a Harness made for a Role and reported (POST /v1/vesta/report), whatever model served it and
// whether or not a Pool chose it; never its content. Pool and Member are the Choice Vesta made for the step. When
// Override is set the owner replaced that Choice: Model is what the call went to instead, and the call is no use of the
// member. Not a Request: a call to a Vesta model is a Step and also a Request the endpoint records as it serves it.
type Step struct {
	At         time.Time `json:"at"` // when the call ended
	Host       string    `json:"host"`
	Client     string    `json:"client"`
	Harness    string    `json:"harness"`
	Role       string    `json:"role"`
	Pool       string    `json:"pool"`     // the Pool whose Choice the step was made on; "" when Vesta made none
	Member     string    `json:"member"`   // that Pool's member, alias or plan:model
	Model      string    `json:"model"`    // provider/model the call went to
	Override   string    `json:"override"` // "", OverridePicked or OverrideOff
	Outcome    string    `json:"outcome"`  // "ok", "error", "cancelled"
	DurationMS int64     `json:"duration_ms"`
	// Session and Cwd name the Harness session the call belonged to and the directory it ran in, "" when the Harness
	// did not say. Neither is content: they let a failed Step point at the work it was part of.
	Session string `json:"session,omitempty"`
	Cwd     string `json:"cwd,omitempty"`
}

// Sample is one reading of a Host's hardware, taken while a Deployment is active or, with Deployment "", while none is.
// Samples written by the Sampler have resolution 1 s; Rollup turns old ones into 1 m rows.
type Sample struct {
	At             time.Time `json:"at"`
	Host           string    `json:"host"`
	Deployment     string    `json:"deployment"` // active Deployment name, "" if none
	GPU            int       `json:"gpu"`
	VRAMUsed       uint64    `json:"vram_used"`
	VRAMTotal      uint64    `json:"vram_total"`
	DeploymentVRAM uint64    `json:"deployment_vram"`
	UtilPct        float64   `json:"util_pct"`
	PowerW         float64   `json:"power_w"` // 0 when the driver reports none
	TempC          float64   `json:"temp_c"`
	RAMUsed        uint64    `json:"ram_used"`
	RAMTotal       uint64    `json:"ram_total"`
	// Holders is how many Deployments held card memory at the sample: 0 for an idle sample or one taken before the
	// column, 1 for a Deployment alone on the card. Above 1 the card is shared (ADR 0021) and DeploymentVRAM is no
	// proof of what the Deployment needs alone, so peaks leave the sample out; Holdings has each one's share.
	Holders int `json:"holders"`
	// Holdings is the card bytes each holder had at the sample, by Deployment name; nil unless Holders is above 1. Only
	// reads fill it (LatestSample): the Sampler writes it with AddHoldings.
	Holdings map[string]uint64 `json:"holdings,omitempty"`
}

// Peak summarises one recipe across every Deployment that ran it.
type Peak struct {
	VRAM   uint64    // max Sample.DeploymentVRAM (or Event.VRAM) for the recipe
	RAM    uint64    // max Sample.RAMUsed while the recipe was active
	LoadMS int64     // median Ready LoadMS
	Runs   int       // number of Ready events
	Last   time.Time // At of the most recent Ready event; zero if none
}
