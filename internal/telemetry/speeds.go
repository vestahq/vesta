package telemetry

import (
	"fmt"
	"slices"
	"time"
)

// Speed summarises the ok answers of one recipe on one Host.
type Speed struct {
	Runs       int       `json:"runs"`        // answers counted
	DecodeTPS  float64   `json:"decode_tps"`  // median
	PrefillTPS float64   `json:"prefill_tps"` // median over prompts with 2,000+ uncached tokens; 0 when none
	TTFTMS     int64     `json:"ttft_ms"`     // median
	Last       time.Time `json:"last"`        // the newest answer counted
	PeakVRAM   uint64    `json:"peak_vram"`   // PeakFor's VRAM; 0 when unknown
	// SharedRuns and SharedDecodeTPS are the same answers that ran on a shared card (ADR 0021), as their own series: the
	// fields above count only answers that had the card to themselves, so a Group never lowers a model's solo speed.
	SharedRuns      int     `json:"shared_runs,omitempty"`
	SharedDecodeTPS float64 `json:"shared_decode_tps,omitempty"` // median
}

// minOutput and minPrompt keep short answers and prompts from skewing decode and prefill speeds.
const (
	minOutput = 64
	minPrompt = 2000
)

// decodeSpeed is an answer's decode speed in tokens/s: the one its engine reported or, when it reported none (vLLM), its
// output tokens over the generation time, duration less time to first token. 0 when the time to first token is not
// known either: without it the prefill would count as generation.
func decodeSpeed(reported float64, tokens int, ttftMS, durationMS int64) float64 {
	if reported <= 0 && ttftMS > 0 && durationMS > ttftMS {
		return float64(tokens) / (float64(durationMS-ttftMS) / 1000)
	}
	return reported
}

// RecipeSpeeds summarises host's ok chat answers (chat, messages, responses) of 64+ tokens since since, per recipe. An
// answer counts with its decodeSpeed, and not at all without one. A time to first token of 0 is unknown and stays out of the TTFT median.
func (s *Store) RecipeSpeeds(host string, since time.Time) (map[string]Speed, error) {
	rows, err := s.read.Query(`SELECT recipe, at, prompt_tokens, cached_tokens, output_tokens, ttft_ms, duration_ms,
		prefill_tps, decode_tps, shared FROM requests WHERE host = ? AND at >= ? AND outcome = 'ok'
		AND api IN ('chat', 'messages', 'responses') AND output_tokens >= ? ORDER BY at`, host, since.UnixMilli(), minOutput)
	if err != nil {
		return nil, fmt.Errorf("telemetry: recipe speeds: %w", err)
	}
	defer rows.Close()
	type acc struct {
		decode, prefill []float64
		ttft            []int64
		sharedDecode    []float64
		last            int64
	}
	by := map[string]*acc{}
	for rows.Next() {
		var recipe string
		var at, ttft, dur int64
		var prompt, cached, out int
		var prefill, decode float64
		var shared bool
		if err := rows.Scan(&recipe, &at, &prompt, &cached, &out, &ttft, &dur, &prefill, &decode, &shared); err != nil {
			return nil, fmt.Errorf("telemetry: recipe speeds: %w", err)
		}
		if decode = decodeSpeed(decode, out, ttft, dur); decode <= 0 {
			continue
		}
		a := by[recipe]
		if a == nil {
			a = &acc{}
			by[recipe] = a
		}
		if shared {
			a.sharedDecode = append(a.sharedDecode, decode)
			continue
		}
		a.decode = append(a.decode, decode)
		if ttft > 0 { // 0 means unknown (an answer that was not streamed), not instant
			a.ttft = append(a.ttft, ttft)
		}
		if prompt-cached >= minPrompt && prefill > 0 {
			a.prefill = append(a.prefill, prefill)
		}
		a.last = at
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("telemetry: recipe speeds: %w", err)
	}
	out := make(map[string]Speed, len(by))
	for recipe, a := range by {
		sp := Speed{Runs: len(a.decode), DecodeTPS: medianFloat(a.decode), PrefillTPS: medianFloat(a.prefill),
			TTFTMS: median(a.ttft), Last: time.UnixMilli(a.last),
			SharedRuns: len(a.sharedDecode), SharedDecodeTPS: medianFloat(a.sharedDecode)}
		if p, ok, err := s.PeakFor(recipe); err != nil {
			return nil, err
		} else if ok {
			sp.PeakVRAM = p.VRAM
		}
		out[recipe] = sp
	}
	return out, nil
}

// medianFloat is median for float64s.
func medianFloat(xs []float64) float64 {
	if len(xs) == 0 {
		return 0
	}
	s := slices.Clone(xs)
	slices.Sort(s)
	if n := len(s); n%2 == 1 {
		return s[n/2]
	}
	return (s[len(s)/2-1] + s[len(s)/2]) / 2
}
