package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"os/signal"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/vestahq/vesta/internal/config"
	"github.com/vestahq/vesta/internal/exam"
)

func init() {
	commands["exam"] = command{usage: examUsage, json: true, run: runExam, flags: func(sub string) *flag.FlagSet {
		switch sub {
		case "build":
			fs, _ := examBuildFlags()
			return fs
		case "probe":
			fs, _ := examProbeFlags()
			return fs
		case "add":
			fs, _ := examAddFlags()
			return fs
		case "attempt":
			fs, _ := examAttemptFlags()
			return fs
		case "grade":
			fs, _ := examGradeFlags()
			return fs
		case "report":
			fs, _ := examReportFlags()
			return fs
		case "calibrate":
			fs, _ := examOnlineFlags("exam calibrate", true)
			return fs
		case "propose":
			fs, _ := examOnlineFlags("exam propose", false)
			return fs
		}
		return nil
	}}
}

const examUsage = `exam build --repo PATH [--repo PATH...] [--name main] [--since 90d] [--n 20] [--build CMD] [--test CMD] [--timeout 600] [--replace]
exam probe --candidate MODEL [--client exam] [--url URL] [--timeout 120]
exam attempt --candidate MODEL [--exam main] [--exercise ID...] [--attempts 3] [--mode both] [--wall 1200] [--turns 60] [--network] [--client exam] [--url URL] [--omp omp]
exam grade [--exam main] [--attempts FILE] [--judge MODEL] [--confirm-quota] [--force] [--check-timeout 600] [--judge-timeout 600] [--seed N]
exam report --role ROLE --candidate MODEL --attempts FILE --grades FILE [--exam main] [--probe FILE] [--reference MODEL] [--harness VERSION] [--remote] [--save]
exam reports [EXAM]
exam calibrate [--exam main] [--since 7d] [--pass 0.5] [--min-steps 20] [--kept 0.6]
exam propose [--exam main] [--since 7d]
exam add EXAM (--commit SHA | --pr N | --session ID | --base SHA --task TEXT) [--repo PATH] [--reference SHA] [--task TEXT] [--check CMD] [--build CMD] [--setup CMD] [--kind KIND] [--timeout 600]
exam rm EXAM ID...
exam ls [EXAM]`

// examCookbookDir is the Cookbook directory Exams are written to; tests replace it.
var examCookbookDir = func() (string, error) {
	h, err := config.Load(config.DefaultPath())
	if err != nil {
		return "", err
	}
	return h.Cookbook, nil
}

func runExam(args []string, out io.Writer) error {
	if len(args) == 0 {
		return usageErr("exam", "")
	}
	switch args[0] {
	case "build":
		return examBuild(args[1:], out)
	case "probe":
		return examProbe(args[1:], out)
	case "add":
		return examAdd(args[1:], out)
	case "rm":
		return examRm(args[1:], out)
	case "attempt":
		return examAttempt(args[1:], out)
	case "grade":
		return examGrade(args[1:], out)
	case "report":
		return examReport(args[1:], out)
	case "calibrate":
		return examCalibrate(args[1:], out)
	case "propose":
		return examPropose(args[1:], out)
	case "reports":
		return examReports(args[1:], out)
	case "ls":
		switch len(args) {
		case 1:
			return examLs(out)
		case 2:
			return examLsExam(args[1], out)
		}
	}
	return usageErr("exam", args[0])
}

type examBuildOptions struct {
	repos       []string
	name, since string
	n, timeout  int
	build, test string
	replace     bool
}

func examBuildFlags() (*flag.FlagSet, *examBuildOptions) {
	o := &examBuildOptions{}
	fs := newFlagSet("exam build")
	fs.Func("repo", "a git `PATH` to take Exercises from; repeat it for more repos (required)", func(v string) error {
		o.repos = append(o.repos, v)
		return nil
	})
	fs.StringVar(&o.name, "name", "main", "the Exam's `NAME`, a directory of vesta/exams/ in the Cookbook")
	fs.StringVar(&o.since, "since", "90d", "leave out merges older than this `AGE`: a number of days like 90d, or a Go duration")
	fs.IntVar(&o.n, "n", 20, "make at most this many `EXERCISES`")
	fs.StringVar(&o.build, "build", "", "the build `COMMAND` that must pass at each parent (default: go build ./... for a Go module, else none)")
	fs.StringVar(&o.test, "test", "", "the check `COMMAND` run with the merge's tests applied; {files} stands for those test files (default: go test of their packages for a Go module, else judge-graded)")
	fs.IntVar(&o.timeout, "timeout", 600, "each build or check may take this many `SECONDS`")
	fs.BoolVar(&o.replace, "replace", false, "replace a frozen Exam that holds other Exercises, as its next version")
	return fs, o
}

// parseAge reads "90d" or a Go duration.
func parseAge(s string) (time.Duration, error) {
	if d, ok := strings.CutSuffix(s, "d"); ok {
		n, err := strconv.Atoi(d)
		if err != nil || n < 0 {
			return 0, fmt.Errorf("invalid age %q", s)
		}
		return time.Duration(n) * 24 * time.Hour, nil
	}
	d, err := time.ParseDuration(s)
	if err != nil || d < 0 {
		return 0, fmt.Errorf("invalid age %q", s)
	}
	return d, nil
}

type examBuildReply struct {
	Name       string      `json:"name"`
	Version    int         `json:"version"`
	Hash       string      `json:"hash"`
	Dir        string      `json:"dir"`
	Exercises  int         `json:"exercises"`
	TestGraded int         `json:"test_graded"`
	Judged     int         `json:"judge_graded"`
	Considered int         `json:"considered"`
	Rejected   exam.Reject `json:"rejected,omitempty"`
	Unverified exam.Reject `json:"unverified,omitempty"`
	Unchanged  bool        `json:"unchanged,omitempty"`
	Commit     string      `json:"commit,omitempty"`
}

