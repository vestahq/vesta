package exam

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"time"

	"github.com/vestahq/vesta/internal/atomicfile"
	"github.com/vestahq/vesta/internal/strictjson"
)

// Kinds an Exercise is filed under, so the stratified set keeps a spread.
const (
	KindFix      = "fix"
	KindFeature  = "feature"
	KindRefactor = "refactor"
	KindDocs     = "docs"
)

// Grading says how an Attempt at an Exercise is graded.
const (
	GradedTests = "tests" // the check runs in the Attempt's tree
	GradedJudge = "judge" // a model of another family compares the Attempt's diff with the reference
)

// Sources of an Exercise others than mining merged history (which leaves Source empty).
const (
	SourceCommit  = "commit"  // one commit named by the owner
	SourcePR      = "pr"      // one merged pull request named by the owner
	SourceScratch = "scratch" // a task the owner wrote, at a base commit
	SourceSession = "session" // an omp session's task, its start commit and the owner's own fix
)

// Repo is where an Exercise's code lives.
type Repo struct {
	Name string `json:"name"`
	Path string `json:"path"`
	URL  string `json:"url,omitempty"`
}

// Check is the runnable grade of an Exercise: Command run (with sh -c) at the root of a tree that has TestPatch applied.
// It fails at the Exercise's parent and passes at its merge; Build verified that.
type Check struct {
	Command   string   `json:"command"`
	Files     []string `json:"files"`
	TestPatch string   `json:"test_patch"`
}

// Exercise is one task of an Exam.
type Exercise struct {
	ID           string `json:"id"`
	Repo         Repo   `json:"repo"`
	Parent       string `json:"parent"`
	Merge        string `json:"merge"`
	Kind         string `json:"kind"`
	Instructions string `json:"instructions"`
	// Reference is the merged diff without the test files. A candidate never sees it.
	Reference string `json:"reference"`
	Files     int    `json:"files"`
	Lines     int    `json:"lines"`
	Graded    string `json:"graded"`
	Check     *Check `json:"check,omitempty"`
	// Setup is a shell command run in a fresh clone of the Parent before an Attempt and before its check: what the tree
	// needs and git does not hold, such as installed dependencies. Empty: nothing.
	Setup string `json:"setup,omitempty"`
	// Source is how the Exercise was made: empty when mined by build, else one of the Source constants.
	Source string `json:"source,omitempty"`
	// Heldout marks the half kept out of any prompt tuning.
	Heldout bool `json:"heldout"`
}

// Entry is an Exercise in an Exam's index.
type Entry struct {
	ID      string `json:"id"`
	Repo    string `json:"repo"`
	Kind    string `json:"kind"`
	Graded  string `json:"graded"`
	Heldout bool   `json:"heldout"`
	Source  string `json:"source,omitempty"`
}

// Exam is the index of a frozen set of Exercises. Hash covers every Exercise file, so reports are only comparable
// within one Hash.
type Exam struct {
	Name      string    `json:"name"`
	Version   int       `json:"version"`
	Hash      string    `json:"hash"`
	Built     time.Time `json:"built"`
	Exercises []Entry   `json:"exercises"`
}

// ErrFrozen is Save's refusal to replace an Exam that holds other Exercises.
var ErrFrozen = errors.New("the Exam is frozen with other Exercises")

// Path is the directory of Exam name in the Cookbook at cookbookDir.
func Path(cookbookDir, name string) string {
	return filepath.Join(cookbookDir, "vesta", "exams", name)
}

// ValidName reports whether name can be an Exam's directory name.
func ValidName(name string) bool {
	if name == "" || len(name) > 64 {
		return false
	}
	for _, r := range name {
		if !(r >= 'a' && r <= 'z' || r >= '0' && r <= '9' || r == '-' || r == '_' || r == '.') || name[0] == '.' {
			return false
		}
	}
	return true
}

func hashOf(files map[string][]byte) string {
	ids := make([]string, 0, len(files))
	for id := range files {
		ids = append(ids, id)
	}
	slices.Sort(ids)
	h := sha256.New()
	for _, id := range ids {
		fmt.Fprintf(h, "%s %d\n", id, len(files[id]))
		h.Write(files[id])
	}
	return hex.EncodeToString(h.Sum(nil))
}

// Save writes the Exercises as Exam name under dir (the result of Path). An Exam already there with the same Hash is
// left as is (changed false); one with another Hash is refused with ErrFrozen unless replace, which makes the next
// Version.
func Save(dir, name string, exs []Exercise, built time.Time, replace bool) (e Exam, changed bool, err error) {
	files := map[string][]byte{}
	for _, x := range exs {
		b, err := marshal(x)
		if err != nil {
			return Exam{}, false, err
		}
		files[x.ID] = b
	}
	e = Exam{Name: name, Version: 1, Hash: hashOf(files), Built: built.UTC()}
	if old, err := Load(dir); err == nil {
		if old.Hash == e.Hash {
			return old, false, nil
		}
		if !replace {
			return old, false, fmt.Errorf("%w (version %d, %d Exercises): pass --replace to build version %d",
				ErrFrozen, old.Version, len(old.Exercises), old.Version+1)
		}
		e.Version = old.Version + 1
		if err := os.RemoveAll(filepath.Join(dir, "exercises")); err != nil {
			return Exam{}, false, err
		}
	} else if !errors.Is(err, os.ErrNotExist) {
		return Exam{}, false, err
	}
	for _, x := range exs {
		e.Exercises = append(e.Exercises, entryOf(x))
	}
	slices.SortFunc(e.Exercises, func(a, b Entry) int { return cmpStr(a.ID, b.ID) })
	if err := os.MkdirAll(filepath.Join(dir, "exercises"), 0o755); err != nil {
		return Exam{}, false, err
	}
	for id, b := range files {
		if err := atomicfile.Write(filepath.Join(dir, "exercises", id+".json"), b, 0o644); err != nil {
			return Exam{}, false, err
		}
	}
	b, err := marshal(e)
	if err != nil {
		return Exam{}, false, err
	}
	return e, true, atomicfile.Write(filepath.Join(dir, "exam.json"), b, 0o644)
}

func cmpStr(a, b string) int {
	switch {
	case a < b:
		return -1
	case a > b:
		return 1
	}
	return 0
}

// Load reads the index of the Exam at dir and checks that its Exercise files still hash to it.
func Load(dir string) (Exam, error) {
	b, err := os.ReadFile(filepath.Join(dir, "exam.json"))
	if err != nil {
		return Exam{}, err
	}
	var e Exam
	if err := strictjson.Decode(b, &e); err != nil {
		return Exam{}, fmt.Errorf("%s: %w", filepath.Join(dir, "exam.json"), err)
	}
	files := map[string][]byte{}
	for _, en := range e.Exercises {
		fb, err := os.ReadFile(filepath.Join(dir, "exercises", en.ID+".json"))
		if err != nil {
			return Exam{}, fmt.Errorf("exam %s: %w", e.Name, err)
		}
		files[en.ID] = fb
	}
	if got := hashOf(files); got != e.Hash {
		return Exam{}, fmt.Errorf("exam %s: its Exercises hash to %.12s, not the frozen %.12s: rebuild it with --replace", e.Name, got, e.Hash)
	}
	return e, nil
}

// LoadExercise reads one Exercise of the Exam at dir.
func LoadExercise(dir, id string) (Exercise, error) {
	b, err := os.ReadFile(filepath.Join(dir, "exercises", id+".json"))
	if err != nil {
		return Exercise{}, err
	}
	var x Exercise
	return x, strictjson.Decode(b, &x)
}
