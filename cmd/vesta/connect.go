package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"maps"
	"net/http"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/vestahq/vesta/internal/clients"
	"github.com/vestahq/vesta/internal/config"
	"github.com/vestahq/vesta/internal/cookbook"
	"github.com/vestahq/vesta/internal/fleet"
)

func init() {
	commands["connect"] = command{usage: "connect [HARNESS...|--all] [--test] [--force]", json: true, run: runConnect,
		flags: func(string) *flag.FlagSet { fs, _ := connectFlags(); return fs }}
}

// connectOptions are the flags of connect.
type connectOptions struct{ all, test, force bool }

func connectFlags() (*flag.FlagSet, *connectOptions) {
	o := &connectOptions{}
	fs := newFlagSet("connect")
	fs.BoolVar(&o.all, "all", false, "connect every Harness: "+clients.HarnessList()+" (default: the ones found on PATH)")
	fs.BoolVar(&o.test, "test", false, "send one request with each Harness's own key and print the answer")
	fs.BoolVar(&o.force, "force", false, "write the config of a Harness that is not on PATH too")
	return fs, o
}

// connectHarness is what connect knows about a Harness without its config files: the program it starts as and where
// to get it.
type connectHarness struct {
	name, bin, install string
}

// connectHarnesses is every Harness connect takes, in the order of clients.Harnesses.
var connectHarnesses = []connectHarness{
	{"omp", "omp", "https://github.com/can1357/oh-my-pi"},
	{"claude-code", "claude", "https://www.anthropic.com/claude-code"},
	{"opencode", "opencode", "https://opencode.ai"},
	{"pi", "pi", "https://github.com/earendil-works/pi"},
	{"codex", "codex", "https://github.com/openai/codex"},
	{"hermes", "hermes", "https://hermes-agent.nousresearch.com/"},
}

// connectOther is the name of the Client `vesta connect other` makes: a key and no config file.
const connectOther = "other"

// lookPath finds a program on PATH; tests replace it.
var lookPath = exec.LookPath

// connectResult is what connect did for one Harness, and its --json form. Status is "connected", "skipped" (not on
// PATH) or "failed". Start is the command that starts the Harness with Vesta, Then what to type in it.
type connectResult struct {
	Harness  string            `json:"harness"`
	Status   string            `json:"status"`
	Client   string            `json:"client,omitempty"`
	Added    bool              `json:"added,omitempty"`
	Start    string            `json:"start,omitempty"`
	Then     string            `json:"then,omitempty"`
	Install  string            `json:"install,omitempty"`
	BaseURL  string            `json:"base_url,omitempty"`
	KeyPath  string            `json:"key_path,omitempty"`
	Curl     string            `json:"curl,omitempty"`
	Findings []clients.Finding `json:"findings,omitempty"`
	Test     *connectTested    `json:"test,omitempty"`
}

// connectTested is the answer to --test's one request, or why there was none.
type connectTested struct {
	Model  string `json:"model"`
	Answer string `json:"answer,omitempty"`
	Millis int64  `json:"millis"`
	Error  string `json:"error,omitempty"`
}

// connectPrompt is the one request --test sends.
const connectPrompt = "Say hello in five words."

