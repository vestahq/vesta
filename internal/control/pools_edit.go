package control

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"

	"github.com/vestahq/vesta/internal/cookbook"
	"github.com/vestahq/vesta/internal/httpjson"
)

// poolsFile is the file POST /pools/edit and POST /pools/order write, relative to the Cookbook.
const poolsFile = "vesta/pools.json"

// poolsFileMu serializes the edits of pools.json: each reads the file, splices one entry and commits the result, so
// two at once would lose the first one's change.
var poolsFileMu sync.Mutex

// editRequest is the POST /pools/edit body: the whole of one Pool as it is to be written, and the version of its
// entry the edit started from.
type editRequest struct {
	Pool string `json:"pool"`
	// Base is the hash of the Pool's entry the editor loaded (cookbook.PoolBase); required.
	Base string `json:"base"`
	// Dry checks the change and returns its diff and problems, and writes nothing.
	Dry bool `json:"dry"`
	// IncludeLocalChanges lets the commit take the uncommitted changes the file already has.
	IncludeLocalChanges bool                  `json:"include_local_changes"`
	Members             []cookbook.PoolMember `json:"members"`
	Strategies          []string              `json:"strategies"`
	MinVerdicts         int                   `json:"min_verdicts"`
	Unknown             string                `json:"unknown"`
	Reserve             bool                  `json:"reserve"`
}

// EditReply is the answer of POST /pools/edit and POST /pools/order. Commit is "" when the file already held the
// change or for a dry run; Base is the hash of the Pool's entry as the file holds it after the call; Diff is the
// change to the file; Problems are the ones the change adds to what `vesta cookbook check` already reported.
type EditReply struct {
	Commit    string   `json:"commit"`
	PushError string   `json:"push_error"`
	Problems  []string `json:"problems"`
	Diff      string   `json:"diff"`
	Base      string   `json:"base"`
	// ReloadError is why this Host could not load the committed Cookbook at once; its watcher tries again.
	ReloadError string `json:"reload_error,omitempty"`
}

// editFailure is a refusal with its HTTP status and body.
type editFailure struct {
	status int
	body   any
}

func (e *editFailure) Error() string { return fmt.Sprint(e.body) }

func failf(status int, format string, a ...any) *editFailure {
	return &editFailure{status, map[string]string{"error": fmt.Sprintf(format, a...)}}
}

// poolEdit is one change to a Pool in this Host's Cookbook's vesta/pools.json.
type poolEdit struct {
	Name string
	// Base is the hash of the entry the change started from; "" does not check it.
	Base         string
	IncludeLocal bool
	Dry          bool
	// Make returns the Pool to write and the commit message, given the entry the file holds now.
	Make func(cur cookbook.Pool) (cookbook.Pool, string, *editFailure)
}

