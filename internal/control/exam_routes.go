package control

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"path/filepath"
	"strings"
	"time"

	"github.com/vestahq/vesta/internal/exam"
	"github.com/vestahq/vesta/internal/httpjson"
)

// ExamsReply is the GET /exams body: the Exams of the Cookbook with their Exercises, and the Exams that could not be
// read (an Exercise file edited after the freeze).
type ExamsReply struct {
	Exams  []ExamView `json:"exams"`
	Errors []string   `json:"errors"`
}

// ExamView is one Exam: a frozen version of a set of Exercises.
type ExamView struct {
	Name      string         `json:"name"`
	Version   int            `json:"version"`
	Hash      string         `json:"hash"`
	Built     time.Time      `json:"built"`
	Exercises []ExerciseView `json:"exercises"`
}

// ExerciseView is one Exercise as the Exam page lists it.
type ExerciseView struct {
	ID      string `json:"id"`
	Repo    string `json:"repo"` // the repo's name
	Path    string `json:"path"` // where it is on this Host
	Kind    string `json:"kind"`
	Graded  string `json:"graded"`
	Source  string `json:"source"` // "" for one mined by `vesta exam build`
	Heldout bool   `json:"heldout"`
	Title   string `json:"title"` // the first line of the instructions
	Files   int    `json:"files"`
	Lines   int    `json:"lines"`
}

// addExerciseRequest is the POST /exams/exercises body: the entry points of `vesta exam add` that need no omp session of
// this Host (a commit, a merged pull request, or a task written by hand at a base commit).
type addExerciseRequest struct {
	Exam      string `json:"exam"`
	Repo      string `json:"repo"` // an absolute path on this Host
	Commit    string `json:"commit"`
	PR        int    `json:"pr"`
	Base      string `json:"base"`
	Reference string `json:"reference"`
	Task      string `json:"task"`
	Kind      string `json:"kind"`
	Check     string `json:"check"` // a shell command, run on this Host in a copy of the repo
	Build     string `json:"build"` // a shell command, run on this Host in a copy of the repo
	Setup     string `json:"setup"` // a shell command, run on this Host in each clone before an Attempt and its check
	Timeout   int    `json:"timeout"`
}

// examRoutes registers GET /exams, POST /exams/exercises and POST /exams/reports (saving an Exam report), the Exam page's reads and its "Add exercise" action: the
// same Exercises `vesta exam add` makes, verified the same way, written to the Cookbook as the Exam's next version. They
// answer 503 on a Host that does not write its Cookbook.
func examRoutes(mux *http.ServeMux, d Deps) {
	ready := func(w http.ResponseWriter) bool {
		if d.Drafts == nil {
			writeError(w, http.StatusServiceUnavailable, errors.New("this Host does not write its Cookbook"))
			return false
		}
		return true
	}
	mux.HandleFunc("GET /exams", func(w http.ResponseWriter, r *http.Request) {
		if !ready(w) {
			return
		}
		httpjson.Write(w, http.StatusOK, examsReply(d.Drafts.Dir))
	})
	mux.HandleFunc("POST /exams/exercises", func(w http.ResponseWriter, r *http.Request) {
		if !ready(w) {
			return
		}
		var req addExerciseRequest
		if !decode(w, r, &req) {
			return
		}
		added, status, err := addExercise(r.Context(), d.Drafts.Dir, req)
		if err != nil {
			writeError(w, status, err)
			return
		}
		httpjson.Write(w, http.StatusOK, added)
	})
	mux.HandleFunc("POST /exams/reports", func(w http.ResponseWriter, r *http.Request) {
		if !ready(w) {
			return
		}
		var rep exam.Report
		if !decode(w, r, &rep) {
			return
		}
		reply, status, err := saveReport(r.Context(), d, rep)
		if err != nil {
			writeError(w, status, err)
			return
		}
		httpjson.Write(w, http.StatusOK, reply)
	})
}

// saveReport commits rep to the Cookbook. The status is the HTTP status of its error.
func saveReport(ctx context.Context, d Deps, rep exam.Report) (saveReportReply, int, error) {
	file, err := rep.File()
	if err != nil {
		return saveReportReply{}, http.StatusBadRequest, err
	}
	e, err := exam.Load(exam.Path(d.Drafts.Dir, rep.Exam))
	if err != nil {
		return saveReportReply{}, http.StatusNotFound, fmt.Errorf("no readable Exam %q in the Cookbook: %w", rep.Exam, err)
	}
	if e.Hash != rep.Hash {
		return saveReportReply{}, http.StatusConflict, fmt.Errorf("the report is of Exam %s at %.12s, the Cookbook's is %.12s: it would be stale", rep.Exam, rep.Hash, e.Hash)
	}
	msg := fmt.Sprintf("Exam report %s %s %s: %s", rep.Exam, rep.Role, rep.Candidate, reportSummary(rep))
	commit, pushErr, err := d.Drafts.Commit(ctx, rep.Path(), file, msg)
	if err != nil {
		return saveReportReply{}, http.StatusInternalServerError, err
	}
	return saveReportReply{Commit: commit, PushError: errText(pushErr)}, http.StatusOK, nil
}

