package exam

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func git(t *testing.T, dir string, args ...string) string {
	t.Helper()
	cmd := exec.Command("git", append([]string{"-C", dir, "-c", "user.name=Dev", "-c", "user.email=dev@example.com"}, args...)...)
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("git %v: %v\n%s", args, err, out)
	}
	return strings.TrimSpace(string(out))
}

func write(t *testing.T, dir, name, body string) {
	t.Helper()
	p := filepath.Join(dir, name)
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
}

func commit(t *testing.T, dir, msg string) {
	t.Helper()
	git(t, dir, "add", "-A")
	git(t, dir, "commit", "-q", "-m", msg)
}

const goal = "Fix the greeting so it says hello to the whole team and not only the first user.\n\nSee https://github.com/o/r/pull/12 and https://example.com/doc. Thanks @bob.\n\nCo-authored-by: A <a@b.c>"

// repo has: a fix with a test (verifiable), a fix whose test passes at the parent, a lockfile bump, a too-short
// message, a revert, a docs change and a format-only change.
func fixtureRepo(t *testing.T) string {
	t.Helper()
	GHBinary = ""
	dir := t.TempDir()
	git(t, dir, "init", "-q", "-b", "main")
	write(t, dir, "src.txt", "broken\n")
	write(t, dir, "other.txt", "a\n")
	write(t, dir, "README.md", "readme\n")
	commit(t, dir, "initial import of everything that exists in this fixture repository")

	write(t, dir, "src.txt", "fixed\n")
	write(t, dir, "x_test.go", "package x\n")
	commit(t, dir, "Fix greeting (#12)\n\n"+goal)

	write(t, dir, "other.txt", "b\n")
	write(t, dir, "y_test.go", "package x\n")
	commit(t, dir, "Change other so that it holds the letter b instead of the letter a before")

	write(t, dir, "package-lock.json", "{}\n")
	write(t, dir, "src.txt", "fixed again\n")
	commit(t, dir, "Update the dependencies and also touch the source, a long enough message to count")

	write(t, dir, "other.txt", "c\n")
	commit(t, dir, "tiny")

	write(t, dir, "README.md", "readme, longer\n")
	commit(t, dir, "docs: describe in the README what this fixture repository is for, in detail")

	write(t, dir, "other.txt", "c\n\n\n")
	commit(t, dir, "Reformat other.txt only, whitespace changes only, nothing semantic at all here")
	return dir
}

func TestMineFiltersAndStrips(t *testing.T) {
	dir := fixtureRepo(t)
	cands, rej, err := Mine(context.Background(), Repo{Name: "fx", Path: dir}, time.Time{})
	if err != nil {
		t.Fatal(err)
	}
	var got []string
	for _, c := range cands {
		got = append(got, c.Kind+":"+strings.Fields(c.Instructions)[0])
	}
	if want := "docs:docs:,feature:Change,fix:Fix"; strings.Join(sortStrings(got), ",") != want {
		t.Errorf("candidates %v, want %s (rejected %v)", got, want, rej)
	}
	for _, why := range []string{"lockfile", "no stated goal", "format only", "root commit"} {
		if rej[why] != 1 {
			t.Errorf("rejected %v: want one %q", rej, why)
		}
	}
	var fix Candidate
	for _, c := range cands {
		if c.Kind == KindFix {
			fix = c
		}
	}
	for _, bad := range []string{"pull/12", "@bob", "Co-authored-by", "(#12)"} {
		if strings.Contains(fix.Instructions, bad) {
			t.Errorf("instructions keep %q:\n%s", bad, fix.Instructions)
		}
	}
	if !strings.Contains(fix.Instructions, "https://example.com/doc") || !strings.HasPrefix(fix.Instructions, "Fix greeting\n") {
		t.Errorf("instructions %q", fix.Instructions)
	}
	if strings.Contains(fix.Reference, "x_test.go") || !strings.Contains(fix.Reference, "src.txt") {
		t.Errorf("reference must hold the source diff only:\n%s", fix.Reference)
	}
	if len(fix.TestFiles) != 1 || fix.TestPatch == "" {
		t.Errorf("test files %v", fix.TestFiles)
	}
}

func sortStrings(s []string) []string {
	for i := range s {
		for j := i + 1; j < len(s); j++ {
			if s[j] < s[i] {
				s[i], s[j] = s[j], s[i]
			}
		}
	}
	return s
}

func TestBuildVerifiesFailAtParentPassAtMerge(t *testing.T) {
	dir := fixtureRepo(t)
	res, err := Build(context.Background(), Options{
		Repos: []Repo{{Name: "fx", Path: dir}}, N: 10,
		Commands: map[string]Commands{"fx": {Test: "grep -q fixed src.txt"}},
	})
	if err != nil {
		t.Fatal(err)
	}
	graded := map[string]string{}
	for _, x := range res.Exercises {
		graded[strings.Fields(x.Instructions)[0]] = x.Graded
	}
	// the fix's check fails at the parent (broken) and passes at the merge; "Change" has tests, but its check
	// ("grep fixed") passes at its parent already, so it falls back to the judge; docs has no tests.
	if graded["Fix"] != GradedTests || graded["Change"] != GradedJudge || graded["docs:"] != GradedJudge || len(graded) != 3 {
		t.Errorf("graded %v, unverified %v", graded, res.Unverified)
	}
	for _, x := range res.Exercises {
		if x.Graded == GradedTests && (x.Check == nil || x.Check.Command != "grep -q fixed src.txt") {
			t.Errorf("check %+v", x.Check)
		}
	}
	held := 0
	for _, x := range res.Exercises {
		if x.Heldout {
			held++
		}
	}
	if held != 1 {
		t.Errorf("%d held out of %d", held, len(res.Exercises))
	}
}

