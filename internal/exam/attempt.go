package exam

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync/atomic"
	"syscall"
	"time"
)

// Harness modes. Strict hands the Harness's own tool-call parser the model's reply as is; forgiving puts a Repairer in
// between. Running both says whether a model is poor or only badly parsed.
const (
	ModeStrict    = "strict"
	ModeForgiving = "forgiving"
)

// ValidMode reports whether m is a Harness mode.
func ValidMode(m string) bool { return m == ModeStrict || m == ModeForgiving }

// How an Attempt ended (Attempt.Stop).
const (
	StopDone      = "done"      // the Harness finished on its own
	StopWall      = "wall"      // the wall-time cap ended it
	StopTurns     = "turns"     // the turn cap ended it
	StopCancelled = "cancelled" // the caller cancelled it
	StopError     = "error"     // the Harness failed (exit status not zero, or it did not start)
)

// Harness is the one Harness every candidate sits through: omp headless, pointed at Vesta's endpoint as the Exam Client.
type Harness struct {
	Omp     string        // the omp binary; "" means omp
	BaseURL string        // the endpoint's base URL, ".../v1"
	KeyFile string        // the Exam Client's key file
	Model   string        // the candidate: an alias or Pool the endpoint serves
	Mode    string        // ModeStrict or ModeForgiving
	Wall    time.Duration // wall-time cap per Attempt; 0 means 20 minutes
	Turns   int           // turn cap per Attempt; 0 means 60
	// Network lets the Harness's tools reach the network (a dependency install). By default the only address it may use
	// is the endpoint's: every proxy variable points at a closed port and the endpoint is the one NO_PROXY entry.
	Network       bool
	ContextWindow int // the candidate's, for omp's model table; 0 means 131072
	MaxTokens     int // 0 means 16384
}

// Attempt is one run of one candidate on one Exercise, in a tree of its own.
type Attempt struct {
	Exercise     string   `json:"exercise"`
	Number       int      `json:"attempt"`
	Model        string   `json:"model"`
	Mode         string   `json:"mode"`
	Stop         string   `json:"stop"`
	Detail       string   `json:"detail,omitempty"`
	WallMillis   int64    `json:"wall_ms"`
	Turns        int      `json:"turns"`
	ToolCalls    int      `json:"tool_calls"`
	ToolErrors   int      `json:"tool_errors"`
	SilentStops  int      `json:"silent_stops"`
	OutputTokens int      `json:"output_tokens"`
	CostUSD      float64  `json:"cost_usd"`
	Repaired     int      `json:"repaired_calls,omitempty"`
	Diff         string   `json:"diff"`
	Harness      string   `json:"harness"`
	Files        []string `json:"files_changed"`
}

// Defaults of a Harness's caps.
const (
	DefaultWall  = 20 * time.Minute
	DefaultTurns = 60
)

// Version is the Harness's version, for the report.
func (h Harness) Version(ctx context.Context) string {
	out, err := exec.CommandContext(ctx, h.omp(), "--version").Output()
	if err != nil {
		return "unknown"
	}
	return strings.TrimSpace(string(out))
}

func (h Harness) omp() string {
	if h.Omp == "" {
		return "omp"
	}
	return h.Omp
}

