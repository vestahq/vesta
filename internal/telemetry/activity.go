package telemetry

import (
	"cmp"
	"fmt"
	"math"
	"slices"
	"time"
)

// Activity is what a Host's GPU did over [From, To), in buckets of Step seconds, who asked for it, and how fast its
// models answered. Times are Unix seconds. Every per-bucket column is as long as T, which has no gaps: a bucket without
// a sample is nil in Load, PowerW, TempC, VRAMUsed and VRAMTotal.
//
// Who asked for the load is worked out, not measured: a sample has one load for the card. The load of a moment is split
// evenly over the requests an engine was serving then, by Client, folder and Deployment, and is Outside when there were
// none (a game, another program, a model loading). A minute of rolled-up samples gives requests that ran for part of it
// no more than that part could hold.
type Activity struct {
	From      int64      `json:"from"`
	To        int64      `json:"to"`
	Step      int64      `json:"step"`
	T         []int64    `json:"t"`       // each bucket's start
	Sampled   []int64    `json:"sampled"` // seconds of each bucket that have samples
	Load      []*float64 `json:"load"`    // mean load, percent
	PowerW    []*float64 `json:"power_w"` // mean
	TempC     []*float64 `json:"temp_c"`  // mean
	VRAMUsed  []*uint64  `json:"vram_used"`
	VRAMTotal []*uint64  `json:"vram_total"`
	// Held is the most card bytes each Deployment held in each bucket, by Deployment name.
	Held map[string][]uint64 `json:"held"`
	// Outside is the part of Load, per bucket, that no request accounts for.
	Outside []float64 `json:"outside"`
	// SampledS is how many seconds of the range have samples, and LoadS their load as seconds of full load: LoadS over
	// SampledS is the mean load. OutsideS is Outside's part of LoadS.
	SampledS int64   `json:"sampled_s"`
	LoadS    float64 `json:"load_s"`
	OutsideS float64 `json:"outside_s"`
	// Users is who the rest of the load was for, most first; each one's Load adds up with Outside to the card's.
	Users []Use `json:"users"`
	// Folders counts the sessions of each folder the Users worked in, by Client and folder.
	Folders []Folder `json:"folders"`
	// Models answer less often than a card is sampled, so their Trends have buckets of their own, coarser ones: TrendT
	// has each one's start, TrendStep seconds apart. The first may start before From.
	TrendStep int64           `json:"trend_step"`
	TrendT    []int64         `json:"trend_t"`
	Models    []Trend         `json:"models"`    // by Deployment name
	Providers []ProviderModel `json:"providers"` // most calls first
}

// Use is what one Client had one Deployment do from one folder.
type Use struct {
	Client     string    `json:"client"`
	Cwd        string    `json:"cwd"` // the folder its Harness sessions ran in, "" when they did not say
	Deployment string    `json:"deployment"`
	Requests   int       `json:"requests"` // served at any point of the range, the ones in flight included
	Running    int       `json:"running"`  // of Requests, in flight now
	LoadS      float64   `json:"load_s"`   // its part of Activity.LoadS
	Load       []float64 `json:"load"`     // its part of Activity.Load, per bucket
}

// Folder is one folder a Client's requests of the range came from.
type Folder struct {
	Client   string `json:"client"`
	Cwd      string `json:"cwd"`
	Sessions int    `json:"sessions"` // Harness sessions with a request served in the range
}

// Spread is a set of measurements in three numbers: the median, and the quartiles that hold the middle half.
type Spread struct {
	N    int     `json:"n"`
	Low  float64 `json:"low"`
	Mid  float64 `json:"mid"`
	High float64 `json:"high"`
}

// Trend is how fast one Deployment answered. An answer counts in the bucket it was asked in. Answers served beside
// another Deployment (Request.Shared) count too: this is what the Clients got, not the model's own speed (RecipeSpeeds).
type Trend struct {
	Deployment string    `json:"deployment"`
	Recipe     string    `json:"recipe"`
	Answers    int       `json:"answers"`  // requests that ended ok
	Failed     int       `json:"failed"`   // requests that ended in an error
	TPS        Spread    `json:"tps"`      // decode speed, tokens/s, of answers of minOutput tokens or more
	TTFT       Spread    `json:"ttft"`     // time to first token, seconds
	TPSAt      []*Spread `json:"tps_at"`   // per bucket of Activity.TrendT, nil without a measurement
	TTFTAt     []*Spread `json:"ttft_at"`  // likewise
	LastTPS    float64   `json:"last_tps"` // of the newest answer that has one, 0 for none
}

