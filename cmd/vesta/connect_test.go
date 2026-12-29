package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/vestahq/vesta/internal/clients"
	"github.com/vestahq/vesta/internal/config"
	"github.com/vestahq/vesta/internal/control"
)

// connectFixture is a Host with the alias m, a control socket that keeps Clients in the real registry and answers
// sync and check with the findings given, and a PATH that holds the programs named.
type connectFixture struct {
	posted []string // "NAME HARNESS" of each POST /clients
	keys   *clients.Keys
}

func newConnectFixture(t *testing.T, onPath []string, sync, check []clients.Finding) *connectFixture {
	t.Helper()
	cook := fixture(t, `{}`)
	writeFile(t, filepath.Join(cook, "vesta/aliases.json"), `{"m":"rtx/m.l","z":"rtx/m.l"}`)
	writeFile(t, filepath.Join(cook, "vesta/default.json"), `{"alias":"z"}`)
	keys, err := clients.OpenKeys(config.ConfigDir())
	if err != nil {
		t.Fatal(err)
	}
	f := &connectFixture{keys: keys}
	reply := func(findings []clients.Finding) http.HandlerFunc {
		return func(w http.ResponseWriter, _ *http.Request) { _ = json.NewEncoder(w).Encode(findings) }
	}
	fakeControl(t, map[string]http.HandlerFunc{
		"POST /clients": func(w http.ResponseWriter, r *http.Request) {
			var req struct{ Name, Harness string }
			_ = json.NewDecoder(r.Body).Decode(&req)
			f.posted = append(f.posted, req.Name+" "+req.Harness)
			if _, err := keys.Add(req.Name, req.Harness); err != nil {
				http.Error(w, `{"error":"`+err.Error()+`"}`, http.StatusBadRequest)
				return
			}
			_ = json.NewEncoder(w).Encode(map[string]string{"name": req.Name, "key_path": keys.KeyPath(req.Name)})
		},
		"POST /clients/sync": reply(sync),
		"GET /clients/check": reply(check),
	})
	prev := lookPath
	lookPath = func(bin string) (string, error) {
		for _, p := range onPath {
			if p == bin {
				return "/bin/" + bin, nil
			}
		}
		return "", errors.New("not found")
	}
	t.Cleanup(func() { lookPath = prev })
	return f
}

// listenOn points host.json's endpoint at addr (a test server's).
func listenOn(t *testing.T, addr string) {
	t.Helper()
	b, err := os.ReadFile(config.DefaultPath())
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(config.DefaultPath(), []byte(strings.Replace(string(b), "127.0.0.1:7700", addr, 1)), 0o600); err != nil {
		t.Fatal(err)
	}
}

func runConnectOut(args ...string) (string, error) {
	var out bytes.Buffer
	err := runConnect(args, &out)
	return out.String(), err
}

// Without names, connect takes the Harnesses found on PATH, adds a Client for each, and prints the command that starts
// it with Vesta; one that is not installed is not mentioned.
func TestConnectTakesTheHarnessesOnPath(t *testing.T) {
	f := newConnectFixture(t, []string{"claude", "codex", "hermes"}, nil, nil)
	out, err := runConnectOut()
	if err != nil {
		t.Fatal(err)
	}
	if got, want := strings.Join(f.posted, ","), "claude-code claude-code,codex codex,hermes hermes"; got != want {
		t.Fatalf("Clients added %q, want %q", got, want)
	}
	for _, want := range []string{
		"claude-code: connected (Client claude-code, added)\n  start: claude --settings " + filepath.Join(config.ConfigDir(), "claude-code.settings.json") + "\n",
		"codex: connected (Client codex, added)\n  start: codex --profile vesta\n",
		"hermes: connected (Client hermes, added)\n  start: hermes\n  then:  /model custom:vesta:z\n",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("output lacks %q:\n%s", want, out)
		}
	}
	if strings.Contains(out, "omp") || strings.Contains(out, "skipped") {
		t.Errorf("a Harness that is not on PATH is mentioned:\n%s", out)
	}
}

// Every Harness starts with the default alias, in its own words.
func TestConnectAllPrintsTheStartLineOfEachHarness(t *testing.T) {
	newConnectFixture(t, []string{"omp", "claude", "opencode", "pi", "codex", "hermes"}, nil, nil)
	out, err := runConnectOut("--all")
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"  start: omp --model vesta/z\n", "  start: opencode --model vesta/z\n", "  start: pi --model vesta/z\n",
		"  start: codex --profile vesta\n", "  start: claude --settings "} {
		if !strings.Contains(out, want) {
			t.Errorf("output lacks %q:\n%s", want, out)
		}
	}
}