// RunAttempt does one Attempt at x: a shallow clone of the Exercise's parent commit in a new temp directory (the repo's
// later history and the reference diff are not in it), omp with a HOME and agent directory of their own, the caps and
// the network rule of h, in a jail that shows it that directory and its toolchains and none of the owner's files. It
// returns the candidate's changes as a diff. The directory is deleted whatever happens, and so is the process group
// the Harness started. A cancelled ctx ends the Attempt with StopCancelled. A Host that cannot jail it refuses with
// ErrNoJail.
func RunAttempt(ctx context.Context, x Exercise, number int, h Harness) (Attempt, error) {
	a := Attempt{Exercise: x.ID, Number: number, Model: h.Model, Mode: h.Mode, Files: []string{}}
	if !ValidMode(h.Mode) {
		return a, fmt.Errorf("unknown Harness mode %q", h.Mode)
	}
	if err := jailReady(); err != nil {
		return a, err
	}
	src, err := source(ctx, x.Repo, x.Parent)
	if err != nil {
		return a, fmt.Errorf("exercise %s: %w", x.ID, err)
	}
	root, err := os.MkdirTemp("", "vesta-attempt-*")
	if err != nil {
		return a, err
	}
	defer os.RemoveAll(root)
	work := filepath.Join(root, "work")
	if err := shallowClone(ctx, src, x.Parent, work); err != nil {
		return a, err
	}
	base := h.BaseURL
	var rep *Repairer
	if h.Mode == ModeForgiving {
		if rep, err = StartRepairer(h.BaseURL); err != nil {
			return a, err
		}
		defer rep.Close()
		base = rep.URL
	}
	env, err := h.environment(root, base)
	if err != nil {
		return a, err
	}
	omp := h.omp()
	if p, err := exec.LookPath(omp); err == nil {
		omp, _ = filepath.Abs(p)
	}
	j := newJail(root, omp, env, secretsOf(x, src))
	if err := runSetup(ctx, j, work, env, x.Setup); err != nil {
		return a, err
	}
	wall, turns := h.Wall, h.Turns
	if wall <= 0 {
		wall = DefaultWall
	}
	if turns <= 0 {
		turns = DefaultTurns
	}
	a.Harness = "omp " + h.Version(ctx)

	rctx, cancel := context.WithTimeout(ctx, wall)
	defer cancel()
	cmd, err := j.command(context.Background(), work, env, omp, "-p", "--mode", "json", "--no-session", "--no-title", "--no-extensions",
		"--offline", "--model", "vesta-exam/"+h.Model, x.Instructions)
	if err != nil {
		return a, err
	}
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return a, err
	}
	var stderr tail
	cmd.Stderr = &stderr
	start := time.Now()
	if err := cmd.Start(); err != nil {
		a.Stop, a.Detail = StopError, err.Error()
		return a, nil
	}
	kill := func() { syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL) }
	defer kill() // a child the Harness left behind dies with its group
	capped := make(chan struct{})
	overTurns := false
	var over atomic.Bool
	go func() {
		// A group kill misses a child forked at the very moment of the signal (seen on macOS), and that child holds the
		// pipe open until it exits; so keep signalling the group until the Harness's output has ended.
		tick := time.NewTicker(50 * time.Millisecond)
		defer tick.Stop()
		for {
			select {
			case <-capped:
				return
			case <-tick.C:
				if over.Load() || rctx.Err() != nil {
					kill()
				}
			}
		}
	}()
	sc := bufio.NewScanner(stdout)
	sc.Buffer(make([]byte, 0, 1<<20), 64<<20)
	for sc.Scan() {
		a.event(sc.Bytes())
		if a.Turns > turns && !overTurns {
			overTurns = true
			over.Store(true)
			kill()
		}
	}
	waitErr := cmd.Wait()
	close(capped)
	a.WallMillis = time.Since(start).Milliseconds()
	switch {
	case ctx.Err() != nil:
		a.Stop = StopCancelled
	case overTurns:
		a.Stop, a.Detail = StopTurns, fmt.Sprintf("more than %d turns", turns)
	case errors.Is(rctx.Err(), context.DeadlineExceeded):
		a.Stop, a.Detail = StopWall, "more than "+wall.String()
	case waitErr != nil:
		a.Stop, a.Detail = StopError, strings.TrimSpace(waitErr.Error()+": "+stderr.String())
	default:
		a.Stop = StopDone
	}
	if rep != nil {
		a.Repaired = rep.Repaired()
	}
	kill()
	// The diff is the candidate's work whatever ended it; the Exercise is graded on what it left.
	dctx, dcancel := context.WithTimeout(context.WithoutCancel(ctx), time.Minute)
	defer dcancel()
	if _, err := runGit(dctx, work, "add", "-A"); err == nil {
		// Against the Exercise's parent, not HEAD: an Attempt that commits its work has still left it.
		a.Diff, _ = runGit(dctx, work, "diff", "--cached", "--binary", x.Parent)
		if names, err := runGit(dctx, work, "diff", "--cached", "--name-only", x.Parent); err == nil {
			for _, n := range strings.Split(strings.TrimSpace(names), "\n") {
				if n != "" {
					a.Files = append(a.Files, n)
				}
			}
		}
	}
	return a, nil
}

