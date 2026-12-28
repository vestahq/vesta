package exam

import (
	"context"
	"errors"
	"fmt"
	"math/rand/v2"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"time"
)

// What a judge says about an Attempt.
const (
	VerdictAccept  = "accept"
	VerdictPartial = "partial"
	VerdictFail    = "fail"
	// VerdictUngraded is no verdict: the judge's answer was invalid twice. The Attempt counts as failed and is listed
	// for a human.
	VerdictUngraded = "ungraded"
)

// Reasons an Attempt is on the human-check list.
const (
	ReviewDisagree = "tests failed, judge accepted"
	ReviewUngraded = "the judge's answer was invalid"
	ReviewSample   = "judge-graded sample"
)

// DefaultCheckTimeout is how long an Exercise's check may run when Grader.CheckTimeout is 0.
const DefaultCheckTimeout = 10 * time.Minute

// SampleSize is how many judge-graded Attempts, picked at random, the human-check list holds besides the disagreements.
const SampleSize = 3

// CheckResult is the outcome of running an Exercise's check on an Attempt's work.
type CheckResult struct {
	Passed bool   `json:"passed"`
	Error  string `json:"error,omitempty"`  // why it did not pass: the diff did not apply, the exit status, the cap
	Output string `json:"output,omitempty"` // the last of what the check printed
}

// Verdict is a judge's answer about one Attempt.
type Verdict struct {
	Model   string  `json:"model"`
	Verdict string  `json:"verdict"`
	Reason  string  `json:"reason,omitempty"`
	Invalid string  `json:"invalid,omitempty"` // what the judge answered when VerdictUngraded
	Retried bool    `json:"retried,omitempty"` // the first answer was invalid
	CostUSD float64 `json:"cost_usd,omitempty"`
}

// Grade is the grade of one Attempt.
type Grade struct {
	Exercise string `json:"exercise"`
	Attempt  int    `json:"attempt"`
	Model    string `json:"model"`
	Mode     string `json:"mode"`
	Graded   string `json:"graded"` // GradedTests or GradedJudge: what decided it
	// Solved is the Attempt's share of a solved task: 1, 0.5 for a judge's partial, else 0.
	Solved float64      `json:"solved"`
	Tests  *CheckResult `json:"tests,omitempty"`
	// Judge is the judge's verdict: the grade of a judge-graded Exercise, a second opinion on a test-graded Attempt
	// whose check failed.
	Judge *Verdict `json:"judge,omitempty"`
	// Disagree is set when the check failed and the judge accepted: either the model's work is right and the test is
	// not, or the judge is wrong.
	Disagree bool   `json:"disagree,omitempty"`
	Note     string `json:"note,omitempty"`
}

// Ungraded reports whether the judge gave no valid verdict on a judge-graded Attempt.
func (g Grade) Ungraded() bool {
	return g.Graded == GradedJudge && g.Judge != nil && g.Judge.Verdict == VerdictUngraded
}

// ErrNoJudge is the refusal to grade a judge-graded Exercise without a judge.
var ErrNoJudge = errors.New("the Exercise is judge-graded and no judge is given")

// Grader grades Attempts: by the Exercise's check where it has one, by a judge otherwise.
type Grader struct {
	// Judge grades the judge-graded Exercises and gives a second opinion on a failed check; nil grades by tests only.
	Judge        Judge
	CheckTimeout time.Duration // 0 means DefaultCheckTimeout
}

// Grade grades attempt a at Exercise x. A judge of the candidate's family or Provider is refused, whatever the
// caller meant. An Attempt that changed nothing fails without asking the judge.
func (g Grader) Grade(ctx context.Context, x Exercise, a Attempt) (Grade, error) {
	gr := Grade{Exercise: x.ID, Attempt: a.Number, Model: a.Model, Mode: a.Mode, Graded: x.Graded}
	if g.Judge != nil && SameFamily(g.Judge.Model(), a.Model) {
		return gr, fmt.Errorf("judge %s is of the family of the candidate %s: use a model of another family and Provider",
			g.Judge.Model(), a.Model)
	}
	testGraded := x.Graded == GradedTests && x.Check != nil
	if !testGraded {
		gr.Graded = GradedJudge
		if g.Judge == nil {
			return gr, ErrNoJudge
		}
	}
	empty := strings.TrimSpace(a.Diff) == ""
	if testGraded {
		if empty {
			gr.Tests = &CheckResult{Error: "the Attempt changed nothing"}
		} else {
			timeout := g.CheckTimeout
			if timeout <= 0 {
				timeout = DefaultCheckTimeout
			}
			res, err := RunCheck(ctx, x, a.Diff, timeout)
			if err != nil {
				return gr, err
			}
			gr.Tests = &res
		}
		if gr.Tests.Passed {
			gr.Solved = 1
			return gr, nil
		}
		if empty || g.Judge == nil {
			return gr, nil
		}
	} else if empty {
		gr.Judge = &Verdict{Model: g.Judge.Model(), Verdict: VerdictFail, Reason: "the Attempt changed nothing"}
		return gr, nil
	}
	v, err := g.judge(ctx, x, a, gr.Tests)
	if err != nil {
		return gr, err
	}
	gr.Judge = &v
	if testGraded {
		// The check decides; the judge only flags a failure it would have accepted, for a human.
		gr.Disagree = v.Verdict == VerdictAccept
		return gr, nil
	}
	switch v.Verdict {
	case VerdictAccept:
		gr.Solved = 1
	case VerdictPartial:
		gr.Solved = 0.5
	}
	return gr, nil
}

// Review is an Attempt a human should look at, and why.
type Review struct {
	Exercise string `json:"exercise"`
	Attempt  int    `json:"attempt"`
	Model    string `json:"model"`
	Mode     string `json:"mode"`
	Why      string `json:"why"`
}

