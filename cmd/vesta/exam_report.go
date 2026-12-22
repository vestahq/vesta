package main

import (
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"net/http"
	"os"
	"slices"
	"strings"
	"time"

	"github.com/vestahq/vesta/internal/audition"
	"github.com/vestahq/vesta/internal/exam"
)

type examReportOptions struct {
	name, role, candidate, reference, attempts, grades, probe, harness string
	remote, save                                                       bool
}

func examReportFlags() (*flag.FlagSet, *examReportOptions) {
	o := &examReportOptions{}
	fs := newFlagSet("exam report")
	fs.StringVar(&o.name, "exam", "main", "the Exam's `NAME`")
	fs.StringVar(&o.role, "role", "", "the `ROLE` the candidate would join (required)")
	fs.StringVar(&o.candidate, "candidate", "", "the model `NAME` the Attempts asked for (required)")
	fs.StringVar(&o.reference, "reference", "", "the provider/model `MODEL` the Role uses now: the quota a local candidate saves is priced at it")
	fs.StringVar(&o.attempts, "attempts", "", "the `FILE` of Attempts that `vesta exam attempt --json` wrote (required)")
	fs.StringVar(&o.grades, "grades", "", "the `FILE` that `vesta exam grade --json` wrote (required)")
	fs.StringVar(&o.probe, "probe", "", "the `FILE` that `vesta exam probe --json` wrote")
	fs.StringVar(&o.harness, "harness", "", "the Harness `VERSION` to record (default: the one the Attempts ran in)")
	fs.BoolVar(&o.remote, "remote", false, "the candidate is a Provider model: cost per solved task is quota/API $, with no GPU time")
	fs.BoolVar(&o.save, "save", false, "also commit the report to the Cookbook, as vesta exam save would")
	return fs, o
}

// examLaunchDigest names the launch a candidate runs on: its recipe, engine and the launch's full pin, so a new quant or an
// engine bump changes it. A candidate that is no Cookbook alias (a Provider model) has no launch and the digest names
// the model. Tests replace it.
var examLaunchDigest = func(candidate string) (digest string, local bool, err error) {
	_, _, cat, err := mergedCatalog()
	if err != nil {
		return "", false, err
	}
	return exam.LaunchDigest(cat, candidate)
}

func readJSONFile(path, flag string, v any) error {
	b, err := os.ReadFile(path)
	if err != nil {
		return err
	}
	if err := json.Unmarshal(b, v); err != nil {
		return fmt.Errorf("--%s %s: %w", flag, path, err)
	}
	return nil
}

// examReport builds the Exam report of one candidate from the files of `exam probe`, `exam attempt` and `exam grade`,
// prints it, and with --save commits it to the Cookbook.
func examReport(args []string, out io.Writer) error {
	fs, o := examReportFlags()
	if err := fs.Parse(args); err != nil {
		return usageWhy("exam", "report", err.Error())
	}
	switch {
	case fs.NArg() != 0:
		return usageWhy("exam", "report", fmt.Sprintf("unexpected arguments %q", fs.Args()))
	case o.role == "" || o.candidate == "" || o.attempts == "" || o.grades == "":
		return usageWhy("exam", "report", "--role, --candidate, --attempts and --grades are required")
	case !exam.ValidName(o.name):
		return usageWhy("exam", "report", fmt.Sprintf("--exam %q: use lowercase letters, digits and -", o.name))
	}
	cookbook, err := examCookbookDir()
	if err != nil {
		return err
	}
	dir := exam.Path(cookbook, o.name)
	e, err := exam.Load(dir)
	if errors.Is(err, os.ErrNotExist) {
		return fmt.Errorf("no Exam %q in the Cookbook", o.name)
	}
	if err != nil {
		return err
	}
	var attempts []exam.Attempt
	if err := readJSONFile(o.attempts, "attempts", &attempts); err != nil {
		return err
	}
	var gr examGradeReply
	if err := readJSONFile(o.grades, "grades", &gr); err != nil {
		return err
	}
	if gr.Hash != e.Hash {
		return fmt.Errorf("--grades graded Exam %s at %.12s, the Cookbook's is %.12s: grade again", e.Name, gr.Hash, e.Hash)
	}
	var probe *exam.ProbeReport
	if o.probe != "" {
		probe = new(exam.ProbeReport)
		if err := readJSONFile(o.probe, "probe", probe); err != nil {
			return err
		}
	}
	// Only the Attempts of this candidate are reported.
	attempts = slices.DeleteFunc(attempts, func(a exam.Attempt) bool { return a.Model != o.candidate })
	exercises := map[string]exam.Exercise{}
	for _, a := range attempts {
		if _, ok := exercises[a.Exercise]; ok {
			continue
		}
		x, err := exam.LoadExercise(dir, a.Exercise)
		if err != nil {
			return fmt.Errorf("the Attempt at Exercise %s: %w", a.Exercise, err)
		}
		exercises[a.Exercise] = x
	}
	digest, local, err := examLaunchDigest(o.candidate)
	if err != nil {
		return err
	}
	if o.remote {
		local = false
	}
	in := exam.ReportInput{Exam: e, Exercises: exercises, Role: o.role, Candidate: o.candidate, Reference: o.reference,
		LaunchDigest: digest, Local: local, Harness: o.harness, Judge: gr.Judge, At: time.Now(), Probe: probe,
		Attempts: attempts, Grades: gr.Grades, Review: gr.Review}
	if in.Harness == "" && len(attempts) > 0 {
		in.Harness = attempts[0].Harness
	}
	if o.reference != "" && local {
		prices, err := auditionStore().Prices()
		if err != nil {
			return err
		}
		if p, ok := prices.Price(o.reference, audition.CatOutput); ok {
			in.ReferenceOutputPrice = &p
		}
	}
	rep, err := exam.BuildReport(in)
	if err != nil {
		if errors.Is(err, exam.ErrNoAttempts) {
			return fmt.Errorf("--attempts holds no Attempt of %s", o.candidate)
		}
		return err
	}
	if o.save {
		return examSaveReport(rep, out)
	}
	if jsonOut {
		return printJSON(out, rep)
	}
	printReport(out, rep)
	fmt.Fprintf(out, "next: vesta exam report ... --save\n")
	return nil
}

