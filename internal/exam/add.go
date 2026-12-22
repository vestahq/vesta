package exam

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"time"
)

// ErrDropped is Add's refusal of a Candidate that cannot be an Exercise (it does not build at its base).
var ErrDropped = errors.New("not added")

// RepoAt describes the git repo that holds the directory p: its top level, its name (that of the repository a linked
// worktree belongs to) and its origin.
func RepoAt(p string) (Repo, error) {
	abs, err := filepath.Abs(p)
	if err != nil {
		return Repo{}, err
	}
	top, err := exec.Command("git", "-C", abs, "rev-parse", "--show-toplevel").Output()
	if err != nil {
		return Repo{}, fmt.Errorf("%s is not a git repository", p)
	}
	root := strings.TrimSpace(string(top))
	r := Repo{Name: filepath.Base(root), Path: root}
	// A linked worktree is named after the repo it belongs to, not after its own directory.
	if c, err := exec.Command("git", "-C", root, "rev-parse", "--path-format=absolute", "--git-common-dir").Output(); err == nil {
		if common := strings.TrimSpace(string(c)); filepath.Base(common) == ".git" {
			r.Name = filepath.Base(filepath.Dir(common))
		}
	}
	if u, err := exec.Command("git", "-C", root, "remote", "get-url", "origin").Output(); err == nil {
		r.URL = strings.TrimSpace(string(u))
	}
	return r, nil
}

// This file is how an owner adds an Exercise by hand: from a commit or merged PR, from a task written at a base commit,
// or from an omp session. Each makes a Candidate with no history filter (the owner knows what "good" means for their
// code); Add then verifies it as Build does.

// statedGoal is the title and goal text of a commit: its message, or its pull request's title and body when the
// subject names one and gh finds it.
func statedGoal(ctx context.Context, repo Repo, subject, body string) (title, text string) {
	title, text = subject, strings.TrimSpace(subject+"\n\n"+body)
	if m := prNumber.FindStringSubmatch(subject); m != nil {
		if t, b, ok := pullRequest(ctx, repo.Path, m[1]); ok {
			title, text = t, strings.TrimSpace(t+"\n\n"+b)
		}
	}
	return title, text
}

// assemble makes the Candidate of the change parent..sha, whose files were split into tests and src.
func assemble(ctx context.Context, repo Repo, sha, parent, title, text string, files []string, lines int, tests, src []string) (Candidate, error) {
	ref, err := runGit(ctx, repo.Path, append([]string{"diff", "--binary", parent, sha, "--"}, src...)...)
	if err != nil {
		return Candidate{}, err
	}
	c := Candidate{Repo: repo, Merge: sha, Parent: parent, Files: len(files), Lines: lines, Reference: ref,
		Kind: kindOf(title, files), Instructions: Strip(title, text, sha), TestFiles: tests}
	if len(tests) > 0 {
		if c.TestPatch, err = runGit(ctx, repo.Path, append([]string{"diff", "--binary", parent, sha, "--"}, tests...)...); err != nil {
			return Candidate{}, err
		}
	}
	return c, nil
}

// splitTests files paths as tests and the rest.
func splitTests(files []string) (tests, src []string) {
	for _, p := range files {
		if IsTestFile(p) {
			tests = append(tests, p)
		} else {
			src = append(src, p)
		}
	}
	return tests, src
}

// commitOf resolves rev to the full id of a commit of the repo.
func commitOf(ctx context.Context, repo Repo, rev string) (string, error) {
	if rev == "" || strings.HasPrefix(rev, "-") {
		return "", fmt.Errorf("%q is not a commit", rev)
	}
	out, err := runGit(ctx, repo.Path, "rev-parse", "--verify", "--quiet", rev+"^{commit}")
	if err != nil {
		return "", fmt.Errorf("%q is not a commit of %s", rev, repo.Path)
	}
	return strings.TrimSpace(out), nil
}

// changeOf lists the files and lines that differ between base and tip.
func changeOf(ctx context.Context, repo Repo, base, tip string) (files []string, lines int, err error) {
	stat, err := runGit(ctx, repo.Path, "diff", "--numstat", "-z", base, tip)
	if err != nil {
		return nil, 0, err
	}
	return parseNumstat(stat)
}

// FromCommit makes the Candidate of commit rev (a merge or squash commit, or any commit) against its first parent. task,
// when not empty, replaces the instructions taken from the commit message or its pull request.
func FromCommit(ctx context.Context, repo Repo, rev, task string) (Candidate, error) {
	sha, err := commitOf(ctx, repo, rev)
	if err != nil {
		return Candidate{}, err
	}
	out, err := runGit(ctx, repo.Path, "log", "-1", "--format=%s%x1f%b", sha)
	if err != nil {
		return Candidate{}, err
	}
	subject, body, _ := strings.Cut(out, "\x1f")
	title, text := statedGoal(ctx, repo, strings.TrimSpace(subject), strings.TrimSpace(body))
	return fromMerge(ctx, repo, sha, title, text, task, SourceCommit)
}