// shallowClone makes dir a repository holding only commit: nothing after it and nothing before it, no remote. fetch
// leaves FETCH_HEAD, which names the repo it fetched from; it goes too, or an Attempt could read the history there.
func shallowClone(ctx context.Context, repo, commit, dir string) error {
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	for _, args := range [][]string{
		{"init", "-q"},
		{"fetch", "-q", "--depth", "1", "--no-tags", "--no-recurse-submodules", repo, commit},
		{"-c", "advice.detachedHead=false", "checkout", "-q", "FETCH_HEAD"},
		{"reflog", "expire", "--expire=now", "--all"},
	} {
		if _, err := runGit(ctx, dir, args...); err != nil {
			return fmt.Errorf("exercise at %.12s: %w", commit, err)
		}
	}
	if err := os.Remove(filepath.Join(dir, ".git", "FETCH_HEAD")); err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	return nil
}

// SetupTimeout is how long an Exercise's setup command may run.
const SetupTimeout = 5 * time.Minute

// runSetup runs an Exercise's setup command with sh -c in dir, in env and in j: what the tree needs and git does not
// hold (installed dependencies). Its error says how it failed and its last output.
func runSetup(ctx context.Context, j jail, dir string, env []string, command string) error {
	if command == "" {
		return nil
	}
	ctx, cancel := context.WithTimeout(ctx, SetupTimeout)
	defer cancel()
	cmd, err := j.command(ctx, dir, env, "sh", "-c", command)
	if err != nil {
		return err
	}
	cmd.WaitDelay = 5 * time.Second
	var out tail
	cmd.Stdout, cmd.Stderr = &out, &out
	if err := cmd.Run(); err != nil {
		if ctx.Err() != nil && errors.Is(ctx.Err(), context.DeadlineExceeded) {
			return fmt.Errorf("setup %q took more than %s", command, SetupTimeout)
		}
		return fmt.Errorf("setup %q: %w: %s", command, err, out.String())
	}
	return nil
}

// environment writes the isolated HOME, TMPDIR and omp agent directory under root and returns the Harness's
// environment: the user's own is not passed on, only PATH and what a toolchain needs to find itself.
func (h Harness) environment(root, base string) ([]string, error) {
	agent := filepath.Join(root, "agent")
	env, err := baseEnv(root)
	if err != nil {
		return nil, err
	}
	if err := os.MkdirAll(agent, 0o755); err != nil {
		return nil, err
	}
	key, err := os.ReadFile(h.KeyFile)
	if err != nil {
		return nil, err
	}
	keyCopy := filepath.Join(agent, "key")
	if err := os.WriteFile(keyCopy, bytes.TrimSpace(key), 0o600); err != nil {
		return nil, err
	}
	cw, mt := h.ContextWindow, h.MaxTokens
	if cw == 0 {
		cw = 131072
	}
	if mt == 0 {
		mt = 16384
	}
	models := map[string]any{"providers": map[string]any{"vesta-exam": map[string]any{
		"baseUrl": base, "api": "openai-completions", "apiKey": "!cat " + keyCopy,
		"models": []any{map[string]any{"id": h.Model, "name": h.Model, "reasoning": false, "input": []string{"text"},
			"contextWindow": cw, "maxTokens": mt,
			"compat": map[string]any{"supportsDeveloperRole": true, "maxTokensField": "max_tokens"}}},
	}}}
	b, _ := json.Marshal(models) // JSON is YAML
	if err := os.WriteFile(filepath.Join(agent, "models.yml"), b, 0o600); err != nil {
		return nil, err
	}
	env = append(env, "PI_CODING_AGENT_DIR="+agent)
	if !h.Network {
		u, err := url.Parse(base)
		if err != nil {
			return nil, err
		}
		env = denyNetwork(env, u.Hostname())
	}
	return env, nil
}

