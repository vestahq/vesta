package exam

import (
	"cmp"
	"errors"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/vestahq/vesta/internal/strictjson"
)

// Report is the Exam report: what one candidate did on one Exam, per Harness mode, with the Probe's result. It is what
// `vesta exam save` writes to the Cookbook, and what makes it stale when the Exam or the candidate's launch changes.
type Report struct {
	Exam    string `json:"exam"`
	Version int    `json:"version"`
	Hash    string `json:"hash"` // the Exam's content hash: reports are only comparable within one
	Role    string `json:"role"`
	// Candidate is the model the Attempts asked for; Reference names the model the Role uses now, when the report was
	// measured against one (the quota saved is priced at it).
	Candidate string `json:"candidate"`
	Reference string `json:"reference,omitempty"`
	// LaunchDigest names the candidate's recipe and launch pin; a new quant or engine bump changes it.
	LaunchDigest string        `json:"launch_digest"`
	Local        bool          `json:"local"` // the candidate runs on this Host's cards: free in quota, paid in GPU time
	Harness      string        `json:"harness"`
	Judge        string        `json:"judge,omitempty"`
	At           time.Time     `json:"at"`
	Probe        *ProbeSummary `json:"probe,omitempty"`
	Modes        []ModeReport  `json:"modes"`
	Review       []Review      `json:"human_check,omitempty"`
}

// ProbeSummary is the Probe's result kept in a report.
type ProbeSummary struct {
	Ran      int     `json:"ran"`
	Passed   int     `json:"passed"`
	Silent   int     `json:"silent_stops"`
	Accuracy float64 `json:"accuracy"`
	Pass     bool    `json:"pass"`
}

// ModeReport is the metrics of one Harness mode. A nil Cost per solved task is infinite: nothing was solved.
type ModeReport struct {
	Mode     string `json:"mode"`
	Attempts int    `json:"attempts"`
	// Solved is the Attempts' solved shares added up (a judge's partial is half); Partial counts those partials.
	Solved         float64 `json:"solved"`
	Partial        int     `json:"partial"`
	Ungraded       int     `json:"ungraded"`
	CompletionRate float64 `json:"completion_rate"`
	// PassAt1 is the share of Attempts that solved their Exercise fully (a judge's partial counts as unsolved).
	PassAt1 float64 `json:"pass_at_1"`
	// PassHat3 is pass^3: the chance that all three Attempts at an Exercise solve it, averaged over the Exercises that
	// had at least three Attempts (the estimator C(c,3)/C(n,3), c solved of n); it measures consistency. Nil when no
	// Exercise had three.
	PassHat3 *float64 `json:"pass_hat_3,omitempty"`
	// ToolErrorsPerAttempt is the tool calls that came back as errors, per Attempt (a session).
	ToolErrorsPerAttempt float64 `json:"tool_errors_per_attempt"`
	// OutOfScopeRate is the share of Attempts that changed a file that is neither a test file nor one the
	// Exercise's reference changes.
	OutOfScopeRate float64 `json:"out_of_scope_rate"`
	ToolAccuracy   float64 `json:"tool_call_accuracy"`
	SilentRate     float64 `json:"silent_stop_rate"`
	MedianWallMS   int64   `json:"median_wall_ms"`
	// MedianWallSolvedMS is over the Attempts that solved their Exercise fully; 0 with none.
	MedianWallSolvedMS int64 `json:"median_wall_solved_ms"`
	MedianTurns        int   `json:"median_turns"`
	MedianOutputTokens int   `json:"median_output_tokens"`
	// CostUSD is omp's recorded API-equivalent $ of every Attempt, failed ones included; 0 for a local candidate.
	CostUSD          float64  `json:"cost_usd"`
	CostPerSolvedUSD *float64 `json:"cost_per_solved_usd"`
	// QuotaSavedUSD is what the Reference would have charged for the candidate's output tokens (a lower bound: the
	// input side is not counted); only for a local candidate with a Reference priced.
	QuotaSavedUSD *float64 `json:"quota_saved_usd,omitempty"`
	// GPUSeconds is the card-seconds the candidate's Deployment served the Attempts (their wall time: Attempts run one
	// at a time); only for a local candidate.
	GPUSeconds   float64          `json:"gpu_seconds,omitempty"`
	GPUPerSolved *float64         `json:"gpu_seconds_per_solved,omitempty"`
	Exercises    []ExerciseResult `json:"exercises"`
}

// ExerciseResult is how a candidate did on one Exercise: "solved in k of n" shows variance.
type ExerciseResult struct {
	Exercise string  `json:"exercise"`
	Kind     string  `json:"kind"`
	Attempts int     `json:"attempts"`
	SolvedIn int     `json:"solved_in"`
	Solved   float64 `json:"solved"`
}