func examSaveReport(rep exam.Report, out io.Writer) error {
	var reply struct {
		Commit    string `json:"commit"`
		PushError string `json:"push_error"`
	}
	if err := call(http.MethodPost, "/exams/reports", rep, &reply); err != nil {
		return err
	}
	switch {
	case jsonOut:
		return printJSON(out, reply)
	case reply.Commit == "":
		fmt.Fprintln(out, "the Cookbook already holds this report")
	default:
		fmt.Fprintf(out, "saved %s in commit %s\n", rep.Path(), reply.Commit[:min(12, len(reply.Commit))])
	}
	if reply.PushError != "" {
		fmt.Fprintln(out, "not pushed: "+reply.PushError)
	}
	return nil
}

// examReports lists the saved Exam reports, each with why it is stale, if it is: the Exam's Exercises or the candidate's
// launch changed since.
func examReports(args []string, out io.Writer) error {
	name := "main"
	switch len(args) {
	case 0:
	case 1:
		name = args[0]
	default:
		return usageErr("exam", "reports")
	}
	cookbook, err := examCookbookDir()
	if err != nil {
		return err
	}
	e, err := exam.Load(exam.Path(cookbook, name))
	if errors.Is(err, os.ErrNotExist) {
		return fmt.Errorf("no Exam %q in the Cookbook", name)
	}
	if err != nil {
		return err
	}
	reps, err := exam.LoadReports(cookbook, name)
	if err != nil {
		return err
	}
	type row struct {
		exam.Report
		Stale string `json:"stale"`
	}
	rows := []row{}
	for _, r := range reps {
		digest, _, derr := examLaunchDigest(r.Candidate)
		if derr != nil {
			digest = "" // the candidate's launch is gone from this Host: only the Exam's hash can say
		}
		rows = append(rows, row{r, r.Stale(e.Hash, digest)})
	}
	if jsonOut {
		return printJSON(out, rows)
	}
	if len(rows) == 0 {
		fmt.Fprintf(out, "no saved report of Exam %s\n", name)
		return nil
	}
	for _, r := range rows {
		state := "fresh"
		if r.Stale != "" {
			state = "stale: " + r.Stale
		}
		fmt.Fprintf(out, "%s / %s  %s  %s\n", r.Role, r.Candidate, r.At.Local().Format("2006-01-02"), state)
		for _, m := range r.Modes {
			fmt.Fprintf(out, "  %s\n", modeLine(m))
		}
	}
	return nil
}

func printReport(out io.Writer, r exam.Report) {
	fmt.Fprintf(out, "Exam %s v%d %.12s, Role %s, candidate %s, Harness %s\n", r.Exam, r.Version, r.Hash, r.Role, r.Candidate, r.Harness)
	if p := r.Probe; p != nil {
		fmt.Fprintf(out, "Probe: %s, %.0f %% right, %d silent stops\n", verdictWord(p.Pass), p.Accuracy*100, p.Silent)
	}
	for _, m := range r.Modes {
		fmt.Fprintln(out, modeLine(m))
		for _, x := range m.Exercises {
			fmt.Fprintf(out, "    %-24s %-8s solved in %d of %d\n", x.Exercise, x.Kind, x.SolvedIn, x.Attempts)
		}
	}
	if len(r.Review) > 0 {
		fmt.Fprintf(out, "%d Attempts for a human to check\n", len(r.Review))
	}
}

func modeLine(m exam.ModeReport) string {
	var b strings.Builder
	fmt.Fprintf(&b, "%-9s completion %.0f %% (%.1f of %d", m.Mode, m.CompletionRate*100, m.Solved, m.Attempts)
	if m.Partial > 0 {
		fmt.Fprintf(&b, ", %d partial", m.Partial)
	}
	fmt.Fprintf(&b, "), pass@1 %.0f %%", m.PassAt1*100)
	if m.PassHat3 != nil {
		fmt.Fprintf(&b, ", pass^3 %.0f %%", *m.PassHat3*100)
	}
	fmt.Fprintf(&b, ", out of scope %.0f %%, tool calls %.0f %% valid (%.1f errors/Attempt), silent stops %.1f %%, median %s/Attempt, %d turns, %d output tokens",
		m.OutOfScopeRate*100, m.ToolAccuracy*100, m.ToolErrorsPerAttempt, m.SilentRate*100, time.Duration(m.MedianWallMS)*time.Millisecond, m.MedianTurns, m.MedianOutputTokens)
	fmt.Fprintf(&b, "; per solved task: %s", perSolved(m.CostPerSolvedUSD, "$%.2f API-equivalent"))
	if m.GPUSeconds > 0 {
		fmt.Fprintf(&b, ", %s GPU-seconds", perSolved(m.GPUPerSolved, "%.0f"))
	}
	if m.QuotaSavedUSD != nil {
		fmt.Fprintf(&b, "; quota saved at least $%.2f", *m.QuotaSavedUSD)
	}
	return b.String()
}

// perSolved formats a cost per solved task; nil is infinite: nothing was solved.
func perSolved(v *float64, format string) string {
	if v == nil {
		return "infinite"
	}
	return fmt.Sprintf(format, *v)
}