// reportSummary is the completion rate of each mode of rep, for a commit message.
func reportSummary(rep exam.Report) string {
	var parts []string
	for _, m := range rep.Modes {
		parts = append(parts, fmt.Sprintf("%s %.0f %%", m.Mode, m.CompletionRate*100))
	}
	if len(parts) == 0 {
		return "the Probe failed, no Exercise ran"
	}
	return "completion " + strings.Join(parts, ", ")
}

func examsReply(cookbook string) ExamsReply {
	reply := ExamsReply{Exams: []ExamView{}, Errors: []string{}}
	paths, _ := filepath.Glob(filepath.Join(cookbook, "vesta", "exams", "*", "exam.json"))
	for _, p := range paths {
		dir := filepath.Dir(p)
		e, err := exam.Load(dir)
		if err != nil {
			reply.Errors = append(reply.Errors, err.Error())
			continue
		}
		v := ExamView{Name: e.Name, Version: e.Version, Hash: e.Hash, Built: e.Built, Exercises: []ExerciseView{}}
		for _, en := range e.Exercises {
			x, err := exam.LoadExercise(dir, en.ID)
			if err != nil {
				reply.Errors = append(reply.Errors, fmt.Sprintf("exam %s: %v", e.Name, err))
				continue
			}
			title, _, _ := strings.Cut(x.Instructions, "\n")
			v.Exercises = append(v.Exercises, ExerciseView{ID: en.ID, Repo: en.Repo, Path: x.Repo.Path, Kind: en.Kind, Graded: en.Graded, Source: en.Source,
				Heldout: en.Heldout, Title: title, Files: x.Files, Lines: x.Lines})
		}
		reply.Exams = append(reply.Exams, v)
	}
	return reply
}

// addExercise verifies and adds the Exercise req asks for. The status is the HTTP status of its error.
func addExercise(ctx context.Context, cookbook string, req addExerciseRequest) (exam.Added, int, error) {
	bad := func(err error) (exam.Added, int, error) { return exam.Added{}, http.StatusBadRequest, err }
	switch {
	case !exam.ValidName(req.Exam):
		return bad(fmt.Errorf("exam %q: use lowercase letters, digits, - _ and . for an Exam's name", req.Exam))
	case !filepath.IsAbs(req.Repo):
		return bad(errors.New("repo must be the absolute path of a git repository on this Host"))
	case req.PR < 0 || req.Timeout < 0 || req.Timeout > 3600:
		return bad(errors.New("timeout is a number of seconds up to 3600 and pr a pull request number"))
	}
	repo, err := exam.RepoAt(req.Repo)
	if err != nil {
		return bad(err)
	}
	r := exam.Request{Repo: repo, Commit: strings.TrimSpace(req.Commit), PR: req.PR, Base: strings.TrimSpace(req.Base),
		Reference: strings.TrimSpace(req.Reference), Task: req.Task, Kind: req.Kind, Check: strings.TrimSpace(req.Check),
		Build: strings.TrimSpace(req.Build), Setup: strings.TrimSpace(req.Setup)}
	c, err := r.Candidate(ctx)
	if err != nil {
		return bad(err)
	}
	timeout := time.Duration(req.Timeout) * time.Second
	res, err := exam.Add(ctx, c, r.Commands(), timeout)
	if err != nil {
		if errors.Is(err, exam.ErrDropped) {
			return exam.Added{}, http.StatusUnprocessableEntity, err
		}
		return exam.Added{}, http.StatusInternalServerError, err
	}
	dir := exam.Path(cookbook, req.Exam)
	e, changed, err := exam.Append(dir, req.Exam, res.Exercise, time.Now())
	if err != nil {
		if errors.Is(err, exam.ErrExists) {
			return exam.Added{}, http.StatusConflict, err
		}
		return exam.Added{}, http.StatusInternalServerError, err
	}
	added := exam.NewAdded(e, changed, res)
	if changed {
		added.Commit = exam.CommitDir(ctx, cookbook, dir, fmt.Sprintf("Exam %s v%d: add Exercise %s", e.Name, e.Version, res.Exercise.ID))
	}
	return added, http.StatusOK, nil
}

// saveReportReply is the POST /exams/reports body in reply.
type saveReportReply struct {
	Commit    string `json:"commit"`     // "" when the Cookbook already held this report
	PushError string `json:"push_error"` // "" when the push worked
}
