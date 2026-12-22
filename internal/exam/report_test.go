package exam

import (
	"testing"
	"time"
)

func TestBuildReportCountsEveryAttemptInCost(t *testing.T) {
	att := func(ex string, n int, mode string, wall int64, cost float64) Attempt {
		return Attempt{Exercise: ex, Number: n, Model: "m", Mode: mode, WallMillis: wall, Turns: 4, ToolCalls: 10, ToolErrors: 1,
			SilentStops: 0, OutputTokens: 1000, CostUSD: cost}
	}
	in := ReportInput{
		Exam: Exam{Name: "main", Version: 1, Hash: "h"}, Role: "task", Candidate: "m", LaunchDigest: "d", Local: false,
		Exercises: map[string]Exercise{"a": {Kind: KindFix}, "b": {Kind: KindFeature}}, At: time.Unix(0, 0),
		Attempts: []Attempt{att("a", 1, ModeStrict, 1000, 1), att("a", 2, ModeStrict, 3000, 1), att("b", 1, ModeStrict, 2000, 2)},
		Grades: []Grade{{Exercise: "a", Attempt: 1, Mode: ModeStrict, Solved: 1}, {Exercise: "a", Attempt: 2, Mode: ModeStrict, Solved: 0.5},
			{Exercise: "b", Attempt: 1, Mode: ModeStrict}},
	}
	r, err := BuildReport(in)
	if err != nil {
		t.Fatal(err)
	}
	m := r.Modes[0]
	if m.Solved != 1.5 || m.Partial != 1 || m.CompletionRate != 0.5 {
		t.Fatalf("completion: %+v", m)
	}
	if m.CostPerSolvedUSD == nil || *m.CostPerSolvedUSD != 4.0/1.5 {
		t.Fatalf("cost per solved must count the failed Attempt: %v", m.CostPerSolvedUSD)
	}
	if m.ToolAccuracy != 0.9 || m.MedianWallMS != 2000 || m.MedianWallSolvedMS != 1000 {
		t.Fatalf("metrics: %+v", m)
	}
	if m.GPUSeconds != 0 {
		t.Fatalf("a Provider model has no GPU time")
	}
	if got := m.Exercises[0]; got.Exercise != "a" || got.SolvedIn != 1 || got.Attempts != 2 || got.Kind != KindFix {
		t.Fatalf("exercise: %+v", got)
	}
}

func TestBuildReportNothingSolvedIsInfinite(t *testing.T) {
	in := ReportInput{Exam: Exam{Hash: "h"}, Candidate: "m", Local: true, ReferenceOutputPrice: ptr(10.0),
		Attempts: []Attempt{{Exercise: "a", Number: 1, Mode: ModeStrict, WallMillis: 5000, OutputTokens: 2_000_000}}}
	r, err := BuildReport(in)
	if err != nil {
		t.Fatal(err)
	}
	m := r.Modes[0]
	if m.CostPerSolvedUSD != nil || m.GPUPerSolved != nil {
		t.Fatalf("nothing solved: cost per solved task must be infinite (nil): %+v", m)
	}
	if m.GPUSeconds != 5 || m.QuotaSavedUSD == nil || *m.QuotaSavedUSD != 20 {
		t.Fatalf("local: %+v", m)
	}
}

func TestReportStale(t *testing.T) {
	r := Report{Hash: "h", LaunchDigest: "d"}
	if r.Stale("h", "d") != StaleNot || r.Stale("h", "") != StaleNot {
		t.Fatal("fresh report reported stale")
	}
	if r.Stale("h2", "d") != StaleExam || r.Stale("h", "d2") != StaleLaunch {
		t.Fatal("a changed Exam hash or launch digest must make the report stale")
	}
}

func TestReportValidateRefusesUnsafePath(t *testing.T) {
	r := Report{Exam: "main", Role: "task", Candidate: "../x", Hash: "h", LaunchDigest: "d", Modes: []ModeReport{{}}}
	if r.Validate() == nil {
		t.Fatal("a candidate that leaves the directory was accepted")
	}
	r.Candidate = "anthropic/claude"
	if got := r.Path(); got != "vesta/exams/main/reports/task/anthropic_claude.json" {
		t.Fatal(got)
	}
	if err := r.Validate(); err != nil {
		t.Fatal(err)
	}
}

func ptr[T any](v T) *T { return &v }

func TestBuildReportConsistencyAndScope(t *testing.T) {
	att := func(ex string, n int, files ...string) Attempt {
		return Attempt{Exercise: ex, Number: n, Mode: ModeStrict, ToolCalls: 4, ToolErrors: 2, Files: files}
	}
	ref := "diff --git a/src/a.ts b/src/a.ts\n--- a/src/a.ts\n+++ b/src/a.ts\n"
	var attempts []Attempt
	var grades []Grade
	// a: solved in 3 of 3; b: 2 of 3; c: 0 of 3 and touches a file the reference does not; d has only two Attempts.
	solved := map[string]int{"a": 3, "b": 2, "c": 0}
	for ex, c := range solved {
		for n := 1; n <= 3; n++ {
			files := []string{"src/a.ts", "src/a.test.ts"}
			if ex == "c" && n == 1 {
				files = append(files, "package.json")
			}
			attempts = append(attempts, att(ex, n, files...))
			s := 0.0
			if n <= c {
				s = 1
			}
			grades = append(grades, Grade{Exercise: ex, Attempt: n, Mode: ModeStrict, Solved: s})
		}
	}
	attempts = append(attempts, att("d", 1), att("d", 2))
	r, err := BuildReport(ReportInput{Exam: Exam{Hash: "h"}, Candidate: "m",
		Exercises: map[string]Exercise{"a": {Reference: ref}, "b": {Reference: ref}, "c": {Reference: ref}, "d": {Reference: ref}},
		Attempts:  attempts, Grades: grades})
	if err != nil {
		t.Fatal(err)
	}
	m := r.Modes[0]
	if m.PassHat3 == nil || *m.PassHat3 != 1.0/3 {
		t.Fatalf("pass^3 is over the Exercises with three Attempts (1, 0, 0): %v", m.PassHat3)
	}
	if m.PassAt1 != 5.0/11 || m.ToolErrorsPerAttempt != 2 || m.OutOfScopeRate != 1.0/11 {
		t.Fatalf("metrics: %+v", m)
	}
}
