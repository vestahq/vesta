package exam

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// attemptFixture is a repo of two commits and an Exercise at the first, an isolated TMPDIR to look for leftovers in,
// and a Harness whose omp is the script body, with @REPO@ standing for the repo's path. The Harness runs in a jail
// with none of the caller's environment, so a script tells what it saw by writing it in its tree (written reads it).
func attemptFixture(t *testing.T, script string) (Exercise, Harness, string) {
	t.Helper()
	tmp := t.TempDir()
	t.Setenv("TMPDIR", tmp)
	repo := filepath.Join(t.TempDir(), "repo")
	os.MkdirAll(repo, 0o755)
	git(t, repo, "init", "-q", "-b", "main")
	os.WriteFile(filepath.Join(repo, "a.txt"), []byte("one\n"), 0o644)
	git(t, repo, "add", "-A")
	git(t, repo, "commit", "-q", "-m", "first")
	parent := git(t, repo, "rev-parse", "HEAD")
	os.WriteFile(filepath.Join(repo, "secret.txt"), []byte("the merge\n"), 0o644)
	git(t, repo, "add", "-A")
	git(t, repo, "commit", "-q", "-m", "second")
	bin := filepath.Join(t.TempDir(), "omp")
	os.WriteFile(bin, []byte("#!/bin/sh\nif [ \"$1\" = --version ]; then echo 9.9.9; exit 0; fi\n"+strings.ReplaceAll(script, "@REPO@", repo)), 0o755)
	key := filepath.Join(t.TempDir(), "k")
	os.WriteFile(key, []byte("vk-test\n"), 0o600)
	x := Exercise{ID: "ex-1", Repo: Repo{Name: "r", Path: repo}, Parent: parent, Instructions: "make it two"}
	return x, Harness{Omp: bin, BaseURL: "http://127.0.0.1:1/v1", KeyFile: key, Model: "cand", Mode: ModeStrict}, tmp
}

func leftovers(t *testing.T, tmp string) []string {
	t.Helper()
	m, _ := filepath.Glob(filepath.Join(tmp, "vesta-attempt-*"))
	return m
}

// written is what the Attempt wrote in the new file name of its tree, read from its diff.
func written(t *testing.T, a Attempt, name string) string {
	t.Helper()
	_, rest, ok := strings.Cut(a.Diff, "diff --git a/"+name+" b/"+name+"\n")
	if !ok {
		t.Fatalf("the Attempt wrote no %s: diff %q, stop %s %s", name, a.Diff, a.Stop, a.Detail)
	}
	rest, _, _ = strings.Cut(rest, "\ndiff --git ")
	var b strings.Builder
	hunk := false
	for _, l := range strings.Split(rest, "\n") {
		switch {
		case strings.HasPrefix(l, "@@"):
			hunk = true
		case hunk && strings.HasPrefix(l, "+"):
			b.WriteString(l[1:] + "\n")
		}
	}
	return b.String()
}

const happyScript = `
echo '{"type":"turn_start"}'
echo '{"type":"message_end","message":{"role":"assistant","content":[{"type":"toolCall","name":"edit"}],"usage":{"output":11,"cost":{"total":0.5}}}}'
echo '{"type":"message_end","message":{"role":"toolResult","isError":true,"content":[]}}'
echo two > a.txt
echo '{"type":"turn_start"}'
echo '{"type":"message_end","message":{"role":"assistant","content":[],"stopReason":"stop","usage":{"output":1,"cost":{"total":0.25}}}}'
echo '{"type":"turn_start"}'
echo '{"type":"message_end","message":{"role":"assistant","content":[{"type":"text","text":"done"}],"usage":{"output":2}}}'
`