// fromMerge is FromCommit once the title and text of the goal are known.
func fromMerge(ctx context.Context, repo Repo, sha, title, text, task, source string) (Candidate, error) {
	parents, err := runGit(ctx, repo.Path, "rev-list", "--parents", "-n", "1", sha)
	if err != nil {
		return Candidate{}, err
	}
	f := strings.Fields(parents)
	if len(f) < 2 {
		return Candidate{}, fmt.Errorf("%.12s is a root commit: it has no parent to start from", sha)
	}
	parent := f[1]
	files, lines, err := changeOf(ctx, repo, parent, sha)
	if err != nil {
		return Candidate{}, err
	}
	tests, src := splitTests(files)
	switch {
	case len(files) == 0:
		return Candidate{}, fmt.Errorf("%.12s changes no file", sha)
	case len(src) == 0:
		return Candidate{}, fmt.Errorf("%.12s changes only test files: there is nothing for a model to write", sha)
	}
	c, err := assemble(ctx, repo, sha, parent, title, text, files, lines, tests, src)
	if err != nil {
		return Candidate{}, err
	}
	if task = strings.TrimSpace(task); task != "" {
		c.Instructions = task
	}
	if c.Instructions == "" {
		return Candidate{}, fmt.Errorf("%.12s has no message to state the task: give it with --task", sha)
	}
	c.Source = source
	return c, nil
}

// FromPR makes the Candidate of merged pull request n of the repo, found with gh. Its merge commit must be in the
// repo.
func FromPR(ctx context.Context, repo Repo, n int, task string) (Candidate, error) {
	if GHBinary == "" {
		return Candidate{}, errors.New("gh is off: use --commit with the merge commit")
	}
	ctx2, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx2, GHBinary, "pr", "view", fmt.Sprint(n), "--json", "state,mergeCommit,title,body")
	cmd.Dir = repo.Path
	out, err := cmd.Output()
	if err != nil {
		var ee *exec.ExitError
		if errors.As(err, &ee) && len(ee.Stderr) > 0 {
			return Candidate{}, fmt.Errorf("gh pr view %d: %s", n, strings.TrimSpace(string(ee.Stderr)))
		}
		return Candidate{}, fmt.Errorf("gh pr view %d: %w", n, err)
	}
	var pr struct {
		State       string `json:"state"`
		MergeCommit struct {
			OID string `json:"oid"`
		} `json:"mergeCommit"`
		Title string `json:"title"`
		Body  string `json:"body"`
	}
	if err := json.Unmarshal(out, &pr); err != nil {
		return Candidate{}, fmt.Errorf("gh pr view %d: unreadable answer: %w", n, err)
	}
	if pr.State != "MERGED" || pr.MergeCommit.OID == "" {
		return Candidate{}, fmt.Errorf("PR #%d is not merged (%s): use --commit with the commit that holds its work", n, strings.ToLower(pr.State))
	}
	sha, err := commitOf(ctx, repo, pr.MergeCommit.OID)
	if err != nil {
		return Candidate{}, fmt.Errorf("the merge commit %.12s of PR #%d is not in %s: git fetch it first", pr.MergeCommit.OID, n, repo.Path)
	}
	title := strings.TrimSpace(pr.Title)
	return fromMerge(ctx, repo, sha, title, strings.TrimSpace(title+"\n\n"+pr.Body), task, SourcePR)
}

// Scratch is a task the owner states at a base commit.
type Scratch struct {
	Base      string // the commit the task starts from (required)
	Task      string // the instructions (required)
	Reference string // the commit that does it: the reference diff and what the check must pass at; may be empty
	Kind      string // one of the Kind constants; empty is guessed from the task and the reference
	Check     bool   // the owner gives a check command: it needs a Reference to pass at
	Source    string // SourceScratch, or SourceSession; empty is SourceScratch
}

var kinds = map[string]bool{KindFix: true, KindFeature: true, KindRefactor: true, KindDocs: true}

// ValidKind reports whether k is one of the Kind constants.
func ValidKind(k string) bool { return kinds[k] }

var spaceRe = regexp.MustCompile(`\s+`)