// A Harness that is not installed is skipped with its install link and no Client; --force connects it anyway.
func TestConnectSkipsAHarnessThatIsNotInstalled(t *testing.T) {
	f := newConnectFixture(t, []string{"omp"}, nil, nil)
	out, err := runConnectOut("omp", "codex")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out, "codex: skipped, not on PATH; install it from https://github.com/openai/codex") ||
		!strings.Contains(out, "omp: connected") {
		t.Fatalf("output:\n%s", out)
	}
	if strings.Join(f.posted, ",") != "omp omp" {
		t.Fatalf("Clients added %v", f.posted)
	}
	out, err = runConnectOut("codex", "--force")
	if err != nil || !strings.Contains(out, "codex: connected (Client codex, added)") {
		t.Fatalf("--force: %v\n%s", err, out)
	}
}

// With nothing to connect it fails and says what to do; it adds nothing.
func TestConnectWithNoHarnessFailsWithTheInstallLinks(t *testing.T) {
	f := newConnectFixture(t, nil, nil, nil)
	out, err := runConnectOut()
	if err == nil || !strings.Contains(err.Error(), "vesta connect other") {
		t.Fatalf("err = %v", err)
	}
	for _, ch := range connectHarnesses {
		if !strings.Contains(out, ch.install) {
			t.Errorf("no install link for %s:\n%s", ch.name, out)
		}
	}
	if len(f.posted) != 0 {
		t.Fatalf("Clients added %v", f.posted)
	}
}

// Without an alias there is no model to ask for: connect offers vesta try and changes nothing.
func TestConnectWithoutAnAliasOffersTry(t *testing.T) {
	f := newConnectFixture(t, []string{"omp"}, nil, nil)
	cook := filepath.Dir(filepath.Dir(config.ConfigDir())) // the fixture's root
	cook = filepath.Join(cook, "cookbook")
	if err := os.Remove(filepath.Join(cook, "vesta/aliases.json")); err != nil {
		t.Fatal(err)
	}
	_, err := runConnectOut("omp")
	if err == nil || !strings.Contains(err.Error(), "next: vesta try") {
		t.Fatalf("err = %v", err)
	}
	if len(f.posted) != 0 {
		t.Fatalf("Clients added %v", f.posted)
	}
}

// A Harness that already has a Client, whatever its name, keeps it.
func TestConnectKeepsTheClientAHarnessHas(t *testing.T) {
	f := newConnectFixture(t, []string{"pi"}, nil, nil)
	if _, err := f.keys.Add("mine", "pi"); err != nil {
		t.Fatal(err)
	}
	out, err := runConnectOut("pi")
	if err != nil {
		t.Fatal(err)
	}
	if len(f.posted) != 0 || !strings.Contains(out, "pi: connected (Client mine)\n") {
		t.Fatalf("posted %v, output:\n%s", f.posted, out)
	}
}

// A warning is printed under its Harness and does not fail; an error fails the Harness and the command, and the Host's
// own findings go on the first Harness once.
func TestConnectFilesFindingsUnderTheirClient(t *testing.T) {
	check := []clients.Finding{
		{Level: "ok", Harness: "codex", Client: "codex", Message: "fine"},
		{Level: "warn", Harness: "omp", Client: "omp", Message: "models.yml has an old provider"},
		{Level: "error", Harness: "codex", Client: "codex", Message: "profile missing"},
		{Level: "warn", Harness: "clients", Message: "default alias z is not served"},
		{Level: "error", Harness: "pi", Client: "pi", Message: "a Harness this run left alone"},
	}
	newConnectFixture(t, []string{"omp", "codex"}, nil, check)
	out, err := runConnectOut()
	if err == nil || !strings.Contains(err.Error(), "1 Harness failed") {
		t.Fatalf("err = %v\n%s", err, out)
	}
	want := "omp: connected (Client omp, added)\n  start: omp --model vesta/z\n" +
		"  warn  models.yml has an old provider\n  warn  default alias z is not served\n" +
		"codex: not connected (Client codex, added)\n  start: codex --profile vesta\n  error profile missing\n"
	if out != want {
		t.Fatalf("output:\n%s\nwant:\n%s", out, want)
	}
}

// --test sends one request with the Harness's own key and the default alias, and prints the answer.
func TestConnectTestSendsOneRequestWithTheHarnessKey(t *testing.T) {
	f := newConnectFixture(t, []string{"opencode"}, nil, nil)
	var gotAuth, gotModel string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req struct{ Model string }
		_ = json.NewDecoder(r.Body).Decode(&req)
		gotAuth, gotModel = r.Header.Get("Authorization"), req.Model
		if r.URL.Path != "/v1/chat/completions" {
			t.Errorf("path %s", r.URL.Path)
		}
		_, _ = w.Write([]byte(`{"choices":[{"message":{"content":"Hello, nice to meet you."}}]}`))
	}))
	defer srv.Close()
	listenOn(t, strings.TrimPrefix(srv.URL, "http://"))
	out, err := runConnectOut("opencode", "--test")
	if err != nil {
		t.Fatal(err)
	}
	key, err := os.ReadFile(f.keys.KeyPath("opencode"))
	if err != nil {
		t.Fatal(err)
	}
	if gotAuth != "Bearer "+strings.TrimSpace(string(key)) || gotModel != "z" {
		t.Fatalf("request: auth %q, model %q", gotAuth, gotModel)
	}
	if !strings.Contains(out, `  test:  z answered "Hello, nice to meet you." in `) {
		t.Fatalf("output:\n%s", out)
	}
}