func TestBuildDropsAParentThatDoesNotBuild(t *testing.T) {
	dir := fixtureRepo(t)
	res, err := Build(context.Background(), Options{Repos: []Repo{{Name: "fx", Path: dir}}, N: 10,
		Commands: map[string]Commands{"fx": {Build: "grep -q broken src.txt || grep -q a other.txt"}}})
	if err != nil {
		t.Fatal(err)
	}
	// "Change" has other.txt == a at its parent, "Fix" has src.txt == broken; docs' parent has neither.
	if len(res.Exercises) != 2 {
		t.Fatalf("%d exercises, unverified %v", len(res.Exercises), res.Unverified)
	}
	res, err = Build(context.Background(), Options{Repos: []Repo{{Name: "fx", Path: dir}}, N: 10,
		Commands: map[string]Commands{"fx": {Build: "false"}}})
	if err != nil || len(res.Exercises) != 0 || res.Unverified["does not build at the parent"] != 3 {
		t.Errorf("%v %v", err, res.Unverified)
	}
}

func TestBuildLeavesNoCloneBehind(t *testing.T) {
	dir := fixtureRepo(t)
	tmp := t.TempDir()
	t.Setenv("TMPDIR", tmp)
	if _, err := Build(context.Background(), Options{Repos: []Repo{{Name: "fx", Path: dir}}, N: 3}); err != nil {
		t.Fatal(err)
	}
	if left, _ := os.ReadDir(tmp); len(left) != 0 {
		t.Errorf("left behind: %v", left)
	}
}

func TestSaveFreezesByHash(t *testing.T) {
	x := Exercise{ID: "aaaaaaaaaaaa", Repo: Repo{Name: "r", Path: "/r"}, Kind: KindFix, Graded: GradedJudge, Instructions: "i"}
	y := x
	y.ID, y.Instructions = "bbbbbbbbbbbb", "j"
	dir := Path(t.TempDir(), "main")
	e1, changed, err := Save(dir, "main", []Exercise{x}, time.Now(), false)
	if err != nil || !changed || e1.Version != 1 {
		t.Fatal(e1, changed, err)
	}
	if _, changed, err := Save(dir, "main", []Exercise{x}, time.Now(), false); err != nil || changed {
		t.Errorf("same set: changed %v, %v", changed, err)
	}
	if _, _, err := Save(dir, "main", []Exercise{y}, time.Now(), false); err == nil || !strings.Contains(err.Error(), "frozen") {
		t.Errorf("another set without replace: %v", err)
	}
	e2, _, err := Save(dir, "main", []Exercise{y}, time.Now(), true)
	if err != nil || e2.Version != 2 || e2.Hash == e1.Hash {
		t.Fatal(e2, err)
	}
	if _, err := os.Stat(filepath.Join(dir, "exercises", x.ID+".json")); !os.IsNotExist(err) {
		t.Error("the old version's Exercise stays")
	}
	// editing an Exercise file breaks the freeze
	p := filepath.Join(dir, "exercises", y.ID+".json")
	b, _ := os.ReadFile(p)
	os.WriteFile(p, []byte(strings.Replace(string(b), `"j"`, `"k"`, 1)), 0o644)
	if _, err := Load(dir); err == nil || !strings.Contains(err.Error(), "frozen") {
		t.Errorf("edited Exercise loads: %v", err)
	}
}

func TestExpandFilesQuotesTheTestFiles(t *testing.T) {
	got := expandFiles("run {files}", []string{"a b_test.go", "it's.test.ts"})
	if want := `run 'a b_test.go' 'it'\''s.test.ts'`; got != want {
		t.Errorf("got %s, want %s", got, want)
	}
}

// A build that sets up what the check needs (node_modules) is rerun at the merge, whose checkout cleans it.
func TestVerifyRerunsTheBuildAtTheMerge(t *testing.T) {
	dir := fixtureRepo(t)
	res, err := Build(context.Background(), Options{Repos: []Repo{{Name: "fx", Path: dir}}, N: 1,
		Commands: map[string]Commands{"fx": {Build: "touch setup.done", Test: "test -f setup.done && grep -q fixed src.txt"}}})
	if err != nil {
		t.Fatal(err)
	}
	if len(res.Exercises) != 1 || res.Exercises[0].Graded != GradedTests {
		t.Errorf("%+v %v", res.Exercises, res.Unverified)
	}
}

// A setup runs at the parent and again at the merge, and is kept in the Exercise for the Attempt and the grader.
func TestVerifyKeepsTheSetup(t *testing.T) {
	dir := fixtureRepo(t)
	res, err := Build(context.Background(), Options{Repos: []Repo{{Name: "fx", Path: dir}}, N: 1,
		Commands: map[string]Commands{"fx": {Setup: "touch setup.done", Test: "test -f setup.done && grep -q fixed src.txt"}}})
	if err != nil {
		t.Fatal(err)
	}
	if len(res.Exercises) != 1 || res.Exercises[0].Graded != GradedTests || res.Exercises[0].Setup != "touch setup.done" {
		t.Errorf("%+v %v", res.Exercises, res.Unverified)
	}
}