// FromScratch makes the Candidate of a task written by hand.
func FromScratch(ctx context.Context, repo Repo, s Scratch) (Candidate, error) {
	task := strings.TrimSpace(s.Task)
	switch {
	case task == "":
		return Candidate{}, errors.New("the task is empty: say what the model is to do")
	case s.Kind != "" && !ValidKind(s.Kind):
		return Candidate{}, fmt.Errorf("kind %q: use fix, feature, refactor or docs", s.Kind)
	case s.Check && s.Reference == "":
		return Candidate{}, errors.New("a check is verified against a reference: it must fail at the base and pass at the reference, so give --reference")
	}
	base, err := commitOf(ctx, repo, s.Base)
	if err != nil {
		return Candidate{}, err
	}
	c := Candidate{Repo: repo, Parent: base, Instructions: task, Kind: s.Kind, Explicit: s.Check, Source: s.Source}
	if c.Source == "" {
		c.Source = SourceScratch
	}
	var names []string
	if s.Reference != "" {
		ref, err := commitOf(ctx, repo, s.Reference)
		if err != nil {
			return Candidate{}, err
		}
		if ref == base {
			return Candidate{}, errors.New("the reference is the base commit: it changes nothing")
		}
		files, lines, err := changeOf(ctx, repo, base, ref)
		if err != nil {
			return Candidate{}, err
		}
		tests, src := splitTests(files)
		switch {
		case len(files) == 0:
			return Candidate{}, errors.New("the reference changes no file against the base")
		case len(src) == 0:
			return Candidate{}, errors.New("the reference changes only test files: there is nothing for a model to write")
		}
		built, err := assemble(ctx, repo, ref, base, task, task, files, lines, tests, src)
		if err != nil {
			return Candidate{}, err
		}
		c.Merge, c.Reference, c.TestFiles, c.TestPatch, c.Files, c.Lines = ref, built.Reference, tests, built.TestPatch, len(files), lines
		names = files
	}
	if c.Kind == "" {
		if names == nil {
			names = []string{"x.go"} // no reference: files say nothing, so the task's words decide
		}
		c.Kind = kindOf(task, names)
	}
	sum := sha256.Sum256([]byte(base + "\x00" + spaceRe.ReplaceAllString(task, " ")))
	c.ID = hex.EncodeToString(sum[:])[:12]
	return c, nil
}

// FromSession makes the Candidate of an omp session: its first user message is the task (task replaces it), the commit
// that was the repo's HEAD when it started the base, and the last commit made while it ran the reference, the owner's
// own fix. base and reference, when not empty, replace those. repo is the repo the session ran in.
func FromSession(ctx context.Context, repo Repo, s Session, base, reference, task, kind string, check bool) (Candidate, error) {
	if task = strings.TrimSpace(task); task == "" {
		task = s.Task
	}
	if task == "" {
		return Candidate{}, fmt.Errorf("session %s has no user message: give the task with --task", s.ID)
	}
	at := func(t time.Time) (string, error) {
		out, err := runGit(ctx, repo.Path, "rev-list", "-n", "1", "--first-parent", "--before="+t.Format(time.RFC3339), "HEAD")
		return strings.TrimSpace(out), err
	}
	var err error
	if base == "" {
		if base, err = at(s.Start); err != nil {
			return Candidate{}, err
		}
		if base == "" {
			return Candidate{}, fmt.Errorf("%s has no commit from before the session started (%s): give --base", repo.Path, s.Start.Local().Format("2006-01-02 15:04"))
		}
	}
	if reference == "" {
		if reference, err = at(s.End); err != nil {
			return Candidate{}, err
		}
		if b, err := commitOf(ctx, repo, base); err == nil && reference == b {
			return Candidate{}, fmt.Errorf("no commit was made in %s while session %s ran (%s to %s): give the fix with --reference",
				repo.Path, s.ID, s.Start.Local().Format("2006-01-02 15:04"), s.End.Local().Format("15:04"))
		}
	}
	return FromScratch(ctx, repo, Scratch{Base: base, Task: task, Reference: reference, Kind: kind, Check: check, Source: SourceSession})
}

// Add verifies the Candidate in a throwaway clone of its repo, as Build does: the build must pass at the base, and an
// Exercise with a check must fail at the base and pass at the reference, else it is judge-graded (Outcome.Note says
// why). A Candidate that does not build at the base comes back as an error. cmds.Test is the check of a Candidate
// with Explicit set.
func Add(ctx context.Context, c Candidate, cmds Commands, timeout time.Duration) (Outcome, error) {
	if timeout == 0 {
		timeout = 10 * time.Minute
	}
	t, err := Clone(ctx, c.Repo.Path, timeout)
	if err != nil {
		return Outcome{}, err
	}
	defer t.Remove()
	out, err := t.Verify(ctx, c, cmds)
	if err != nil {
		return Outcome{}, err
	}
	if out.Drop != "" {
		return out, fmt.Errorf("%w: it %s", ErrDropped, out.Drop)
	}
	return out, nil
}

