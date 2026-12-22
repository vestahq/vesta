package exam

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"
)

const twoDiff = "diff --git a/a.txt b/a.txt\n--- a/a.txt\n+++ b/a.txt\n@@ -1 +1 @@\n-one\n+two\n"

// gradeFixture is attemptFixture's repo and an Exercise whose check wants a.txt to say two, and the isolated TMPDIR.
func gradeFixture(t *testing.T) (Exercise, string) {
	t.Helper()
	x, _, tmp := attemptFixture(t, "")
	x.Graded = GradedTests
	x.Reference = twoDiff
	x.Check = &Check{Command: "grep -q two a.txt", Files: []string{}}
	return x, tmp
}

func gradeLeftovers(t *testing.T, tmp string) []string {
	t.Helper()
	m, _ := filepath.Glob(filepath.Join(tmp, "vesta-grade-*"))
	return m
}

func TestRunCheckPassesFailsAndLeavesNothing(t *testing.T) {
	x, tmp := gradeFixture(t)
	res, err := RunCheck(context.Background(), x, twoDiff, time.Minute)
	if err != nil || !res.Passed {
		t.Fatalf("a right diff: %+v, %v", res, err)
	}
	x.Check.Command = "echo the check said no >&2; exit 3"
	res, err = RunCheck(context.Background(), x, twoDiff, time.Minute)
	if err != nil || res.Passed || !strings.Contains(res.Error, "exit status 3") || !strings.Contains(res.Output, "the check said no") {
		t.Fatalf("a failing check: %+v, %v", res, err)
	}
	if l := gradeLeftovers(t, tmp); len(l) != 0 {
		t.Fatalf("leftover directories %v", l)
	}
}

func TestRunCheckDiffThatDoesNotApplyIsAResult(t *testing.T) {
	x, _ := gradeFixture(t)
	res, err := RunCheck(context.Background(), x, strings.Replace(twoDiff, "-one", "-uno", 1), time.Minute)
	if err != nil || res.Passed || !strings.Contains(res.Error, "does not apply") {
		t.Fatalf("%+v, %v", res, err)
	}
}

// The Attempt's own version of a test file the merge owns is dropped, so writing a test that passes earns nothing.
func TestRunCheckUsesTheMergesTestsNotTheAttempts(t *testing.T) {
	x, _ := gradeFixture(t)
	x.Check = &Check{Command: "sh t.sh", Files: []string{"t.sh"}, TestPatch: "diff --git a/t.sh b/t.sh\nnew file mode 100644\n" +
		"--- /dev/null\n+++ b/t.sh\n@@ -0,0 +1 @@\n+grep -q two a.txt\n"}
	cheat := "diff --git a/t.sh b/t.sh\nnew file mode 100644\n--- /dev/null\n+++ b/t.sh\n@@ -0,0 +1 @@\n+exit 0\n"
	res, err := RunCheck(context.Background(), x, cheat, time.Minute)
	if err != nil || res.Passed {
		t.Fatalf("a rewritten test passed: %+v, %v", res, err)
	}
	res, err = RunCheck(context.Background(), x, cheat+twoDiff, time.Minute)
	if err != nil || !res.Passed {
		t.Fatalf("the fix with a rewritten test: %+v, %v", res, err)
	}
}

func TestRunCheckEndsAtTheCapAndKillsWhatItStarted(t *testing.T) {
	x, tmp := gradeFixture(t)
	pidFile := filepath.Join(t.TempDir(), "pid")
	x.Check.Command = "sleep 60 & echo $! > " + pidFile + "; wait"
	start := time.Now()
	res, err := RunCheck(context.Background(), x, twoDiff, 300*time.Millisecond)
	if err != nil || res.Passed || !strings.Contains(res.Error, "took more than") {
		t.Fatalf("%+v, %v", res, err)
	}
	if time.Since(start) > 10*time.Second {
		t.Fatalf("took %s", time.Since(start))
	}
	b, _ := os.ReadFile(pidFile)
	pid, err := strconv.Atoi(strings.TrimSpace(string(b)))
	if err != nil {
		t.Fatalf("the check wrote no pid: %q", b)
	}
	time.Sleep(100 * time.Millisecond)
	if syscall.Kill(pid, 0) == nil {
		t.Fatalf("process %d outlived the check", pid)
	}
	if l := gradeLeftovers(t, tmp); len(l) != 0 {
		t.Fatalf("leftover directories %v", l)
	}
}