func examBuild(args []string, out io.Writer) error {
	fs, o := examBuildFlags()
	if err := fs.Parse(args); err != nil {
		return usageWhy("exam", "build", err.Error())
	}
	switch {
	case len(o.repos) == 0:
		return usageWhy("exam", "build", "--repo is required")
	case fs.NArg() != 0:
		return usageWhy("exam", "build", fmt.Sprintf("unexpected arguments %q", fs.Args()))
	case !exam.ValidName(o.name):
		return usageWhy("exam", "build", fmt.Sprintf("--name %q: use lowercase letters, digits, - _ and .", o.name))
	case o.n < 1 || o.timeout < 1:
		return usageWhy("exam", "build", "--n and --timeout must be positive")
	}
	age, err := parseAge(o.since)
	if err != nil {
		return usageWhy("exam", "build", "--since: "+err.Error())
	}
	cookbook, err := examCookbookDir()
	if err != nil {
		return err
	}
	var repos []exam.Repo
	names := map[string]bool{}
	for _, p := range o.repos {
		r, err := exam.RepoAt(p)
		if err != nil {
			return err
		}
		if names[r.Name] {
			return fmt.Errorf("two repos are named %q: exercises are told apart by repo name", r.Name)
		}
		names[r.Name] = true
		repos = append(repos, r)
	}
	cmds := map[string]exam.Commands{}
	for _, r := range repos {
		cmds[r.Name] = exam.Commands{Build: o.build, Test: o.test}
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	defer stop()
	progress := func(x exam.Exercise, _ exam.Outcome) {
		if !jsonOut {
			fmt.Fprintf(out, "  %s %-8s %-6s %s\n", x.ID, x.Repo.Name, x.Graded, errLine(strings.SplitN(x.Instructions, "\n", 2)[0], 70))
		}
	}
	res, err := exam.Build(ctx, exam.Options{Repos: repos, Since: time.Now().Add(-age), N: o.n, Commands: cmds,
		Timeout: time.Duration(o.timeout) * time.Second, Progress: progress})
	if err != nil {
		if ctx.Err() != nil {
			return errors.New("interrupted: nothing was saved")
		}
		return err
	}
	if len(res.Exercises) == 0 {
		return fmt.Errorf("no Exercise: %d merges considered, rejected %v, unverified %v; try a longer --since", res.Considered, res.Rejected, res.Unverified)
	}
	dir := exam.Path(cookbook, o.name)
	e, changed, err := exam.Save(dir, o.name, res.Exercises, time.Now(), o.replace)
	if err != nil {
		return err
	}
	reply := examBuildReply{Name: e.Name, Version: e.Version, Hash: e.Hash, Dir: dir, Exercises: len(e.Exercises),
		Considered: res.Considered, Rejected: res.Rejected, Unverified: res.Unverified, Unchanged: !changed}
	for _, en := range e.Exercises {
		if en.Graded == exam.GradedTests {
			reply.TestGraded++
		} else {
			reply.Judged++
		}
	}
	if changed {
		reply.Commit = exam.CommitDir(ctx, cookbook, dir, fmt.Sprintf("Exam %s v%d: %d Exercises", e.Name, e.Version, len(e.Exercises)))
	}
	if jsonOut {
		return printJSON(out, reply)
	}
	verb := "froze"
	if !changed {
		verb = "unchanged:"
	}
	fmt.Fprintf(out, "%s Exam %s version %d, hash %.12s: %d Exercises, %d graded by tests, %d by a judge\n", verb, e.Name, e.Version,
		e.Hash, reply.Exercises, reply.TestGraded, reply.Judged)
	fmt.Fprintf(out, "%d merges considered; rejected %s; sent to the judge or dropped %s\n", res.Considered, reasons(res.Rejected), reasons(res.Unverified))
	fmt.Fprintln(out, "files in "+dir)
	if reply.Commit != "" {
		fmt.Fprintf(out, "committed %.12s in the Cookbook\n", reply.Commit)
	}
	return nil
}

func reasons(m exam.Reject) string {
	if len(m) == 0 {
		return "none"
	}
	var parts []string
	for k, v := range m {
		parts = append(parts, fmt.Sprintf("%d %s", v, k))
	}
	slices.Sort(parts)
	return strings.Join(parts, ", ")
}

func examLs(out io.Writer) error {
	cookbook, err := examCookbookDir()
	if err != nil {
		return err
	}
	dirs, _ := filepath.Glob(filepath.Join(cookbook, "vesta", "exams", "*", "exam.json"))
	var exams []exam.Exam
	for _, p := range dirs {
		e, err := exam.Load(filepath.Dir(p))
		if err != nil {
			return err
		}
		exams = append(exams, e)
	}
	if jsonOut {
		if exams == nil {
			exams = []exam.Exam{}
		}
		return printJSON(out, exams)
	}
	if len(exams) == 0 {
		fmt.Fprintln(out, "no Exam in the Cookbook\nnext: vesta exam build --repo PATH")
		return nil
	}
	for _, e := range exams {
		tests := 0
		for _, en := range e.Exercises {
			if en.Graded == exam.GradedTests {
				tests++
			}
		}
		fmt.Fprintf(out, "%-16s v%d %.12s %3d Exercises, %d by tests, built %s\n", e.Name, e.Version, e.Hash,
			len(e.Exercises), tests, e.Built.Local().Format("2006-01-02"))
	}
	return nil
}
