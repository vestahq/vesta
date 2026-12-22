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
	"strings"
	"time"

	"github.com/vestahq/vesta/internal/exam"
)

type examAddOptions struct {
	repo, commit, session, base, reference, task, check, build, setup, kind string
	pr, timeout                                                             int
}

func examAddFlags() (*flag.FlagSet, *examAddOptions) {
	o := &examAddOptions{}
	fs := newFlagSet("exam add")
	fs.StringVar(&o.repo, "repo", "", "the git `PATH` of the repo (default: the current directory; for --session, the directory the session ran in)")
	fs.StringVar(&o.commit, "commit", "", "make the Exercise of this `COMMIT`: its parent is the start, its message the instructions, its diff the reference")
	fs.IntVar(&o.pr, "pr", 0, "make the Exercise of merged pull request `N`, found with gh")
	fs.StringVar(&o.session, "session", "", "make the Exercise of omp session `ID`: its first message is the task, the commit before it started the base, the last commit made while it ran the reference")
	fs.StringVar(&o.base, "base", "", "start a task written by hand at this `COMMIT`; with --session, replace its start commit")
	fs.StringVar(&o.reference, "reference", "", "the `COMMIT` that does the task: its diff is the reference and a --check must pass at it; with --session, replace the session's fix")
	fs.StringVar(&o.task, "task", "", "the instructions `TEXT`: required with --base, replaces the message or the session's first message otherwise")
	fs.StringVar(&o.check, "check", "", "the check `COMMAND`: it must fail at the base (with the reference's tests applied) and pass at the reference, else a judge grades; {files} stands for those test files")
	fs.StringVar(&o.build, "build", "", "the build `COMMAND` that must pass at the base (default: go build ./... for a Go module, else none)")
	fs.StringVar(&o.setup, "setup", "", "a `COMMAND` run in each clone before an Attempt and before its check, with the network off: what the tree needs and git does not hold, such as installed dependencies")
	fs.StringVar(&o.kind, "kind", "", "file the Exercise as `KIND`: fix, feature, refactor or docs (default: guessed from the task and the diff)")
	fs.IntVar(&o.timeout, "timeout", 600, "each build or check may take this many `SECONDS`")
	return fs, o
}