func TestAttemptCountsDiffsAndLeavesNothing(t *testing.T) {
	x, h, tmp := attemptFixture(t, happyScript+"printf '%s\\n' \"$HOME\" \"$PI_CODING_AGENT_DIR\" \"$HTTPS_PROXY\" >&2\n")
	a, err := RunAttempt(context.Background(), x, 2, h)
	if err != nil {
		t.Fatal(err)
	}
	if a.Stop != StopDone || a.Number != 2 || a.Harness != "omp 9.9.9" {
		t.Fatalf("attempt = %+v", a)
	}
	if a.Turns != 3 || a.ToolCalls != 1 || a.ToolErrors != 1 || a.SilentStops != 1 || a.OutputTokens != 14 || a.CostUSD != 0.75 {
		t.Fatalf("counters = %+v", a)
	}
	if !strings.Contains(a.Diff, "+two") || len(a.Files) != 1 || a.Files[0] != "a.txt" {
		t.Fatalf("diff = %q files %v", a.Diff, a.Files)
	}
	if strings.Contains(a.Diff, "the merge") {
		t.Fatal("the merge's file reached the Attempt's tree")
	}
	if l := leftovers(t, tmp); len(l) != 0 {
		t.Fatalf("leftover directories %v", l)
	}
}

func TestAttemptTreeHasOnlyTheParent(t *testing.T) {
	x, h, _ := attemptFixture(t, `{ git log --oneline | wc -l; ls; git remote | wc -l; } > ../seen; mv ../seen seen`+"\n")
	a, err := RunAttempt(context.Background(), x, 1, h)
	if err != nil {
		t.Fatal(err)
	}
	if got := strings.Fields(written(t, a, "seen")); strings.Join(got, " ") != "1 a.txt 0" {
		t.Fatalf("tree saw %q", got)
	}
}

func TestAttemptEnvironmentIsolated(t *testing.T) {
	x, h, _ := attemptFixture(t, `env > seen`+"\n")
	t.Setenv("SECRET_TOKEN", "leak")
	a, err := RunAttempt(context.Background(), x, 1, h)
	if err != nil {
		t.Fatal(err)
	}
	env := written(t, a, "seen")
	if strings.Contains(env, "leak") || strings.Contains(env, "SECRET_TOKEN") {
		t.Fatal("the caller's environment reached the Harness")
	}
	for _, want := range []string{"HTTPS_PROXY=http://127.0.0.1:9", "NO_PROXY=127.0.0.1", "PI_CODING_AGENT_DIR=", "GOPROXY=off"} {
		if !strings.Contains(env, want) {
			t.Errorf("environment lacks %s:\n%s", want, env)
		}
	}
	if strings.Contains(env, "HOME="+os.Getenv("HOME")+"\n") {
		t.Error("HOME is the user's")
	}
}

func TestAttemptNetworkOptIn(t *testing.T) {
	x, h, _ := attemptFixture(t, `env > seen`+"\n")
	h.Network = true
	a, err := RunAttempt(context.Background(), x, 1, h)
	if err != nil {
		t.Fatal(err)
	}
	if env := written(t, a, "seen"); strings.Contains(env, "PROXY") || strings.Contains(env, "GOPROXY=off") {
		t.Fatalf("network opt-in still denies:\n%s", env)
	}
}

// alive reports whether a process whose command line holds marker is running.
func alive(marker string) bool {
	return exec.Command("pgrep", "-f", marker).Run() == nil
}

func TestAttemptCaps(t *testing.T) {
	// A sleep no other process runs, to look for after the Attempt (the jail's pids are not the caller's).
	marker := fmt.Sprintf("sleep 60.%06d", time.Now().UnixNano()%1e6)
	spin := marker + ` &
for i in 1 2 3 4 5 6; do echo '{"type":"turn_start"}'; done
sleep 60
`
	for _, tc := range []struct {
		name  string
		tweak func(*Harness)
		stop  string
	}{
		{"turns", func(h *Harness) { h.Turns = 3 }, StopTurns},
		{"wall", func(h *Harness) { h.Turns = 100; h.Wall = 300 * time.Millisecond }, StopWall},
	} {
		t.Run(tc.name, func(t *testing.T) {
			x, h, tmp := attemptFixture(t, spin)
			tc.tweak(&h)
			start := time.Now()
			a, err := RunAttempt(context.Background(), x, 1, h)
			if err != nil {
				t.Fatal(err)
			}
			if a.Stop != tc.stop || time.Since(start) > 20*time.Second {
				t.Fatalf("stop = %q after %v: %+v", a.Stop, time.Since(start), a)
			}
			time.Sleep(100 * time.Millisecond)
			if alive(marker) {
				t.Fatal("a process of the Harness outlived the Attempt")
			}
			if l := leftovers(t, tmp); len(l) != 0 {
				t.Fatalf("leftovers %v", l)
			}
		})
	}
}