// baseEnv is the environment of a process of the Exam that runs a repo's code: the user's own is not passed on, only
// PATH and what a toolchain needs to find itself. HOME and TMPDIR are new directories under root, which it makes.
func baseEnv(root string) ([]string, error) {
	home, tmp := filepath.Join(root, "home"), filepath.Join(root, "tmp")
	for _, d := range []string{home, tmp} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			return nil, err
		}
	}
	env := []string{"HOME=" + home, "CI=1", "TMPDIR=" + tmp,
		"GIT_CONFIG_GLOBAL=/dev/null", "GIT_CONFIG_NOSYSTEM=1", "GIT_TERMINAL_PROMPT=0",
		"PATH=" + os.Getenv("PATH")}
	for _, k := range []string{"GOROOT", "GOTOOLCHAIN", "LANG", "TERM"} {
		if v, ok := os.LookupEnv(k); ok {
			env = append(env, k+"="+v)
		}
	}
	// The Go module and build caches stay the user's, or a Go repo could not build offline in a HOME of its own (and
	// would rebuild its dependencies every time); both are keyed by content.
	if v, ok := os.LookupEnv("GOPATH"); ok {
		env = append(env, "GOPATH="+v)
	} else if real, err := os.UserHomeDir(); err == nil {
		env = append(env, "GOPATH="+filepath.Join(real, "go"))
	}
	if v, ok := os.LookupEnv("GOMODCACHE"); ok {
		env = append(env, "GOMODCACHE="+v)
	}
	if v, ok := os.LookupEnv("GOCACHE"); ok {
		env = append(env, "GOCACHE="+v)
	} else if c, err := os.UserCacheDir(); err == nil {
		env = append(env, "GOCACHE="+filepath.Join(c, "go-build"))
	}
	return env, nil
}

// denyNetwork points every proxy variable at a closed port and exempts host (and loopback), and turns the package
// managers offline. A tool that ignores proxies is not stopped.
func denyNetwork(env []string, host string) []string {
	dead := "http://127.0.0.1:9"
	for _, k := range []string{"HTTP_PROXY", "HTTPS_PROXY", "ALL_PROXY", "http_proxy", "https_proxy", "all_proxy"} {
		env = append(env, k+"="+dead)
	}
	return append(env, "NO_PROXY="+host+",localhost,127.0.0.1", "no_proxy="+host+",localhost,127.0.0.1",
		"GOPROXY=off", "npm_config_offline=true")
}

// event folds one JSON line of omp's `--mode json` stream into the Attempt's counters.
func (a *Attempt) event(line []byte) {
	var ev struct {
		Type    string `json:"type"`
		Message struct {
			Role       string `json:"role"`
			IsError    bool   `json:"isError"`
			StopReason string `json:"stopReason"`
			Content    []struct {
				Type string `json:"type"`
				Text string `json:"text"`
			} `json:"content"`
			Usage struct {
				Output int `json:"output"`
				Cost   struct {
					Total float64 `json:"total"`
				} `json:"cost"`
			} `json:"usage"`
		} `json:"message"`
	}
	if json.Unmarshal(line, &ev) != nil {
		return
	}
	switch ev.Type {
	case "turn_start":
		a.Turns++
	case "message_end":
		m := ev.Message
		switch m.Role {
		case "assistant":
			a.OutputTokens += m.Usage.Output
			a.CostUSD += m.Usage.Cost.Total
			calls, text := 0, false
			for _, c := range m.Content {
				switch c.Type {
				case "toolCall":
					calls++
				case "text":
					text = text || strings.TrimSpace(c.Text) != ""
				}
			}
			a.ToolCalls += calls
			if calls == 0 && !text && m.StopReason != "error" && m.StopReason != "aborted" {
				a.SilentStops++
			}
		case "toolResult":
			if m.IsError {
				a.ToolErrors++
			}
		}
	}
}

// tail keeps the last 2 KiB written to it.
type tail struct{ b []byte }

func (t *tail) Write(p []byte) (int, error) {
	t.b = append(t.b, p...)
	if len(t.b) > 2048 {
		t.b = t.b[len(t.b)-2048:]
	}
	return len(p), nil
}

func (t *tail) String() string { return strings.TrimSpace(string(t.b)) }

var _ io.Writer = (*tail)(nil)