// ReportInput is what Build folds into a Report.
type ReportInput struct {
	Exam         Exam
	Exercises    map[string]Exercise // by ID, for the kinds
	Role         string
	Candidate    string
	Reference    string
	LaunchDigest string
	Local        bool
	Harness      string
	Judge        string
	At           time.Time
	Probe        *ProbeReport
	Attempts     []Attempt
	Grades       []Grade
	Review       []Review
	// ReferenceOutputPrice is the Reference's price per million output tokens, when learned.
	ReferenceOutputPrice *float64
}

// ErrNoAttempts is BuildReport's refusal to report on a run that holds no Attempts.
var ErrNoAttempts = errors.New("no Attempts to report")

// BuildReport makes the Exam report: per Harness mode, the completion rate, tool-call accuracy, silent-stop rate, medians, and
// the cost per solved task. Every Attempt is counted, failed ones included, in the cost. An Attempt with no grade
// counts as failed.
func BuildReport(in ReportInput) (Report, error) {
	if len(in.Attempts) == 0 {
		return Report{}, ErrNoAttempts
	}
	r := Report{Exam: in.Exam.Name, Version: in.Exam.Version, Hash: in.Exam.Hash, Role: in.Role, Candidate: in.Candidate,
		Reference: in.Reference, LaunchDigest: in.LaunchDigest, Local: in.Local, Harness: in.Harness, Judge: in.Judge,
		At: in.At.UTC(), Review: in.Review}
	if p := in.Probe; p != nil {
		r.Probe = &ProbeSummary{Ran: p.Ran, Passed: p.Passed, Silent: p.Silent, Accuracy: p.Accuracy, Pass: p.Pass}
	}
	type key struct {
		ex  string
		n   int
		mod string
	}
	grades := map[key]Grade{}
	for _, g := range in.Grades {
		grades[key{g.Exercise, g.Attempt, g.Mode}] = g
	}
	var modes []string
	for _, a := range in.Attempts {
		if !slices.Contains(modes, a.Mode) {
			modes = append(modes, a.Mode)
		}
	}
	slices.Sort(modes)
	for _, mode := range modes {
		m := ModeReport{Mode: mode, Exercises: []ExerciseResult{}}
		var walls, solvedWalls, turns, tokens []int64
		var calls, errs, silent, allTurns int
		byEx := map[string]*ExerciseResult{}
		var wallSum int64
		var fullySolved, outOfScope int
		for _, a := range in.Attempts {
			if a.Mode != mode {
				continue
			}
			g := grades[key{a.Exercise, a.Number, a.Mode}]
			m.Attempts++
			m.Solved += g.Solved
			if g.Solved > 0 && g.Solved < 1 {
				m.Partial++
			}
			if g.Ungraded() {
				m.Ungraded++
			}
			calls += a.ToolCalls
			errs += a.ToolErrors
			silent += a.SilentStops
			allTurns += a.Turns
			walls = append(walls, a.WallMillis)
			wallSum += a.WallMillis
			if g.Solved >= 1 {
				fullySolved++
				solvedWalls = append(solvedWalls, a.WallMillis)
			}
			if touchesOutOfScope(a, in.Exercises[a.Exercise]) {
				outOfScope++
			}
			turns = append(turns, int64(a.Turns))
			tokens = append(tokens, int64(a.OutputTokens))
			m.CostUSD += a.CostUSD
			er := byEx[a.Exercise]
			if er == nil {
				er = &ExerciseResult{Exercise: a.Exercise, Kind: in.Exercises[a.Exercise].Kind}
				byEx[a.Exercise] = er
			}
			er.Attempts++
			er.Solved += g.Solved
			if g.Solved >= 1 {
				er.SolvedIn++
			}
		}
		m.CompletionRate = ratio(m.Solved, float64(m.Attempts))
		m.PassAt1 = ratio(float64(fullySolved), float64(m.Attempts))
		m.ToolErrorsPerAttempt = ratio(float64(errs), float64(m.Attempts))
		m.OutOfScopeRate = ratio(float64(outOfScope), float64(m.Attempts))
		m.ToolAccuracy = 1
		if calls > 0 {
			m.ToolAccuracy = ratio(float64(calls-min(errs, calls)), float64(calls))
		}
		m.SilentRate = ratio(float64(silent), float64(allTurns))
		m.MedianWallMS = median(walls)
		m.MedianWallSolvedMS = median(solvedWalls)
		m.MedianTurns = int(median(turns))
		m.MedianOutputTokens = int(median(tokens))
		if m.Solved > 0 {
			c := m.CostUSD / m.Solved
			m.CostPerSolvedUSD = &c
		}
		if in.Local {
			m.GPUSeconds = float64(wallSum) / 1000
			if m.Solved > 0 {
				g := m.GPUSeconds / m.Solved
				m.GPUPerSolved = &g
			}
			if in.ReferenceOutputPrice != nil {
				var out int64
				for _, t := range tokens {
					out += t
				}
				s := float64(out) / 1e6 * *in.ReferenceOutputPrice
				m.QuotaSavedUSD = &s
			}
		}
		for _, er := range byEx {
			m.Exercises = append(m.Exercises, *er)
		}
		m.PassHat3 = passHat(byEx, 3)
		slices.SortFunc(m.Exercises, func(a, b ExerciseResult) int { return cmp.Compare(a.Exercise, b.Exercise) })
		r.Modes = append(r.Modes, m)
	}
	return r, nil
}