func TestAttemptCancel(t *testing.T) {
	x, h, tmp := attemptFixture(t, "echo '{\"type\":\"turn_start\"}'\nsleep 60\n")
	ctx, cancel := context.WithCancel(context.Background())
	go func() { time.Sleep(300 * time.Millisecond); cancel() }()
	a, err := RunAttempt(ctx, x, 1, h)
	if err != nil || a.Stop != StopCancelled {
		t.Fatalf("attempt %+v err %v", a, err)
	}
	if l := leftovers(t, tmp); len(l) != 0 {
		t.Fatalf("leftovers %v", l)
	}
}

func TestAttemptFailedHarness(t *testing.T) {
	x, h, _ := attemptFixture(t, "echo broken >&2\nexit 3\n")
	a, err := RunAttempt(context.Background(), x, 1, h)
	if err != nil || a.Stop != StopError || !strings.Contains(a.Detail, "broken") {
		t.Fatalf("attempt %+v err %v", a, err)
	}
}

func TestRepairReply(t *testing.T) {
	tools := []string{"read", "edit"}
	for _, tc := range []struct{ name, in, wantName, wantArgs string }{
		{"object", `{"name":"read","arguments":{"path":"a"}}`, "read", `{"path":"a"}`},
		{"comma", `{"name":"read","arguments":"{\"path\":\"a\",}"}`, "read", `{"path":"a"}`},
		{"case", `{"name":"Read","arguments":"{\"path\":\"a\"}"}`, "read", `{"path":"a"}`},
		{"fence", `{"name":"edit","arguments":"` + "```json\\n{\\\"a\\\":1}\\n```" + `"}`, "edit", `{"a":1}`},
		{"twice", `{"name":"edit","arguments":"\"{\\\"a\\\":1}\""}`, "edit", `{"a":1}`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			in := `{"choices":[{"message":{"tool_calls":[{"id":"1","function":` + tc.in + `}]}}]}`
			out, n := RepairReply([]byte(in), tools)
			if n != 1 {
				t.Fatalf("repaired %d: %s", n, out)
			}
			var d struct {
				Choices []struct {
					Message struct {
						ToolCalls []struct {
							Function struct{ Name, Arguments string }
						} `json:"tool_calls"`
					}
				}
			}
			if err := json.Unmarshal(out, &d); err != nil {
				t.Fatal(err)
			}
			f := d.Choices[0].Message.ToolCalls[0].Function
			if f.Name != tc.wantName || f.Arguments != tc.wantArgs {
				t.Fatalf("got %q %q", f.Name, f.Arguments)
			}
		})
	}
	ok := `{"choices":[{"message":{"tool_calls":[{"function":{"name":"read","arguments":"{\"p\":1}"}}]}}]}`
	if out, n := RepairReply([]byte(ok), tools); n != 0 || string(out) != ok {
		t.Fatalf("a good call changed: %d %s", n, out)
	}
	bad := `{"choices":[{"message":{"tool_calls":[{"function":{"name":"nope","arguments":"{{{"}}]}}]}}`
	if _, n := RepairReply([]byte(bad), tools); n != 0 {
		t.Fatal("an unrepairable call counted as repaired")
	}
}