// A model that thinks first may end on its reasoning alone; --test shows that rather than an empty answer.
func TestConnectTestShowsTheReasoningOfAModelThatOnlyThought(t *testing.T) {
	newConnectFixture(t, []string{"opencode"}, nil, nil)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte(`{"choices":[{"message":{"content":"","reasoning_content":"The user wants five words."}}]}`))
	}))
	defer srv.Close()
	listenOn(t, strings.TrimPrefix(srv.URL, "http://"))
	out, err := runConnectOut("opencode", "--test")
	if err != nil || !strings.Contains(out, `  test:  z answered "The user wants five words." in `) {
		t.Fatalf("err = %v, output:\n%s", err, out)
	}
}

// An endpoint that refuses the request fails the Harness, with its reason.
func TestConnectTestReportsARefusal(t *testing.T) {
	newConnectFixture(t, []string{"omp"}, nil, nil)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		http.Error(w, `{"error":"card contested"}`, http.StatusConflict)
	}))
	defer srv.Close()
	listenOn(t, strings.TrimPrefix(srv.URL, "http://"))
	out, err := runConnectOut("omp", "--test")
	if err == nil || !strings.Contains(out, "test:  failed after") || !strings.Contains(out, "card contested") ||
		!strings.Contains(out, "omp: connected, but the test request failed") {
		t.Fatalf("err = %v, output:\n%s", err, out)
	}
}

// other makes a key and prints the base URL, the key file and a curl that reads it; it writes no Harness config.
func TestConnectOtherPrintsTheURLTheKeyAndACurl(t *testing.T) {
	f := newConnectFixture(t, nil, nil, nil)
	out, err := runConnectOut("other")
	if err != nil {
		t.Fatal(err)
	}
	keyPath := f.keys.KeyPath("other")
	for _, want := range []string{"other: Client other\n", "  base URL: http://127.0.0.1:7700/v1\n", "  key file: " + keyPath + "\n",
		`curl http://127.0.0.1:7700/v1/chat/completions -H "Authorization: Bearer $(cat ` + keyPath + `)"`, `"model":"z"`} {
		if !strings.Contains(out, want) {
			t.Errorf("output lacks %q:\n%s", want, out)
		}
	}
	if _, err := os.Stat(keyPath); err != nil {
		t.Fatal(err)
	}
}

func TestConnectJSONListsEachHarness(t *testing.T) {
	newConnectFixture(t, []string{"codex"}, nil, nil)
	jsonOut = true
	defer func() { jsonOut = false }()
	out, err := runConnectOut("codex", "pi")
	if err != nil {
		t.Fatal(err)
	}
	var got []connectResult
	if err := json.Unmarshal([]byte(out), &got); err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	if len(got) != 2 || got[1].Harness != "codex" || got[1].Status != "connected" || got[1].Start != "codex --profile vesta" ||
		got[0].Harness != "pi" || got[0].Status != "skipped" || got[0].Install == "" {
		t.Fatalf("%+v", got)
	}
}

func TestConnectRefusesWhatItDoesNotKnow(t *testing.T) {
	for _, args := range [][]string{{"vim"}, {"--all", "omp"}, {"--nope"}} {
		if _, err := runConnectOut(args...); !errors.Is(err, errUsage) {
			t.Errorf("connect %v: err = %v, want a usage error", args, err)
		}
	}
}

// The Get started card lists every Harness of connect and `other`: found when its program is on PATH, connected when a
// Client of that Harness holds a key.
func TestStartTools(t *testing.T) {
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	keys, err := clients.OpenKeys(config.ConfigDir())
	if err != nil {
		t.Fatal(err)
	}
	if _, err := keys.Add("omp", "omp"); err != nil {
		t.Fatal(err)
	}
	if _, err := keys.Add("other", "other"); err != nil {
		t.Fatal(err)
	}
	prev := lookPath
	t.Cleanup(func() { lookPath = prev })
	lookPath = func(bin string) (string, error) {
		if bin == "omp" || bin == "claude" {
			return "/bin/" + bin, nil
		}
		return "", exec.ErrNotFound
	}
	got := map[string]control.StartTool{}
	for _, tool := range startTools() {
		got[tool.Harness] = tool
	}
	if len(got) != len(connectHarnesses)+1 {
		t.Fatalf("%d tools, want every Harness and other: %v", len(got), got)
	}
	for name, want := range map[string]control.StartTool{
		"omp":         {Harness: "omp", Found: true, Connected: true, Command: "vesta connect omp"},
		"claude-code": {Harness: "claude-code", Found: true, Command: "vesta connect claude-code"},
		"codex":       {Harness: "codex", Command: "vesta connect codex"},
		"other":       {Harness: "other", Found: true, Connected: true, Command: "vesta connect other"},
	} {
		if got[name] != want {
			t.Errorf("%s = %+v, want %+v", name, got[name], want)
		}
	}
}