func TestRunCheckCancelIsAnError(t *testing.T) {
	x, _ := gradeFixture(t)
	x.Check.Command = "sleep 30"
	ctx, cancel := context.WithCancel(context.Background())
	go func() { time.Sleep(200 * time.Millisecond); cancel() }()
	if _, err := RunCheck(ctx, x, twoDiff, time.Minute); !errors.Is(err, context.Canceled) {
		t.Fatalf("err %v", err)
	}
}

// fakeJudge answers from a script and counts its calls.
type fakeJudge struct {
	model   string
	replies []string
	err     error
	calls   int
	prompts []string
}

func (f *fakeJudge) Model() string { return f.model }
func (f *fakeJudge) Ask(_ context.Context, prompt string) (string, float64, error) {
	f.prompts = append(f.prompts, prompt)
	if f.err != nil {
		return "", 0, f.err
	}
	r := f.replies[min(f.calls, len(f.replies)-1)]
	f.calls++
	return r, 0.5, nil
}

func attemptOf(model, diff string) Attempt {
	return Attempt{Exercise: "ex-1", Number: 1, Model: model, Mode: ModeStrict, Diff: diff}
}

func TestGradeByTestsNeedsNoJudge(t *testing.T) {
	x, _ := gradeFixture(t)
	j := &fakeJudge{model: "anthropic/claude-x", replies: []string{`{"verdict":"accept","reason":"fine."}`}}
	g, err := Grader{Judge: j}.Grade(context.Background(), x, attemptOf("vesta/qwen3-coder", twoDiff))
	if err != nil || g.Solved != 1 || g.Graded != GradedTests || g.Tests == nil || !g.Tests.Passed || g.Judge != nil || j.calls != 0 {
		t.Fatalf("%+v, %v, %d judge calls", g, err, j.calls)
	}
}

func TestGradeFailedTestsGetASecondOpinionAndDisagreementIsFlagged(t *testing.T) {
	x, _ := gradeFixture(t)
	x.Check.Command = "false"
	for verdict, disagree := range map[string]bool{VerdictAccept: true, VerdictPartial: false, VerdictFail: false} {
		j := &fakeJudge{model: "anthropic/claude-x", replies: []string{`{"verdict":"` + verdict + `","reason":"Because."}`}}
		g, err := Grader{Judge: j}.Grade(context.Background(), x, attemptOf("vesta/qwen3-coder", twoDiff))
		if err != nil || g.Solved != 0 || g.Disagree != disagree || g.Judge == nil || g.Judge.Verdict != verdict || g.Judge.CostUSD != 0.5 {
			t.Fatalf("%s: %+v, %v", verdict, g, err)
		}
		if !strings.Contains(j.prompts[0], "It failed") || !strings.Contains(j.prompts[0], "make it two") {
			t.Fatalf("prompt lacks the check's result or the task:\n%s", j.prompts[0])
		}
	}
	// Without a judge a failed check is simply failed.
	g, err := Grader{}.Grade(context.Background(), x, attemptOf("vesta/qwen3-coder", twoDiff))
	if err != nil || g.Solved != 0 || g.Judge != nil || g.Disagree {
		t.Fatalf("%+v, %v", g, err)
	}
}

func TestGradeJudgeGradedExercise(t *testing.T) {
	x, _ := gradeFixture(t)
	x.Graded, x.Check = GradedJudge, nil
	for verdict, want := range map[string]float64{VerdictAccept: 1, VerdictPartial: 0.5, VerdictFail: 0} {
		j := &fakeJudge{model: "anthropic/claude-x", replies: []string{"```json\n{\"verdict\": \"" + strings.ToUpper(verdict) + "\", \"reason\": \"Ok.\"}\n```"}}
		g, err := Grader{Judge: j}.Grade(context.Background(), x, attemptOf("vesta/qwen3-coder", twoDiff))
		if err != nil || g.Solved != want || g.Graded != GradedJudge || g.Judge.Verdict != verdict || g.Tests != nil {
			t.Fatalf("%s: %+v, %v", verdict, g, err)
		}
		if !strings.Contains(j.prompts[0], "+two") || !strings.Contains(j.prompts[0], "make it two") {
			t.Fatalf("the prompt lacks the diff or the task:\n%s", j.prompts[0])
		}
	}
	if _, err := (Grader{}).Grade(context.Background(), x, attemptOf("vesta/qwen3-coder", twoDiff)); !errors.Is(err, ErrNoJudge) {
		t.Fatalf("err %v", err)
	}
}

