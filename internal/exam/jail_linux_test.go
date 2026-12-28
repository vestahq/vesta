package exam

import (
	"context"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"
)

// ownerFiles makes a HOME holding a file of the owner's and Vesta's state, and returns the HOME and the file.
func ownerFiles(t *testing.T) (home, secret string) {
	t.Helper()
	home = t.TempDir()
	t.Setenv("HOME", home)
	for _, k := range []string{"XDG_CONFIG_HOME", "XDG_STATE_HOME", "XDG_DATA_HOME", "XDG_CACHE_HOME"} {
		t.Setenv(k, "")
	}
	secret = filepath.Join(home, "src", "notes.txt")
	os.MkdirAll(filepath.Dir(secret), 0o755)
	os.WriteFile(secret, []byte("owner only\n"), 0o644)
	return home, secret
}

// An Attempt reads its own tree and nothing of the owner's: not the Exercise's repo (which holds the fix), not the
// rest of HOME, not the caller's files through /proc.
func TestAttemptSeesNoneOfTheOwnersFiles(t *testing.T) {
	_, secret := ownerFiles(t)
	pid := strconv.Itoa(os.Getpid())
	x, h, _ := attemptFixture(t, `{ cat a.txt; cat @REPO@/secret.txt; cat `+secret+`; cat /proc/`+pid+`/root@REPO@/secret.txt; ls /run/user; } > seen 2>/dev/null`+"\n")
	a, err := RunAttempt(context.Background(), x, 1, h)
	if err != nil {
		t.Fatal(err)
	}
	seen := written(t, a, "seen")
	if !strings.Contains(seen, "one") {
		t.Fatalf("the Attempt could not read its own tree: %q", seen)
	}
	for _, leak := range []string{"the merge", "owner only"} {
		if strings.Contains(seen, leak) {
			t.Fatalf("the Attempt read %q outside its tree: %q", leak, seen)
		}
	}
}

// The check runs the candidate's code: it is jailed too, or a diff could make the tests read the fix.
func TestRunCheckSeesNoneOfTheOwnersFiles(t *testing.T) {
	_, secret := ownerFiles(t)
	x, _ := gradeFixture(t)
	for _, p := range []string{filepath.Join(x.Repo.Path, "secret.txt"), secret} {
		x.Check.Command = "cat " + p
		res, err := RunCheck(context.Background(), x, twoDiff, time.Minute)
		if err != nil {
			t.Fatal(err)
		}
		if res.Passed {
			t.Fatalf("the check read %s", p)
		}
	}
}