// ProviderModel is the calls Harnesses reported to one Provider model.
type ProviderModel struct {
	Recipe    string  `json:"recipe"` // as Request.Recipe names it: plan:model or provider/model
	Calls     int     `json:"calls"`
	Failed    int     `json:"failed"`
	TTFT      float64 `json:"ttft"` // median, seconds; 0 when none was measured
	TokensIn  int64   `json:"tokens_in"`
	TokensOut int64   `json:"tokens_out"`
}

// MaxActivitySpan is the longest range Activity answers for.
const MaxActivitySpan = 8 * 24 * time.Hour

// activityBuckets is how many buckets a range is cut into at most: one per few pixels on a phone, and few enough to
// draw and to send for every Host at once.
// trendBuckets is the same for the Trends: a median needs a few answers.
const (
	activityBuckets = 100
	trendBuckets    = 28
)

// activitySteps are the bucket sizes a range may get, each a whole part of the next few, so the axis falls on round
// times.
var activitySteps = []time.Duration{10 * time.Second, 15 * time.Second, 30 * time.Second, time.Minute, 2 * time.Minute,
	5 * time.Minute, 10 * time.Minute, 15 * time.Minute, 30 * time.Minute, time.Hour, 2 * time.Hour, 3 * time.Hour,
	6 * time.Hour, 12 * time.Hour}

// fineSpan is the longest range read by the second. A longer one is read by the minute, which is what samples older
// than rollupAge are kept in anyway.
const fineSpan = 2 * time.Hour

// loadLag is how long after a request a sample can still show its load: a card reports the second before the reading.
const loadLag = time.Second

// activityStep is the size of the buckets, n at most, of a range of span whose samples are fine apart.
func activityStep(span, fine time.Duration, n int) time.Duration {
	for _, s := range activitySteps {
		if s >= fine && span <= s*time.Duration(n) {
			return s
		}
	}
	return activitySteps[len(activitySteps)-1]
}

// served is one request an engine served, from start to end in Unix milliseconds.
type served struct {
	start, end int64
	client     string
	session    string
	cwd        string
	deployment string
	running    bool
}

// Activity reads host's Activity over [from, to), widened to whole buckets. open is the requests in flight now
// (Live.List). Models counts only the answers who picks; everything else stays whole.
func (s *Store) Activity(host string, from, to time.Time, who Who, open []InFlight) (Activity, error) {
	span := to.Sub(from)
	if span <= 0 || span > MaxActivitySpan {
		return Activity{}, fmt.Errorf("telemetry: activity over %v: want more than 0 and at most %v", span, MaxActivitySpan)
	}
	now := time.Now()
	fine := time.Second
	if span > fineSpan || now.Sub(from) > rollupAge {
		fine = time.Minute
	}
	step := int64(activityStep(span, fine, activityBuckets) / time.Second)
	a := Activity{From: from.Unix() / step * step, Step: step, TrendStep: int64(activityStep(span, fine, trendBuckets) / time.Second)}
	n := int((to.Unix() - a.From + step - 1) / step)
	n = max(n, 1)
	a.To = a.From + int64(n)*step
	a.T = make([]int64, n)
	for i := range a.T {
		a.T[i] = a.From + int64(i)*step
	}
	for t := a.From / a.TrendStep * a.TrendStep; t < a.To; t += a.TrendStep {
		a.TrendT = append(a.TrendT, t)
	}

	hw, err := s.Series(host, time.Unix(a.From, 0), time.Unix(a.To, 0), fine)
	if err != nil {
		return Activity{}, err
	}
	reqs, trends, err := s.servedIn(host, &a, who)
	if err != nil {
		return Activity{}, err
	}
	for _, o := range open {
		if o.At.UnixMilli() < a.To*1000 && now.UnixMilli() > a.From*1000 {
			reqs = append(reqs, served{o.At.UnixMilli(), now.UnixMilli(), o.Client, o.Session, o.Cwd, o.Deployment, true})
		}
	}
	slices.SortStableFunc(reqs, func(x, y served) int { return cmp.Compare(x.start, y.start) })
	a.Models = trends
	a.fill(hw, reqs)
	if a.Providers, err = s.providerUse(host, a.From, a.To); err != nil {
		return Activity{}, err
	}
	return a, nil
}