// runConnect is `vesta connect`: for each Harness it registers its Client when there is none, writes every Harness
// config, checks them and prints the command that starts the Harness with Vesta. Harnesses are those named, all six
// with --all, else the ones found on PATH. A Harness that is not on PATH is skipped with its install link unless
// --force. It needs one alias; without one it says how to get one (`vesta try`).
func runConnect(args []string, out io.Writer) error {
	names, o, err := parseConnectArgs(args)
	if err != nil {
		return err
	}
	var results []*connectResult
	var targets []*connectResult
	for _, ch := range connectHarnesses {
		if !o.all && len(names) > 0 && !slices.Contains(names, ch.name) {
			continue
		}
		r := &connectResult{Harness: ch.name}
		if _, err := lookPath(ch.bin); err != nil && !o.force {
			r.Status, r.Install = "skipped", ch.install
		} else {
			r.Status = "connected"
			targets = append(targets, r)
		}
		results = append(results, r)
	}
	if !o.all && len(names) == 0 && len(targets) > 0 {
		results = targets // nothing named: only what is installed is worth a line
	}
	var other *connectResult
	if slices.Contains(names, connectOther) {
		other = &connectResult{Harness: connectOther, Status: "connected"}
		targets = append(targets, other)
		results = append(results, other)
	}
	if len(targets) == 0 {
		if err := printConnect(out, results); err != nil {
			return err
		}
		return errors.New("connect: no Harness found on PATH\n" +
			"next: install one (the links above), vesta connect HARNESS --force to write its config anyway, or vesta connect other")
	}

	h, err := config.Load(config.DefaultPath())
	if err != nil {
		return err
	}
	alias, err := connectAlias(h)
	if err != nil {
		return err
	}
	keys, err := clients.OpenKeys(config.ConfigDir())
	if err != nil {
		return err
	}
	base := clients.EndpointBase(h.Listen)
	for _, r := range targets {
		if r.Client, r.Added, err = connectClient(keys, r.Harness); err != nil {
			return fmt.Errorf("connect %s: %w", r.Harness, err)
		}
		r.KeyPath = clients.KeyPath(config.ConfigDir(), r.Client)
		if r == other {
			r.BaseURL, r.Curl = base, connectCurl(base, r.KeyPath, alias)
			continue
		}
		ch := connectHarnessNamed(r.Harness)
		r.Start, r.Then = connectStart(ch, alias)
	}
	if slices.ContainsFunc(targets, func(r *connectResult) bool { return r != other }) {
		if err := connectCheck(targets, other); err != nil {
			return err
		}
	}
	if o.test {
		ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
		defer stop()
		for _, r := range targets {
			if r.Status == "connected" {
				if r.Test = connectTest(ctx, base, r.KeyPath, alias); r.Test.Error != "" {
					r.Status = "failed"
				}
			}
		}
	}
	if err := printConnect(out, results); err != nil {
		return err
	}
	switch n := countStatus(results, "failed"); n {
	case 0:
	case 1:
		return errors.New("connect: 1 Harness failed")
	default:
		return fmt.Errorf("connect: %d Harnesses failed", n)
	}
	return nil
}

// parseConnectArgs reads the Harness names and flags, which may come in any order. The names are validated;
// claude stands for claude-code, the program's own name.
func parseConnectArgs(args []string) (names []string, o *connectOptions, err error) {
	fs, o := connectFlags()
	for rest := args; ; {
		if err := fs.Parse(rest); err != nil {
			return nil, nil, usageWhy("connect", "", err.Error())
		}
		if fs.NArg() == 0 {
			break
		}
		names = append(names, fs.Arg(0))
		rest = fs.Args()[1:]
	}
	if o.all && len(names) > 0 {
		return nil, nil, usageWhy("connect", "", "--all takes no Harness names")
	}
	for i, n := range names {
		if n == "claude" {
			names[i] = "claude-code"
		}
		if n := names[i]; n != connectOther && connectHarnessNamed(n).name == "" {
			return nil, nil, usageWhy("connect", "", fmt.Sprintf("unknown Harness %q: use %s", n, clients.HarnessList(connectOther)))
		}
	}
	return slices.Compact(slices.Sorted(slices.Values(names))), o, nil
}

// connectHarnessNamed returns the Harness called name, or the zero value.
func connectHarnessNamed(name string) connectHarness {
	i := slices.IndexFunc(connectHarnesses, func(h connectHarness) bool { return h.name == name })
	if i < 0 {
		return connectHarness{}
	}
	return connectHarnesses[i]
}