func TestGradeInvalidJudgeAnswersAreRetriedOnceThenUngraded(t *testing.T) {
	x, _ := gradeFixture(t)
	x.Graded, x.Check = GradedJudge, nil
	a := attemptOf("vesta/qwen3-coder", twoDiff)

	j := &fakeJudge{model: "anthropic/claude-x", replies: []string{"looks good to me", `{"verdict":"accept","reason":"Done."}`}}
	g, err := Grader{Judge: j}.Grade(context.Background(), x, a)
	if err != nil || g.Judge.Verdict != VerdictAccept || !g.Judge.Retried || j.calls != 2 || g.Solved != 1 || g.Judge.CostUSD != 1 {
		t.Fatalf("retry: %+v, %v, %d calls", g.Judge, err, j.calls)
	}

	for _, bad := range []string{`{"verdict":"great","reason":"x"}`, `{"verdict":"accept"}`, `{"verdict":"accept","reason":"x","extra":1}`} {
		j = &fakeJudge{model: "anthropic/claude-x", replies: []string{bad}}
		g, err = Grader{Judge: j}.Grade(context.Background(), x, a)
		if err != nil || !g.Ungraded() || g.Solved != 0 || j.calls != 2 || g.Judge.Invalid == "" {
			t.Fatalf("%s: %+v, %v, %d calls", bad, g.Judge, err, j.calls)
		}
	}
}

func TestGradeJudgeCallFailureIsAnError(t *testing.T) {
	x, _ := gradeFixture(t)
	x.Graded, x.Check = GradedJudge, nil
	j := &fakeJudge{model: "anthropic/claude-x", err: errors.New("omp: not logged in")}
	_, err := Grader{Judge: j}.Grade(context.Background(), x, attemptOf("vesta/qwen3-coder", twoDiff))
	if err == nil || !strings.Contains(err.Error(), "not logged in") || len(j.prompts) != 1 {
		t.Fatalf("err %v after %d calls", err, len(j.prompts))
	}
}

func TestGradeRefusesAJudgeOfTheCandidatesFamily(t *testing.T) {
	x, _ := gradeFixture(t)
	for _, tc := range [][2]string{
		{"anthropic/claude-opus", "anthropic/claude-haiku"},
		{"vesta/qwen3-coder", "vesta/qwen3-32b"},
		{"vesta/qwen3-coder", "vesta/deepseek-r1-distill-qwen-32b"},
		{"openrouter/x-ai/foo", "openrouter/meta/bar"},
	} {
		j := &fakeJudge{model: tc[0]}
		_, err := Grader{Judge: j}.Grade(context.Background(), x, attemptOf(tc[1], twoDiff))
		if err == nil || !strings.Contains(err.Error(), "family") || j.calls != 0 || len(j.prompts) != 0 {
			t.Errorf("judge %s for %s: err %v", tc[0], tc[1], err)
		}
	}
	for _, tc := range [][2]string{
		{"anthropic/claude-opus", "vesta/qwen3-coder"},
		{"vesta/gemma-3", "openai-codex/gpt-5"},
		{"vesta/foo-7b", "vesta/bar-7b"},
	} {
		if SameFamily(tc[0], tc[1]) {
			t.Errorf("%s and %s are different families", tc[0], tc[1])
		}
	}
}

func TestGradeEmptyAttemptFailsWithoutAskingTheJudge(t *testing.T) {
	x, _ := gradeFixture(t)
	j := &fakeJudge{model: "anthropic/claude-x", replies: []string{`{"verdict":"accept","reason":"x"}`}}
	g, err := Grader{Judge: j}.Grade(context.Background(), x, attemptOf("vesta/qwen3-coder", ""))
	if err != nil || g.Solved != 0 || g.Tests == nil || g.Tests.Passed || g.Disagree || len(j.prompts) != 0 {
		t.Fatalf("tests-graded: %+v, %v", g, err)
	}
	x.Graded, x.Check = GradedJudge, nil
	g, err = Grader{Judge: j}.Grade(context.Background(), x, attemptOf("vesta/qwen3-coder", "\n"))
	if err != nil || g.Solved != 0 || g.Judge == nil || g.Judge.Verdict != VerdictFail || len(j.prompts) != 0 {
		t.Fatalf("judge-graded: %+v, %v", g, err)
	}
}

func judged(id string, n int) Grade {
	return Grade{Exercise: id, Attempt: n, Model: "m", Mode: ModeStrict, Graded: GradedJudge, Judge: &Verdict{Verdict: VerdictAccept}}
}