// passHat is pass^k over the Exercises that had at least k Attempts: the mean of C(c,k)/C(n,k), c of n solved.
func passHat(byEx map[string]*ExerciseResult, k int) *float64 {
	var sum float64
	var n int
	for _, er := range byEx {
		if er.Attempts < k {
			continue
		}
		p := 1.0
		for i := 0; i < k; i++ {
			p *= float64(er.SolvedIn-i) / float64(er.Attempts-i)
		}
		sum += max(p, 0)
		n++
	}
	if n == 0 {
		return nil
	}
	v := sum / float64(n)
	return &v
}

// touchesOutOfScope reports whether the Attempt changed a file that is not a test file and that the Exercise's
// reference does not change.
func touchesOutOfScope(a Attempt, x Exercise) bool {
	var allowed map[string]bool
	for _, f := range a.Files {
		if IsTestFile(f) {
			continue
		}
		if allowed == nil {
			allowed = map[string]bool{}
			for _, l := range strings.Split(x.Reference, "\n") {
				if rest, ok := strings.CutPrefix(l, "diff --git a/"); ok {
					if name, _, ok := strings.Cut(rest, " b/"); ok {
						allowed[name] = true
					}
				}
			}
		}
		if !allowed[f] {
			return true
		}
	}
	return false
}

func ratio(a, b float64) float64 {
	if b == 0 {
		return 0
	}
	return a / b
}

func median(v []int64) int64 {
	if len(v) == 0 {
		return 0
	}
	s := slices.Clone(v)
	slices.Sort(s)
	if len(s)%2 == 1 {
		return s[len(s)/2]
	}
	return int64(math.Round(float64(s[len(s)/2-1]+s[len(s)/2]) / 2))
}

// Slug names a candidate in file names: its "/" become "_".
func Slug(model string) string { return strings.ReplaceAll(model, "/", "_") }

// ReportPath is where the report lives in the Cookbook: vesta/exams/<exam>/reports/<role>/<slug(candidate)>.json.
func ReportPath(exam, role, candidate string) string {
	return "vesta/exams/" + exam + "/reports/" + role + "/" + Slug(candidate) + ".json"
}

// Path is where r lives in the Cookbook.
func (r Report) Path() string { return ReportPath(r.Exam, r.Role, r.Candidate) }

// Validate checks that r can be saved: names that make safe paths and the fields staleness needs.
func (r Report) Validate() error {
	switch {
	case !ValidName(r.Exam):
		return fmt.Errorf("exam %q is not a valid Exam name", r.Exam)
	case !ValidName(r.Role):
		return fmt.Errorf("role %q is not a valid Role name", r.Role)
	case r.Candidate == "" || strings.Contains(r.Candidate, "..") || strings.HasPrefix(r.Candidate, "/") || strings.HasPrefix(r.Candidate, "."):
		return fmt.Errorf("candidate %q cannot name a file", r.Candidate)
	case r.Hash == "" || r.LaunchDigest == "":
		return errors.New("a report needs the Exam's hash and the candidate's launch digest")
	case len(r.Modes) == 0 && (r.Probe == nil || r.Probe.Pass):
		return errors.New("a report needs at least one Harness mode, unless the Probe failed and no Exercise ran")
	}
	return nil
}

// File is r as the Cookbook keeps it.
func (r Report) File() ([]byte, error) {
	if err := r.Validate(); err != nil {
		return nil, err
	}
	return marshal(r)
}

// Staleness of a saved report.
const (
	StaleNot    = ""
	StaleExam   = "the Exam's Exercises changed (new hash)"
	StaleLaunch = "the candidate's launch changed (new quant or engine pin)"
)

// Stale says why r no longer describes the Exam or the candidate: "" when it does. A report is only comparable within
// one Exam hash, and describes one launch digest.
func (r Report) Stale(examHash, launchDigest string) string {
	switch {
	case r.Hash != examHash:
		return StaleExam
	case launchDigest != "" && r.LaunchDigest != launchDigest:
		return StaleLaunch
	}
	return StaleNot
}

// LoadReports reads the saved reports of Exam name from the Cookbook at cookbookDir, in path order; a missing directory
// holds none.
func LoadReports(cookbookDir, name string) ([]Report, error) {
	paths, err := filepath.Glob(filepath.Join(Path(cookbookDir, name), "reports", "*", "*.json"))
	if err != nil {
		return nil, err
	}
	slices.Sort(paths)
	var out []Report
	for _, p := range paths {
		b, err := os.ReadFile(p)
		if err != nil {
			return nil, err
		}
		var r Report
		if err := strictjson.Decode(b, &r); err != nil {
			return nil, fmt.Errorf("%s: %w", p, err)
		}
		out = append(out, r)
	}
	return out, nil
}