// fill works out every column of a from the samples hw and the requests reqs (ascending by start).
func (a *Activity) fill(hw Series, reqs []served) {
	n := len(a.T)
	a.Load, a.PowerW, a.TempC = make([]*float64, n), make([]*float64, n), make([]*float64, n)
	a.VRAMUsed, a.VRAMTotal, a.Sampled = make([]*uint64, n), make([]*uint64, n), make([]int64, n)
	a.Held, a.Outside, a.Users, a.Folders = map[string][]uint64{}, make([]float64, n), []Use{}, foldersOf(reqs)

	uses := map[[3]string]int{} // Client, folder and Deployment -> index in a.Users
	useOf := make([]int, len(reqs))
	for i, r := range reqs {
		k := [3]string{r.client, r.cwd, r.deployment}
		u, ok := uses[k]
		if !ok {
			u = len(a.Users)
			uses[k] = u
			a.Users = append(a.Users, Use{Client: r.client, Cwd: r.cwd, Deployment: r.deployment, Load: make([]float64, n)})
		}
		useOf[i] = u
		a.Users[u].Requests++
		if r.running {
			a.Users[u].Running++
		}
	}

	hold := func(name string, b int, v uint64) {
		if a.Held[name] == nil {
			a.Held[name] = make([]uint64, n)
		}
		a.Held[name][b] = max(a.Held[name][b], v)
	}
	seconds := make([]float64, n) // sampled, per bucket
	var active []int              // indexes into reqs, by start, of the ones that may still be running
	next := 0
	for i, t := range hw.T {
		if hw.UtilPct[i] == nil {
			continue // a gap's row
		}
		b := int((t - a.From) / a.Step)
		if b < 0 || b >= n {
			continue
		}
		// A sample stands for the time until the next one; Series puts a row at the start of every gap.
		w := int64(hw.Step)
		if i+1 < len(hw.T) {
			w = hw.T[i+1] - t
		}
		sec, load := float64(w), *hw.UtilPct[i]
		add := func(col []*float64, v float64) {
			if col[b] == nil {
				col[b] = new(float64)
			}
			*col[b] += v * sec
		}
		add(a.Load, load)
		add(a.PowerW, *hw.PowerW[i])
		add(a.TempC, *hw.TempC[i])
		seconds[b] += sec
		a.VRAMUsed[b] = maxOf(a.VRAMUsed[b], hw.VRAMUsed[i])
		a.VRAMTotal[b] = maxOf(a.VRAMTotal[b], hw.VRAMTotal[i])
		if held := hw.Holdings[i]; held != nil {
			for name, v := range held {
				hold(name, b, v)
			}
		} else if name := hw.Deployment[i]; name != "" {
			hold(name, b, *hw.DeploymentVRAM[i])
		}

		lo, hi := t*1000, (t+w)*1000
		for next < len(reqs) && reqs[next].start < hi {
			active = append(active, next)
			next++
		}
		active = slices.DeleteFunc(active, func(r int) bool { return reqs[r].end+loadLag.Milliseconds() <= lo })
		// covered is how much of the sample's time had a request running, together how much each of them ran.
		var covered, together, until int64
		for _, r := range active {
			from, to := max(reqs[r].start, lo), min(reqs[r].end+loadLag.Milliseconds(), hi)
			together += to - from
			if from = max(from, until); to > from {
				covered += to - from
				until = to
			}
		}
		theirs := min(load, 100*float64(covered)/float64(hi-lo))
		a.Outside[b] += (load - theirs) * sec
		for _, r := range active {
			from, to := max(reqs[r].start, lo), min(reqs[r].end+loadLag.Milliseconds(), hi)
			a.Users[useOf[r]].Load[b] += theirs * sec * float64(to-from) / float64(together)
		}
	}

	// Every column holds a sum of percent-seconds: take the totals, then the mean of each bucket.
	for b, sec := range seconds {
		if sec == 0 {
			continue
		}
		a.Sampled[b] = int64(sec)
		a.SampledS += int64(sec)
		a.LoadS += *a.Load[b] / 100
		a.OutsideS += a.Outside[b] / 100
		*a.Load[b] = tenth(*a.Load[b] / sec)
		*a.PowerW[b] = tenth(*a.PowerW[b] / sec)
		*a.TempC[b] = tenth(*a.TempC[b] / sec)
		a.Outside[b] = tenth(a.Outside[b] / sec)
		for u := range a.Users {
			a.Users[u].LoadS += a.Users[u].Load[b] / 100
			a.Users[u].Load[b] = tenth(a.Users[u].Load[b] / sec)
		}
	}
	a.LoadS, a.OutsideS = tenth(a.LoadS), tenth(a.OutsideS)
	for u := range a.Users {
		a.Users[u].LoadS = tenth(a.Users[u].LoadS)
	}
	slices.SortStableFunc(a.Users, func(x, y Use) int {
		return cmp.Or(cmp.Compare(y.LoadS, x.LoadS), cmp.Compare(y.Requests, x.Requests), cmp.Compare(x.Client, y.Client),
			cmp.Compare(x.Cwd, y.Cwd), cmp.Compare(x.Deployment, y.Deployment))
	})
}