// connectAlias is the model a Harness is told to ask for: the Cookbook's default alias, else its first. Every
// Harness's section is built from this Host's Cookbook, so an alias elsewhere in the Fleet does not count. With none
// it fails, naming `vesta try`.
func connectAlias(h config.Host) (string, error) {
	var cook *cookbook.Catalog
	if h.Cookbook != "" {
		var err error
		if cook, err = cookbook.Load(h.Cookbook, config.CookbookSource); err != nil {
			return "", err
		}
	}
	switch {
	case cook != nil && cook.Aliases[cook.Default] != "":
		return cook.Default, nil
	case cook != nil && len(cook.Aliases) > 0:
		return slices.Sorted(maps.Keys(cook.Aliases))[0], nil
	}
	return "", errors.New("connect: no alias yet, so there is no model for a Harness to ask for\n" +
		"next: vesta try (picks a model for this card, installs and starts it), or vesta alias add NAME RECIPE; then vesta connect")
}

// connectClient returns the Client that holds harness's key, registering one on the running daemon when there is none.
// A Harness has one Client whatever its name; `other` has the one named other.
func connectClient(keys *clients.Keys, harness string) (name string, added bool, err error) {
	for _, c := range keys.List() {
		if c.Harness == harness && (harness != connectOther || c.Name == connectOther) {
			return c.Name, false, nil
		}
	}
	if _, err := registerClient(harness, harness); err != nil {
		return "", false, err
	}
	return harness, true, nil
}

// connectCheck writes the Harness configs and checks them, and files each finding that is not ok under the Client it
// is about. A finding about no Client (the default alias is not served, a removed Client's key) is the Host's: it goes
// on the first Harness, once. An error finding fails the Harness it is filed under.
func connectCheck(targets []*connectResult, other *connectResult) error {
	var synced, checked []clients.Finding
	if err := call(http.MethodPost, "/clients/sync", nil, &synced); err != nil {
		return err
	}
	if err := call(http.MethodGet, "/clients/check", nil, &checked); err != nil {
		return err
	}
	var first *connectResult
	for _, r := range targets {
		if r != other {
			first = r
			break
		}
	}
	for _, f := range append(synced, checked...) {
		if f.Level == clients.LevelOK {
			continue
		}
		r := first
		if i := slices.IndexFunc(targets, func(r *connectResult) bool { return r.Client != "" && r.Client == f.Client }); i >= 0 {
			r = targets[i]
		} else if f.Client != "" {
			continue // a Client this run did not touch
		}
		if r == nil || slices.Contains(r.Findings, f) {
			continue
		}
		r.Findings = append(r.Findings, f)
		if f.Level == clients.LevelError {
			r.Status = "failed"
		}
	}
	return nil
}

// connectStart is the command that starts ch with Vesta, and when that is not enough, what to type in it.
func connectStart(ch connectHarness, alias string) (start, then string) {
	switch ch.name {
	case "claude-code":
		return ch.bin + " --settings " + filepath.Join(config.ConfigDir(), "claude-code.settings.json"), ""
	case "codex":
		return ch.bin + " --profile vesta", ""
	case "hermes":
		return ch.bin, "/model custom:vesta:" + alias
	}
	return ch.bin + " --model vesta/" + alias, ""
}

// connectCurl is a request any HTTP client can repeat, with the key read from its file.
func connectCurl(base, keyPath, model string) string {
	body, _ := json.Marshal(map[string]any{"model": model, "messages": []map[string]string{{"role": "user", "content": connectPrompt}}})
	return fmt.Sprintf(`curl %s/chat/completions -H "Authorization: Bearer $(cat %s)" -H "Content-Type: application/json" -d '%s'`,
		base, keyPath, body)
}