func TestRepairerStreamsTheRepairedReply(t *testing.T) {
	var gotStream any = "unset"
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		var m map[string]any
		json.Unmarshal(b, &m)
		gotStream = m["stream"]
		if r.Header.Get("Authorization") != "Bearer k" {
			t.Error("key not forwarded")
		}
		io.WriteString(w, `{"id":"x","model":"m","choices":[{"finish_reason":"tool_calls","message":{"content":"","tool_calls":[{"id":"c","type":"function","function":{"name":"Read","arguments":{"path":"a"}}}]}}],"usage":{"completion_tokens":3}}`)
	}))
	defer up.Close()
	r, err := StartRepairer(up.URL + "/v1")
	if err != nil {
		t.Fatal(err)
	}
	defer r.Close()
	req, _ := http.NewRequest("POST", r.URL+"/chat/completions", strings.NewReader(`{"stream":true,"tools":[{"function":{"name":"read"}}]}`))
	req.Header.Set("Authorization", "Bearer k")
	resp, err := (&http.Client{Transport: &http.Transport{Proxy: nil}}).Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(resp.Body)
	if gotStream != false {
		t.Fatalf("upstream stream = %v", gotStream)
	}
	s := string(body)
	for _, want := range []string{`"name":"read"`, `"arguments":"{\"path\":\"a\"}"`, `"finish_reason":"tool_calls"`, `"completion_tokens":3`, "data: [DONE]"} {
		if !strings.Contains(s, want) {
			t.Errorf("stream lacks %s:\n%s", want, s)
		}
	}
	if r.Repaired() != 1 {
		t.Fatalf("repaired = %d", r.Repaired())
	}
}

func TestAttemptKeepsWhatItCommitted(t *testing.T) {
	x, h, _ := attemptFixture(t, "echo two > a.txt\ngit -c user.name=n -c user.email=n@x commit -qam mine\n")
	a, err := RunAttempt(context.Background(), x, 1, h)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(a.Diff, "+two") || len(a.Files) != 1 || a.Files[0] != "a.txt" {
		t.Fatalf("a committed change is lost: diff %q files %v", a.Diff, a.Files)
	}
}

func TestAttemptTreeDoesNotNameTheRepo(t *testing.T) {
	x, h, _ := attemptFixture(t, `{ ls .git; grep -rl "@REPO@" .git; } > ../seen; mv ../seen seen`+"\n")
	a, err := RunAttempt(context.Background(), x, 1, h)
	if err != nil {
		t.Fatal(err)
	}
	if seen := written(t, a, "seen"); !strings.Contains(seen, "HEAD") || strings.Contains(seen, "FETCH_HEAD") || strings.Contains(seen, "/") {
		t.Fatalf(".git holds a trace of where the tree came from: %q", seen)
	}
}

func TestAttemptRunsTheSetupBeforeTheHarness(t *testing.T) {
	x, h, _ := attemptFixture(t, `cp .git/ready seen`+"\n")
	x.Setup = "echo installed > .git/ready"
	a, err := RunAttempt(context.Background(), x, 1, h)
	if err != nil {
		t.Fatal(err)
	}
	if seen := written(t, a, "seen"); strings.TrimSpace(seen) != "installed" {
		t.Fatalf("the harness saw %q", seen)
	}
	x.Setup = "echo nope >&2; exit 3"
	if _, err := RunAttempt(context.Background(), x, 1, h); err == nil || !strings.Contains(err.Error(), "nope") {
		t.Fatalf("a failing setup must stop the Attempt, naming its output: %v", err)
	}
}

// An Exam built on another Host names a path that is not here: the Attempt fetches the commit from the repo's url into
// this Host's cache, once.
func TestAttemptFetchesARepoThatIsNotHere(t *testing.T) {
	data := t.TempDir()
	t.Setenv("XDG_DATA_HOME", data)
	x, h, _ := attemptFixture(t, "echo two > a.txt\n")
	x.Repo.URL, x.Repo.Path = x.Repo.Path, filepath.Join(t.TempDir(), "gone")
	for i := range 2 {
		a, err := RunAttempt(context.Background(), x, 1, h)
		if err != nil {
			t.Fatal(err)
		}
		if !strings.Contains(a.Diff, "+two") {
			t.Fatalf("diff %q, stop %s %s", a.Diff, a.Stop, a.Detail)
		}
		if i == 0 {
			os.RemoveAll(x.Repo.URL) // the second Attempt must need only the cache
		}
	}
	if m, _ := filepath.Glob(filepath.Join(data, "vesta", "exam-repos", "cache", "r-*.git")); len(m) != 1 {
		t.Fatalf("cache %v", m)
	}
	x.Repo.URL = ""
	if _, err := RunAttempt(context.Background(), x, 1, h); err == nil || !strings.Contains(err.Error(), "no url") {
		t.Fatalf("a repo neither here nor fetchable: %v", err)
	}
}