// foldersOf counts the sessions of each known folder of reqs, by Client and folder.
func foldersOf(reqs []served) []Folder {
	sessions := map[Folder]map[string]bool{}
	for _, r := range reqs {
		if r.cwd == "" {
			continue
		}
		k := Folder{Client: r.client, Cwd: r.cwd}
		if sessions[k] == nil {
			sessions[k] = map[string]bool{}
		}
		sessions[k][r.session] = true
	}
	out := make([]Folder, 0, len(sessions))
	for f, ids := range sessions {
		f.Sessions = len(ids)
		out = append(out, f)
	}
	slices.SortFunc(out, func(x, y Folder) int { return cmp.Or(cmp.Compare(x.Client, y.Client), cmp.Compare(x.Cwd, y.Cwd)) })
	return out
}

// tenth rounds v to one decimal, which is all a chart shows and a third of the bytes.
func tenth(v float64) float64 { return math.Round(v*10) / 10 }

func maxOf(a, b *uint64) *uint64 {
	if a == nil || (b != nil && *b > *a) {
		return b
	}
	return a
}

// servedIn reads the requests an engine of host served at any point of a's range, and the Trend of each Deployment over
// the ones asked in it that who picks.
func (s *Store) servedIn(host string, a *Activity, who Who) ([]served, []Trend, error) {
	from, to := a.From*1000, a.To*1000
	rows, err := s.read.Query(`SELECT at, duration_ms, client, session, cwd, deployment, recipe, outcome, output_tokens, ttft_ms, decode_tps
		FROM requests WHERE host = ? AND api <> 'provider' AND deployment <> '' AND at < ? AND at + duration_ms > ?
		ORDER BY at, id`, host, to, from)
	if err != nil {
		return nil, nil, fmt.Errorf("telemetry: activity: %w", err)
	}
	defer rows.Close()
	type acc struct {
		Trend
		tps, ttft     []float64
		tpsAt, ttftAt [][]float64
	}
	by := map[string]*acc{}
	var reqs []served
	for rows.Next() {
		var at, dur, ttft int64
		var client, session, cwd, dep, recipe, outcome string
		var tokens int
		var tps float64
		if err := rows.Scan(&at, &dur, &client, &session, &cwd, &dep, &recipe, &outcome, &tokens, &ttft, &tps); err != nil {
			return nil, nil, fmt.Errorf("telemetry: activity: %w", err)
		}
		reqs = append(reqs, served{at, at + dur, client, session, cwd, dep, false})
		if at < from || !who.is(client, cwd) {
			continue
		}
		m := by[dep]
		if m == nil {
			m = &acc{Trend: Trend{Deployment: dep}, tpsAt: make([][]float64, len(a.TrendT)), ttftAt: make([][]float64, len(a.TrendT))}
			by[dep] = m
		}
		m.Recipe = recipe
		if outcome == "error" {
			m.Failed++
		}
		if outcome != "ok" {
			continue
		}
		m.Answers++
		b := int((at/1000 - a.TrendT[0]) / a.TrendStep)
		if tps = decodeSpeed(tps, tokens, ttft, dur); tps > 0 && tokens >= minOutput {
			m.LastTPS = tenth(tps)
			m.tps, m.tpsAt[b] = append(m.tps, tps), append(m.tpsAt[b], tps)
		}
		if ttft > 0 { // 0 means unknown (an answer that was not streamed), not instant
			v := float64(ttft) / 1000
			m.ttft, m.ttftAt[b] = append(m.ttft, v), append(m.ttftAt[b], v)
		}
	}
	if err := rows.Err(); err != nil {
		return nil, nil, fmt.Errorf("telemetry: activity: %w", err)
	}
	out := make([]Trend, 0, len(by))
	for _, m := range by {
		if v := spreadOf(m.tps); v != nil {
			m.TPS = *v
		}
		if v := spreadOf(m.ttft); v != nil {
			m.TTFT = *v
		}
		m.TPSAt, m.TTFTAt = make([]*Spread, len(a.TrendT)), make([]*Spread, len(a.TrendT))
		for i := range a.TrendT {
			m.TPSAt[i], m.TTFTAt[i] = spreadOf(m.tpsAt[i]), spreadOf(m.ttftAt[i])
		}
		out = append(out, m.Trend)
	}
	slices.SortFunc(out, func(x, y Trend) int { return cmp.Compare(x.Deployment, y.Deployment) })
	return reqs, out, nil
}