// HumanCheck is the list of Attempts a human needs to look at instead of every one: those where the check and the
// judge disagree, those the judge could not grade, and SampleSize judge-graded ones picked at random (seed makes the
// pick repeatable). Order: the disagreements and ungraded ones as given, then the sample in the order given.
func HumanCheck(grades []Grade, seed uint64) []Review {
	var out []Review
	var pool []int
	for i, g := range grades {
		switch {
		case g.Disagree:
			out = append(out, reviewOf(g, ReviewDisagree))
		case g.Ungraded():
			out = append(out, reviewOf(g, ReviewUngraded))
		case g.Graded == GradedJudge && g.Judge != nil:
			pool = append(pool, i)
		}
	}
	r := rand.New(rand.NewPCG(seed, seed^0x9e3779b97f4a7c15))
	r.Shuffle(len(pool), func(i, j int) { pool[i], pool[j] = pool[j], pool[i] })
	pool = pool[:min(SampleSize, len(pool))]
	slices.Sort(pool)
	for _, i := range pool {
		out = append(out, reviewOf(grades[i], ReviewSample))
	}
	return out
}

func reviewOf(g Grade, why string) Review {
	return Review{Exercise: g.Exercise, Attempt: g.Attempt, Model: g.Model, Mode: g.Mode, Why: why}
}

// RunCheck runs x's check on what the Attempt left: a shallow clone of the Exercise's parent, the diff applied except
// for the files the merge's tests own (the Attempt's changes to them are dropped, so it cannot write a test that
// passes), then the merge's test files, then the command, in the environment and the jail of the Harness with the
// network denied. It returns whether it passed; a diff that does not apply, a failing check and a check over its time
// are results, not errors. The clone is deleted whatever happens. A Host that cannot jail it refuses with ErrNoJail.
func RunCheck(ctx context.Context, x Exercise, diff string, timeout time.Duration) (CheckResult, error) {
	if x.Check == nil {
		return CheckResult{}, fmt.Errorf("exercise %s has no check", x.ID)
	}
	if err := jailReady(); err != nil {
		return CheckResult{}, err
	}
	src, err := source(ctx, x.Repo, x.Parent)
	if err != nil {
		if ctx.Err() != nil {
			return CheckResult{}, ctx.Err()
		}
		return CheckResult{}, fmt.Errorf("exercise %s: %w", x.ID, err)
	}
	root, err := os.MkdirTemp("", "vesta-grade-*")
	if err != nil {
		return CheckResult{}, err
	}
	defer os.RemoveAll(root)
	work := filepath.Join(root, "work")
	if err := shallowClone(ctx, src, x.Parent, work); err != nil {
		if ctx.Err() != nil {
			return CheckResult{}, ctx.Err()
		}
		return CheckResult{}, err
	}
	env, err := baseEnv(root)
	if err != nil {
		return CheckResult{}, err
	}
	env = denyNetwork(env, "127.0.0.1")
	// The check runs the candidate's code, so it is jailed like the Attempt was.
	j := newJail(root, "", env, secretsOf(x, src))
	if err := runSetup(ctx, j, work, env, x.Setup); err != nil {
		if ctx.Err() != nil {
			return CheckResult{}, ctx.Err()
		}
		return CheckResult{}, fmt.Errorf("exercise %s: %w", x.ID, err)
	}
	if err := applyPatch(ctx, work, diff, x.Check.Files); err != nil {
		if ctx.Err() != nil {
			return CheckResult{}, ctx.Err()
		}
		return CheckResult{Error: "the Attempt's diff does not apply: " + err.Error()}, nil
	}
	if x.Check.TestPatch != "" {
		if err := applyPatch(ctx, work, x.Check.TestPatch, nil); err != nil {
			return CheckResult{}, fmt.Errorf("exercise %s: its tests do not apply: %w", x.ID, err)
		}
	}
	rctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	cmd, err := j.command(context.Background(), work, env, "sh", "-c", x.Check.Command)
	if err != nil {
		return CheckResult{}, err
	}
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	var out tail
	cmd.Stdout, cmd.Stderr = &out, &out
	if err := cmd.Start(); err != nil {
		return CheckResult{}, err
	}
	done := make(chan error, 1)
	go func() { done <- cmd.Wait() }()
	var waitErr error
	select {
	case waitErr = <-done:
	case <-rctx.Done():
		syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL)
		waitErr = <-done
	}
	syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL) // what the check left behind dies with its group
	switch {
	case ctx.Err() != nil:
		return CheckResult{}, ctx.Err()
	case errors.Is(rctx.Err(), context.DeadlineExceeded):
		return CheckResult{Error: "the check took more than " + timeout.String(), Output: out.String()}, nil
	case waitErr != nil:
		return CheckResult{Error: waitErr.Error(), Output: out.String()}, nil
	}
	return CheckResult{Passed: true}, nil
}

// applyPatch applies patch in dir, leaving out the files named in exclude.
func applyPatch(ctx context.Context, dir, patch string, exclude []string) error {
	args := []string{"-C", dir, "apply", "--whitespace=nowarn", "--binary"}
	for _, f := range exclude {
		args = append(args, "--exclude="+f)
	}
	cmd := exec.CommandContext(ctx, "git", append(args, "-")...)
	cmd.Stdin = strings.NewReader(patch)
	if out, err := cmd.CombinedOutput(); err != nil {
		return errors.New(errLast(strings.TrimSpace(string(out)), err))
	}
	return nil
}

func errLast(out string, err error) string {
	if out == "" {
		return err.Error()
	}
	if len(out) > 400 {
		out = "..." + out[len(out)-400:]
	}
	return out
}