// connectTest sends the one request --test makes, through the endpoint at base with the Client's key. A model that is
// not running yet is started by the request, so it may take minutes.
func connectTest(ctx context.Context, base, keyPath, model string) *connectTested {
	t := &connectTested{Model: model}
	start := time.Now()
	defer func() { t.Millis = time.Since(start).Milliseconds() }()
	key, err := fleet.ReadKey(keyPath)
	if err != nil {
		t.Error = err.Error()
		return t
	}
	// The budget is vesta try's: a model that thinks first spends 64 tokens before it says anything.
	body, _ := json.Marshal(map[string]any{"model": model, "max_tokens": 400, "stream": false,
		"messages": []map[string]string{{"role": "user", "content": connectPrompt}}})
	ctx, cancel := context.WithTimeout(ctx, 10*time.Minute)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, base+"/chat/completions", bytes.NewReader(body))
	if err != nil {
		t.Error = err.Error()
		return t
	}
	req.Header.Set("Authorization", "Bearer "+key)
	req.Header.Set("Content-Type", "application/json")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Error = err.Error()
		return t
	}
	defer resp.Body.Close()
	raw, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if resp.StatusCode >= 300 {
		t.Error = fmt.Sprintf("%s: %s", resp.Status, errLine(string(raw), 200))
		return t
	}
	var reply struct {
		Choices []struct {
			Message struct {
				Content   string `json:"content"`
				Reasoning string `json:"reasoning_content"`
			} `json:"message"`
		} `json:"choices"`
	}
	if err := json.Unmarshal(raw, &reply); err != nil || len(reply.Choices) == 0 {
		t.Error = "the reply has no choices: " + errLine(string(raw), 200)
		return t
	}
	// A model that is still thinking when the budget ends has only reasoning to show, which still proves it answered.
	m := reply.Choices[0].Message
	if t.Answer = strings.TrimSpace(m.Content); t.Answer == "" {
		t.Answer = strings.TrimSpace(m.Reasoning)
	}
	if t.Answer == "" {
		t.Answer = "(an empty answer)"
	}
	return t
}

func countStatus(results []*connectResult, status string) int {
	n := 0
	for _, r := range results {
		if r.Status == status {
			n++
		}
	}
	return n
}

// printConnect writes what connect did: one block per Harness, then the findings and the --test answer under it.
func printConnect(out io.Writer, results []*connectResult) error {
	if jsonOut {
		if results == nil {
			results = []*connectResult{}
		}
		return printJSON(out, results)
	}
	for _, r := range results {
		switch {
		case r.Status == "skipped":
			fmt.Fprintf(out, "%s: skipped, not on PATH; install it from %s, or run vesta connect %s --force to write its config anyway\n",
				r.Harness, r.Install, r.Harness)
			continue
		case r.Harness == connectOther:
			fmt.Fprintf(out, "other: Client %s\n  base URL: %s\n  key file: %s\n  curl:     %s\n", r.Client, r.BaseURL, r.KeyPath, r.Curl)
		default:
			verb := "connected"
			switch {
			case slices.ContainsFunc(r.Findings, func(f clients.Finding) bool { return f.Level == clients.LevelError }):
				verb = "not connected"
			case r.Status == "failed":
				verb = "connected, but the test request failed" // the config is in place; the endpoint did not answer
			}
			how := "Client " + r.Client
			if r.Added {
				how += ", added"
			}
			fmt.Fprintf(out, "%s: %s (%s)\n", r.Harness, verb, how)
			fmt.Fprintf(out, "  start: %s\n", r.Start)
			if r.Then != "" {
				fmt.Fprintf(out, "  then:  %s\n", r.Then)
			}
		}
		for _, f := range r.Findings {
			fmt.Fprintf(out, "  %-5s %s\n", f.Level, f.Message)
		}
		if t := r.Test; t != nil {
			if t.Error != "" {
				fmt.Fprintf(out, "  test:  failed after %.1f s: %s\n", float64(t.Millis)/1000, t.Error)
			} else {
				fmt.Fprintf(out, "  test:  %s answered %q in %.1f s\n", t.Model, t.Answer, float64(t.Millis)/1000)
			}
		}
	}
	return nil
}