// Request says which Exercise to add and how to verify it: exactly one of Commit, PR, Session, or Base with Task.
type Request struct {
	Repo      Repo
	Commit    string   // a commit of the repo
	PR        int      // a merged pull request of the repo, found with gh
	Session   *Session // an omp session; Base and Reference then replace what it implies
	Base      string   // a task written by hand starts here
	Reference string   // the commit that does the task: for Base, or to replace the session's fix
	Task      string   // the instructions: required with Base, replaces the message or session's otherwise
	Kind      string   // replaces the guessed kind
	Check     string   // the check command; {files} stands for the reference's test files
	Build     string   // must pass at the base; default go build ./... in a Go module
	Setup     string   // run in each clone before an Attempt and its check, and after each checkout of the verification
}

// Commands are the build and check of the Request.
func (r Request) Commands() Commands { return Commands{Build: r.Build, Test: r.Check, Setup: r.Setup} }

// Candidate makes the Candidate the Request names, with no check of the history filters.
func (r Request) Candidate(ctx context.Context) (Candidate, error) {
	entries := 0
	for _, on := range []bool{r.Commit != "", r.PR != 0, r.Session != nil, r.Session == nil && r.Base != ""} {
		if on {
			entries++
		}
	}
	if entries != 1 {
		return Candidate{}, errors.New("name one of a commit, a pull request, an omp session, or a base commit with a task")
	}
	if r.Kind != "" && !ValidKind(r.Kind) {
		return Candidate{}, fmt.Errorf("kind %q: use fix, feature, refactor or docs", r.Kind)
	}
	if (r.Commit != "" || r.PR != 0) && (r.Base != "" || r.Reference != "") {
		return Candidate{}, errors.New("a base and a reference go with a task written by hand or a session, not with a commit or pull request")
	}
	var c Candidate
	var err error
	switch {
	case r.Commit != "":
		c, err = FromCommit(ctx, r.Repo, r.Commit, r.Task)
	case r.PR != 0:
		c, err = FromPR(ctx, r.Repo, r.PR, r.Task)
	case r.Session != nil:
		c, err = FromSession(ctx, r.Repo, *r.Session, r.Base, r.Reference, r.Task, r.Kind, r.Check != "")
	default:
		c, err = FromScratch(ctx, r.Repo, Scratch{Base: r.Base, Task: r.Task, Reference: r.Reference, Kind: r.Kind, Check: r.Check != ""})
	}
	if err != nil {
		return Candidate{}, err
	}
	if r.Kind != "" {
		c.Kind = r.Kind
	}
	c.Explicit = r.Check != ""
	return c, nil
}

// Verified lists, in words, what Add checked of the Exercise: that it builds at the base and, for a test-graded one,
// that its check fails there and passes at the reference.
func (o Outcome) Verified() []string {
	var v []string
	if o.Built != "" {
		v = append(v, "builds at the base: "+o.Built)
	}
	if o.Exercise.Graded == GradedTests && o.Exercise.Check != nil {
		v = append(v, "its check fails at the base and passes at the reference: "+o.Exercise.Check.Command)
	}
	return v
}

// Added is what adding an Exercise did, as `vesta exam add --json` and POST /exams/exercises tell it.
type Added struct {
	Exam      string   `json:"exam"`
	Version   int      `json:"version"`
	Hash      string   `json:"hash"`
	Exercises int      `json:"exercises"` // in the Exam now
	ID        string   `json:"id"`
	Kind      string   `json:"kind"`
	Source    string   `json:"source"`
	Graded    string   `json:"graded"`
	Verified  []string `json:"verified"`       // what was checked, in words
	Note      string   `json:"note,omitempty"` // why a judge grades it, when no check could be verified
	Unchanged bool     `json:"unchanged,omitempty"`
	Commit    string   `json:"commit,omitempty"`
}

// NewAdded describes the Exercise of o saved in e; changed is Append's.
func NewAdded(e Exam, changed bool, o Outcome) Added {
	a := Added{Exam: e.Name, Version: e.Version, Hash: e.Hash, Exercises: len(e.Exercises), ID: o.Exercise.ID,
		Kind: o.Exercise.Kind, Source: o.Exercise.Source, Graded: o.Exercise.Graded, Verified: o.Verified(),
		Note: o.Note, Unchanged: !changed}
	if a.Verified == nil {
		a.Verified = []string{}
	}
	return a
}