// editPool is the one way a Pool is written. It refuses uncommitted changes in the file unless e.IncludeLocal (409
// local_changes), an entry that is not the one e.Base hashes (409 stale; the other Pools' entries may have changed),
// and a Pool the file lacks (404). It splices the new entry into the file's bytes, runs the Catalog's check with
// the new file and refuses a change that adds a problem (400), and then commits that one file, pushes it and has this
// Host load it. A Dry change stops after the check.
func editPool(ctx context.Context, d Deps, e poolEdit) (EditReply, *editFailure) {
	poolsFileMu.Lock()
	defer poolsFileMu.Unlock()

	raw, err := os.ReadFile(filepath.Join(d.Host.Cookbook, filepath.FromSlash(poolsFile)))
	if err != nil {
		return EditReply{}, failf(http.StatusNotFound, "this Host's Cookbook has no %s: %v", poolsFile, err)
	}
	pools, err := cookbook.ParsePools(raw)
	if err != nil {
		return EditReply{}, failf(http.StatusInternalServerError, "%s: %v", poolsFile, err)
	}
	cur, ok := pools[e.Name]
	if !ok {
		return EditReply{}, failf(http.StatusNotFound, "this Host's Cookbook's pools.json has no Pool %q", e.Name)
	}
	dirty, localDiff, err := d.Drafts.Uncommitted(ctx, poolsFile)
	if err != nil {
		return EditReply{}, failf(http.StatusInternalServerError, "%v", err)
	}
	if dirty && !e.IncludeLocal {
		return EditReply{}, &editFailure{http.StatusConflict, map[string]any{
			"error": poolsFile + " has changes that are not committed; include them in this commit, or commit or discard them first",
			"code":  "local_changes", "now": map[string]string{"diff": localDiff}}}
	}
	have, err := cookbook.PoolBase(raw, e.Name)
	if err != nil {
		return EditReply{}, failf(http.StatusInternalServerError, "%s: %v", poolsFile, err)
	}
	if e.Base != "" && e.Base != have {
		return EditReply{}, &editFailure{http.StatusConflict, map[string]any{
			"error": fmt.Sprintf("Pool %s changed since it was loaded; reload it and redo the change", e.Name),
			"code":  "stale", "now": map[string]any{"base": have, "pool": cur}}}
	}
	next, msg, fail := e.Make(cur)
	if fail != nil {
		return EditReply{}, fail
	}
	out, err := cookbook.SplicePool(raw, e.Name, next)
	if err != nil {
		return EditReply{}, failf(http.StatusInternalServerError, "%s: %v", poolsFile, err)
	}
	after, err := cookbook.ParsePools(out)
	if err != nil {
		return EditReply{}, failf(http.StatusInternalServerError, "the change does not write a readable %s: %v", poolsFile, err)
	}
	reply := EditReply{Problems: newProblems(d.Catalog.Current(), pools, after), Diff: unifiedDiff(poolsFile, raw, out), Base: have}
	if e.Dry {
		return reply, nil
	}
	if len(reply.Problems) > 0 {
		return EditReply{}, &editFailure{http.StatusBadRequest, map[string]any{
			"error": "the change fails vesta cookbook check", "problems": reply.Problems}}
	}
	commit, pushErr, err := d.Drafts.Commit(ctx, poolsFile, out, msg)
	if err != nil {
		return EditReply{}, failf(http.StatusInternalServerError, "%v", err)
	}
	reply.Commit, reply.PushError = commit, errText(pushErr)
	if reply.Base, err = cookbook.PoolBase(out, e.Name); err != nil {
		return EditReply{}, failf(http.StatusInternalServerError, "%s: %v", poolsFile, err)
	}
	if d.Reload != nil {
		reply.ReloadError = errText(d.Reload())
	}
	return reply, nil
}

// newProblems are the problems Check finds in the Catalog with the Pools of after and did not find with the Pools of
// before, each message counted: a problem the Cookbook already had does not block the edit that does not touch it.
func newProblems(cat *cookbook.Catalog, before, after map[string]cookbook.Pool) []string {
	known := map[string]int{}
	c := *cat
	c.Pools = before
	for _, err := range c.Check() {
		known[err.Error()]++
	}
	c.Pools = after
	problems := []string{}
	for _, err := range c.Check() {
		if known[err.Error()] > 0 {
			known[err.Error()]--
			continue
		}
		problems = append(problems, err.Error())
	}
	return problems
}

// unifiedDiff is the change from before to after in unified form with three lines of context. The two differ in one
// run of lines, which is all a splice changes, so it takes the lines they share at both ends and shows the rest. It
// is "" for equal files.
func unifiedDiff(path string, before, after []byte) string {
	a, b := splitLines(before), splitLines(after)
	pre := 0
	for pre < len(a) && pre < len(b) && a[pre] == b[pre] {
		pre++
	}
	suf := 0
	for suf < len(a)-pre && suf < len(b)-pre && a[len(a)-1-suf] == b[len(b)-1-suf] {
		suf++
	}
	if pre == len(a) && pre == len(b) {
		return ""
	}
	const ctxLines = 3
	from := max(pre-ctxLines, 0)
	aEnd, bEnd := len(a)-suf, len(b)-suf
	aTo, bTo := min(aEnd+ctxLines, len(a)), min(bEnd+ctxLines, len(b))
	var sb strings.Builder
	fmt.Fprintf(&sb, "--- a/%s\n+++ b/%s\n@@ -%s +%s @@\n", path, path, hunkRange(from, aTo), hunkRange(from, bTo))
	for _, l := range a[from:pre] {
		sb.WriteString(" " + l + "\n")
	}
	for _, l := range a[pre:aEnd] {
		sb.WriteString("-" + l + "\n")
	}
	for _, l := range b[pre:bEnd] {
		sb.WriteString("+" + l + "\n")
	}
	for _, l := range a[aEnd:aTo] {
		sb.WriteString(" " + l + "\n")
	}
	return sb.String()
}