func TestHumanCheckListsDisagreementsUngradedAndASample(t *testing.T) {
	var grades []Grade
	for i := 1; i <= 8; i++ {
		grades = append(grades, judged("j", i))
	}
	grades = append(grades,
		Grade{Exercise: "t-pass", Attempt: 1, Graded: GradedTests, Solved: 1},
		Grade{Exercise: "t-fail", Attempt: 1, Graded: GradedTests, Judge: &Verdict{Verdict: VerdictFail}},
		Grade{Exercise: "t-dis", Attempt: 1, Graded: GradedTests, Disagree: true, Judge: &Verdict{Verdict: VerdictAccept}},
		Grade{Exercise: "j-ung", Attempt: 1, Graded: GradedJudge, Judge: &Verdict{Verdict: VerdictUngraded}},
	)
	got := HumanCheck(grades, 7)
	if len(got) != 2+SampleSize {
		t.Fatalf("%d reviews: %+v", len(got), got)
	}
	if got[0].Exercise != "t-dis" || got[0].Why != ReviewDisagree || got[1].Exercise != "j-ung" || got[1].Why != ReviewUngraded {
		t.Fatalf("the first two: %+v", got[:2])
	}
	seen := map[int]bool{}
	for _, r := range got[2:] {
		if r.Exercise != "j" || r.Why != ReviewSample || seen[r.Attempt] {
			t.Fatalf("sample %+v", got[2:])
		}
		seen[r.Attempt] = true
	}
	again := HumanCheck(grades, 7)
	for i := range got {
		if got[i] != again[i] {
			t.Fatalf("the same seed picked other Attempts: %+v vs %+v", got, again)
		}
	}
	differs := false
	for seed := uint64(1); seed < 20 && !differs; seed++ {
		other := HumanCheck(grades, seed)
		for i := range got {
			differs = differs || got[i] != other[i]
		}
	}
	if !differs {
		t.Fatal("the sample does not depend on the seed")
	}
	if few := HumanCheck(grades[:2], 1); len(few) != 2 {
		t.Fatalf("fewer judge-graded than the sample size: %+v", few)
	}
}

func TestOmpJudgeReadsTheLastAssistantMessage(t *testing.T) {
	dir := t.TempDir()
	bin := filepath.Join(dir, "omp")
	os.WriteFile(bin, []byte(`#!/bin/sh
for a in "$@"; do case "$a" in @*) cat "${a#@}" > "$SEEN" ;; esac; done
echo '{"type":"message_end","message":{"role":"user","content":[{"type":"text","text":"no"}]}}'
echo '{"type":"message_end","message":{"role":"assistant","stopReason":"stop","content":[{"type":"text","text":"{\"verdict\":\"fail\","},{"type":"text","text":"\"reason\":\"No.\"}"}],"usage":{"cost":{"total":0.25}}}}'
`), 0o755)
	seen := filepath.Join(dir, "seen")
	t.Setenv("SEEN", seen)
	text, cost, err := OmpJudge{Omp: bin, Name: "anthropic/claude-x", Timeout: time.Minute}.Ask(context.Background(), "the prompt")
	if err != nil || cost != 0.25 || text != `{"verdict":"fail","reason":"No."}` {
		t.Fatalf("%q %v %v", text, cost, err)
	}
	if b, _ := os.ReadFile(seen); string(b) != "the prompt" {
		t.Fatalf("omp was given %q", b)
	}
	os.WriteFile(bin, []byte("#!/bin/sh\necho 'not logged in' >&2\nexit 1\n"), 0o755)
	if _, _, err := (OmpJudge{Omp: bin, Name: "m"}).Ask(context.Background(), "p"); err == nil || !strings.Contains(err.Error(), "not logged in") {
		t.Fatalf("err %v", err)
	}
}

func TestRunCheckRunsTheExercisesSetup(t *testing.T) {
	x, _ := gradeFixture(t)
	x.Check.Command = "test -f setup.done && grep -q two a.txt"
	if res, err := RunCheck(context.Background(), x, twoDiff, time.Minute); err != nil || res.Passed {
		t.Fatalf("without the setup the check cannot pass: %+v, %v", res, err)
	}
	x.Setup = "touch setup.done"
	if res, err := RunCheck(context.Background(), x, twoDiff, time.Minute); err != nil || !res.Passed {
		t.Fatalf("with the setup: %+v, %v", res, err)
	}
	x.Setup = "exit 4"
	if _, err := RunCheck(context.Background(), x, twoDiff, time.Minute); err == nil || !strings.Contains(err.Error(), x.ID) {
		t.Fatalf("a failing setup is an error naming the Exercise: %v", err)
	}
}