func examAdd(args []string, out io.Writer) error {
	fs, o := examAddFlags()
	if len(args) == 0 || strings.HasPrefix(args[0], "-") {
		return usageWhy("exam", "add", "the Exam's name is required")
	}
	name := args[0]
	if err := fs.Parse(args[1:]); err != nil {
		return usageWhy("exam", "add", err.Error())
	}
	switch {
	case fs.NArg() != 0:
		return usageWhy("exam", "add", fmt.Sprintf("unexpected arguments %q", fs.Args()))
	case !exam.ValidName(name):
		return usageWhy("exam", "add", fmt.Sprintf("%q: use lowercase letters, digits, - _ and . for an Exam's name", name))
	case o.timeout < 1 || o.pr < 0:
		return usageWhy("exam", "add", "--timeout must be positive and --pr a pull request number")
	}
	cookbook, err := examCookbookDir()
	if err != nil {
		return err
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	defer stop()
	req := exam.Request{Commit: o.commit, PR: o.pr, Base: o.base, Reference: o.reference, Task: o.task, Kind: o.kind,
		Check: o.check, Build: o.build, Setup: o.setup}
	repoPath := o.repo
	if o.session != "" {
		dir, err := ompSessions()
		if err != nil {
			return err
		}
		path, err := exam.FindSession(dir, o.session)
		if err != nil {
			return err
		}
		s, err := exam.ReadSession(path)
		if err != nil {
			return err
		}
		req.Session = &s
		if repoPath == "" {
			repoPath = s.Cwd
		}
	}
	if repoPath == "" {
		repoPath = "."
	}
	if req.Repo, err = exam.RepoAt(repoPath); err != nil {
		return err
	}
	c, err := req.Candidate(ctx)
	if err != nil {
		return err
	}
	res, err := exam.Add(ctx, c, req.Commands(), time.Duration(o.timeout)*time.Second)
	if err != nil {
		if ctx.Err() != nil {
			return errors.New("interrupted: nothing was added")
		}
		return err
	}
	dir := exam.Path(cookbook, name)
	e, changed, err := exam.Append(dir, name, res.Exercise, time.Now())
	if err != nil {
		return err
	}
	reply := exam.NewAdded(e, changed, res)
	if changed {
		reply.Commit = exam.CommitDir(ctx, cookbook, dir, fmt.Sprintf("Exam %s v%d: add Exercise %s", e.Name, e.Version, res.Exercise.ID))
	}
	if jsonOut {
		return printJSON(out, reply)
	}
	x := res.Exercise
	if changed {
		fmt.Fprintf(out, "added Exercise %s to Exam %s: now version %d, hash %.12s, %d Exercises\n", x.ID, e.Name, e.Version, e.Hash, len(e.Exercises))
	} else {
		fmt.Fprintf(out, "unchanged: Exercise %s is already in Exam %s (version %d)\n", x.ID, e.Name, e.Version)
	}
	fmt.Fprintf(out, "%s, from a %s, %d files, %d lines, repo %s\n", x.Kind, sourceText(x.Source), x.Files, x.Lines, x.Repo.Name)
	if x.Graded == exam.GradedTests {
		fmt.Fprintln(out, "graded by tests")
	} else if o.check != "" {
		fmt.Fprintf(out, "graded by a judge: the check you gave was not verified (%s)\n", res.Note)
	} else {
		fmt.Fprintf(out, "graded by a judge (%s)\n", res.Note)
	}
	for _, v := range reply.Verified {
		fmt.Fprintln(out, "verified: "+v)
	}
	if changed {
		fmt.Fprintln(out, "older reports of this Exam are of an older version of it")
	}
	if reply.Commit != "" {
		fmt.Fprintf(out, "committed %.12s in the Cookbook\n", reply.Commit)
	}
	return nil
}

// sourceText names how an Exercise was made.
func sourceText(source string) string {
	switch source {
	case exam.SourceCommit:
		return "commit"
	case exam.SourcePR:
		return "pull request"
	case exam.SourceScratch:
		return "task written by hand"
	case exam.SourceSession:
		return "session"
	}
	return "merge found by build"
}

func examRm(args []string, out io.Writer) error {
	if len(args) < 2 {
		return usageWhy("exam", "rm", "the Exam's name and at least one Exercise id are required")
	}
	cookbook, err := examCookbookDir()
	if err != nil {
		return err
	}
	dir := exam.Path(cookbook, args[0])
	if !exam.ValidName(args[0]) {
		return usageWhy("exam", "rm", fmt.Sprintf("%q is not an Exam's name", args[0]))
	}
	e, err := exam.Remove(dir, args[1:], time.Now())
	if err != nil {
		return err
	}
	commit := exam.CommitDir(context.Background(), cookbook, dir, fmt.Sprintf("Exam %s v%d: remove %d Exercise(s)", e.Name, e.Version, len(args)-1))
	if jsonOut {
		return printJSON(out, map[string]any{"exam": e.Name, "version": e.Version, "hash": e.Hash, "exercises": len(e.Exercises),
			"removed": args[1:], "commit": commit})
	}
	fmt.Fprintf(out, "removed %d from Exam %s: now version %d, hash %.12s, %d Exercises\n", len(args)-1, e.Name, e.Version, e.Hash, len(e.Exercises))
	if commit != "" {
		fmt.Fprintf(out, "committed %.12s in the Cookbook\n", commit)
	}
	return nil
}

// examLsExam lists the Exercises of one Exam.
func examLsExam(name string, out io.Writer) error {
	cookbook, err := examCookbookDir()
	if err != nil {
		return err
	}
	if !exam.ValidName(name) {
		return usageWhy("exam", "ls", fmt.Sprintf("%q is not an Exam's name", name))
	}
	dir := exam.Path(cookbook, name)
	e, err := exam.Load(dir)
	if errors.Is(err, os.ErrNotExist) {
		return fmt.Errorf("no Exam %q in the Cookbook", name)
	}
	if err != nil {
		return err
	}
	if jsonOut {
		return printJSON(out, e)
	}
	fmt.Fprintf(out, "%s v%d %.12s, %d Exercises, built %s\n", e.Name, e.Version, e.Hash, len(e.Exercises), e.Built.Local().Format("2006-01-02"))
	for _, en := range e.Exercises {
		x, err := exam.LoadExercise(dir, en.ID)
		if err != nil {
			return err
		}
		if en.Source == "" {
			en.Source = "mined"
		}
		held := ""
		if en.Heldout {
			held = " held out"
		}
		fmt.Fprintf(out, "  %s %-12s %-8s %-6s %-8s%s %s\n", en.ID, filepath.Base(en.Repo), en.Kind, en.Graded, en.Source, held,
			errLine(strings.SplitN(x.Instructions, "\n", 2)[0], 60))
	}
	return nil
}