// hunkRange is a unified hunk's "start,count" for the lines from..to (0-based, to exclusive).
func hunkRange(from, to int) string {
	if to-from == 1 {
		return strconv.Itoa(from + 1)
	}
	if to == from {
		return strconv.Itoa(from) + ",0"
	}
	return fmt.Sprintf("%d,%d", from+1, to-from)
}

func splitLines(b []byte) []string {
	lines := strings.Split(string(b), "\n")
	if lines[len(lines)-1] == "" {
		lines = lines[:len(lines)-1]
	}
	return lines
}

// poolsEditRoute is POST /pools/edit: it replaces one Pool's members, Strategies, min_verdicts, unknown and reserve
// in this Host's Cookbook's vesta/pools.json (editPool has the rules) and replies with an EditReply. A Host that does
// not write its Cookbook answers 503.
func poolsEditRoute(d Deps) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if d.Drafts == nil {
			writeError(w, http.StatusServiceUnavailable, errors.New("this Host does not write its Cookbook"))
			return
		}
		var req editRequest
		if !decode(w, r, &req) {
			return
		}
		if req.Pool == "" {
			writeError(w, http.StatusBadRequest, errors.New("pool is required"))
			return
		}
		if req.Base == "" {
			writeError(w, http.StatusBadRequest, errors.New("base is required: the hash of the Pool's entry the edit started from"))
			return
		}
		next := cookbook.Pool{Members: req.Members, Strategies: req.Strategies, MinVerdicts: req.MinVerdicts, Unknown: req.Unknown, Reserve: req.Reserve}
		reply, fail := editPool(r.Context(), d, poolEdit{Name: req.Pool, Base: req.Base, IncludeLocal: req.IncludeLocalChanges, Dry: req.Dry,
			Make: func(cookbook.Pool) (cookbook.Pool, string, *editFailure) {
				return next, editMessage(req.Pool, next), nil
			}})
		if fail != nil {
			httpjson.Write(w, fail.status, fail.body)
			return
		}
		httpjson.Write(w, http.StatusOK, reply)
	}
}

// editMessage is the commit message of a Pool edit: the members, then what else the Pool sets.
func editMessage(name string, p cookbook.Pool) string {
	members := make([]string, len(p.Members))
	for i, m := range p.Members {
		members[i] = m.String()
	}
	msg := "Pool " + name + ": members " + strings.Join(members, ", ")
	if len(p.Strategies) > 0 {
		msg += "; strategies " + strings.Join(p.Strategies, ", ")
	}
	if p.MinVerdicts > 0 {
		msg += "; min_verdicts " + strconv.Itoa(p.MinVerdicts)
	}
	if p.Unknown != "" {
		msg += "; unknown " + p.Unknown
	}
	if p.Reserve {
		msg += "; reserve"
	}
	return msg
}

// reordered returns p with its members in the order of names, which must be the members' own names, once each.
func reordered(name string, p cookbook.Pool, names []string) (cookbook.Pool, *editFailure) {
	byName := map[string]cookbook.PoolMember{}
	for _, m := range p.Members {
		byName[m.String()] = m
	}
	if len(names) != len(p.Members) {
		return p, failf(http.StatusBadRequest, "members must be the %d members of %s, once each", len(p.Members), name)
	}
	ordered := make([]cookbook.PoolMember, 0, len(names))
	for _, n := range names {
		m, ok := byName[n]
		if !ok {
			return p, failf(http.StatusBadRequest, "%q is no member of %s, or is listed twice", n, name)
		}
		delete(byName, n)
		ordered = append(ordered, m)
	}
	p.Members = slices.Clone(ordered)
	return p, nil
}