// spreadOf is the Spread of xs, which it sorts; nil for none.
func spreadOf(xs []float64) *Spread {
	if len(xs) == 0 {
		return nil
	}
	slices.Sort(xs)
	at := func(q float64) float64 { // linear between the two nearest ranks
		p := q * float64(len(xs)-1)
		i := int(p)
		v := xs[i]
		if i+1 < len(xs) {
			v += (p - float64(i)) * (xs[i+1] - v)
		}
		return math.Round(v*100) / 100
	}
	return &Spread{N: len(xs), Low: at(0.25), Mid: at(0.5), High: at(0.75)}
}

// providerUse adds up the Provider calls host's Harnesses reported in [from, to) (Unix seconds), per model.
func (s *Store) providerUse(host string, from, to int64) ([]ProviderModel, error) {
	rows, err := s.read.Query(`SELECT recipe, outcome, ttft_ms, prompt_tokens, output_tokens FROM requests
		WHERE host = ? AND api = 'provider' AND at >= ? AND at < ?`, host, from*1000, to*1000)
	if err != nil {
		return nil, fmt.Errorf("telemetry: provider calls: %w", err)
	}
	defer rows.Close()
	type acc struct {
		ProviderModel
		ttft []float64
	}
	by := map[string]*acc{}
	for rows.Next() {
		var recipe, outcome string
		var ttft, in, out int64
		if err := rows.Scan(&recipe, &outcome, &ttft, &in, &out); err != nil {
			return nil, fmt.Errorf("telemetry: provider calls: %w", err)
		}
		p := by[recipe]
		if p == nil {
			p = &acc{ProviderModel: ProviderModel{Recipe: recipe}}
			by[recipe] = p
		}
		p.Calls++
		p.TokensIn += in
		p.TokensOut += out
		switch {
		case outcome == "error":
			p.Failed++
		case outcome == "ok" && ttft > 0:
			p.ttft = append(p.ttft, float64(ttft)/1000)
		}
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("telemetry: provider calls: %w", err)
	}
	out := make([]ProviderModel, 0, len(by))
	for _, p := range by {
		p.TTFT = medianFloat(p.ttft)
		out = append(out, p.ProviderModel)
	}
	slices.SortFunc(out, func(x, y ProviderModel) int {
		return cmp.Or(cmp.Compare(y.Calls, x.Calls), cmp.Compare(x.Recipe, y.Recipe))
	})
	return out, nil
}
