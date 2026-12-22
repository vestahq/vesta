package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"path/filepath"
	"strings"
	"testing"

	"github.com/vestahq/vesta/internal/clients"
)

func TestParseAddArgs(t *testing.T) {
	name, harness, err := parseAddArgs([]string{"omp", "--harness", "omp"})
	if err != nil || name != "omp" || harness != "omp" {
		t.Fatalf("parseAddArgs = %q, %q, %v", name, harness, err)
	}
	if _, _, err := parseAddArgs([]string{"omp"}); err == nil {
		t.Fatal("missing --harness accepted")
	}
	if _, _, err := parseAddArgs([]string{"--harness", "omp"}); err == nil {
		t.Fatal("missing NAME accepted")
	}
}

func TestWriteFindingsEndsWithTheSummary(t *testing.T) {
	var buf bytes.Buffer
	writeFindings(&buf, []clients.Finding{
		{Level: "ok", Harness: "omp", Message: "up to date"},
		{Level: "error", Harness: "claude-code", Message: "settings missing"},
	})
	want := fmt.Sprintf("%-5s %-11s %s\n", "ok", "omp", "up to date") +
		fmt.Sprintf("%-5s %-11s %s\n", "error", "claude-code", "settings missing") +
		"1 ok, 0 warn, 1 error\n"
	if buf.String() != want {
		t.Fatalf("output %q, want %q", buf.String(), want)
	}
}

func TestWriteFindingsGroupsByClientAndPrintsEachEndpointOnce(t *testing.T) {
	var buf bytes.Buffer
	writeFindings(&buf, []clients.Finding{
		{Level: "ok", Harness: "omp", Client: "omp", Message: "vesta matches the host config"},
		{Level: "ok", Harness: "omp", Client: "omp", Host: "alpaca", Message: "endpoint answers at http://127.0.0.1:7700/v1"},
		{Level: "warn", Harness: "pi", Client: "pi", Message: "settings.json default uses vesta/gone, which vesta does not serve"},
		{Level: "ok", Harness: "pi", Client: "pi", Host: "alpaca", Message: "endpoint answers at http://127.0.0.1:7700/v1"},
		{Level: "error", Harness: "codex", Client: "codex", Host: "alpaca", Message: "endpoint unreachable: refused"},
		{Level: "warn", Harness: "clients", Host: "alpaca", Message: "default alias x is not served"},
	})
	want := `host alpaca
  ok    endpoint answers at http://127.0.0.1:7700/v1
  warn  default alias x is not served
client omp (omp)
  ok    vesta matches the host config
client pi (pi)
  warn  settings.json default uses vesta/gone, which vesta does not serve
client codex (codex)
  error endpoint unreachable: refused
2 ok, 2 warn, 1 error
`
	if buf.String() != want {
		t.Fatalf("output:\n%s\nwant:\n%s", buf.String(), want)
	}
}

func TestParseAddArgsRejectsUnknownHarness(t *testing.T) {
	_, _, err := parseAddArgs([]string{"x", "--harness", "vim"})
	if !errors.Is(err, errUsage) {
		t.Fatalf("unknown harness: err = %v, want usage error", err)
	}
}

func TestClientsAddWarnsWhenTokenUnreadable(t *testing.T) {
	keyPath := filepath.Join(t.TempDir(), "missing.key")
	fakeControl(t, map[string]http.HandlerFunc{
		"POST /clients": func(w http.ResponseWriter, _ *http.Request) {
			_ = json.NewEncoder(w).Encode(map[string]string{"name": "omp", "key_path": keyPath})
		},
	})
	var out bytes.Buffer
	if err := clientsAdd([]string{"omp", "--harness", "omp"}, &out); err != nil {
		t.Fatalf("clientsAdd = %v; want success with a warning", err)
	}
	if want := "could not read token; it is in " + keyPath; !strings.Contains(out.String(), want) {
		t.Fatalf("output %q lacks %q", out.String(), want)
	}
}

func TestParseAddArgsRejectsWeb(t *testing.T) {
	_, _, err := parseAddArgs([]string{"deck", "--harness", "web"})
	if !errors.Is(err, errUsage) {
		t.Fatalf("err = %v, want errUsage", err)
	}
}

func TestClientsRmRemovesClient(t *testing.T) {
	fakeControl(t, map[string]http.HandlerFunc{
		"DELETE /clients/omp-laptop": func(w http.ResponseWriter, r *http.Request) {
			w.WriteHeader(http.StatusNoContent)
		},
	})
	var out bytes.Buffer
	if err := clientsRm([]string{"omp-laptop"}, &out); err != nil {
		t.Fatal(err)
	}
	if out.String() != "removed omp-laptop\n" {
		t.Fatalf("output = %q", out.String())
	}
}

// A daemon that names the files still holding the key makes rm list them; --json carries them as named_in.
func TestClientsRmListsFilesThatStillNameTheKey(t *testing.T) {
	fakeControl(t, map[string]http.HandlerFunc{
		"DELETE /clients/omp": func(w http.ResponseWriter, r *http.Request) {
			fmt.Fprint(w, `{"removed":"omp","named_in":["/h/.omp/agent/models.yml","/h/.omp/agent/extensions/vesta.ts"]}`)
		},
	})
	var out bytes.Buffer
	if err := clientsRm([]string{"omp"}, &out); err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"removed omp\n", "warn: ", "  /h/.omp/agent/models.yml\n", "  /h/.omp/agent/extensions/vesta.ts\n"} {
		if !strings.Contains(out.String(), want) {
			t.Fatalf("output lacks %q:\n%s", want, out.String())
		}
	}

	jsonOut = true
	t.Cleanup(func() { jsonOut = false })
	out.Reset()
	if err := clientsRm([]string{"omp"}, &out); err != nil {
		t.Fatal(err)
	}
	var got struct {
		Removed string   `json:"removed"`
		NamedIn []string `json:"named_in"`
	}
	if err := json.Unmarshal(out.Bytes(), &got); err != nil || got.Removed != "omp" || len(got.NamedIn) != 2 {
		t.Fatalf("json = %s, %v", out.String(), err)
	}
}

// A web client removed on the Fleet says which Hosts removed it and which could not be asked, and where to run rm.
func TestClientsRmSaysWhatEachPeerAnswered(t *testing.T) {
	fakeControl(t, map[string]http.HandlerFunc{
		"DELETE /clients/laptop": func(w http.ResponseWriter, r *http.Request) {
			fmt.Fprint(w, `{"removed":"laptop","named_in":[],"peers":[`+
				`{"host":"kelymaster","removed":true},{"host":"vicuna","removed":false},`+
				`{"host":"guanaco","removed":false,"error":"guanaco did not answer: refused"}]}`)
		},
	})
	var out bytes.Buffer
	if err := clientsRm([]string{"laptop"}, &out); err != nil {
		t.Fatal(err)
	}
	want := "removed laptop\nremoved laptop on kelymaster\nwarn: guanaco did not answer: refused\n  if laptop was paired there, run vesta clients rm laptop on it\n"
	if out.String() != want {
		t.Fatalf("output = %q, want %q", out.String(), want)
	}
}

func TestClientsRmReportsMissingClient(t *testing.T) {
	fakeControl(t, map[string]http.HandlerFunc{
		"DELETE /clients/nobody": func(w http.ResponseWriter, r *http.Request) {
			w.WriteHeader(http.StatusNotFound)
			fmt.Fprint(w, `{"error":"client not found"}`)
		},
	})
	var out bytes.Buffer
	err := clientsRm([]string{"nobody"}, &out)
	if err == nil || !strings.Contains(err.Error(), "client not found") {
		t.Fatalf("err = %v, want the server's not-found message", err)
	}
}

func TestClientsRmNeedsOneName(t *testing.T) {
	var out bytes.Buffer
	if err := clientsRm(nil, &out); !errors.Is(err, errUsage) {
		t.Fatalf("err = %v, want errUsage", err)
	}
}

func TestParseAddArgsRejectsPeer(t *testing.T) {
	_, _, err := parseAddArgs([]string{"peer-x", "--harness", "peer"})
	if !errors.Is(err, errUsage) || !strings.Contains(err.Error(), "vesta host add") {
		t.Fatalf("err = %v, want a usage error pointing at vesta host add", err)
	}
}

func TestClientsCheckJSONIsOKAndFindings(t *testing.T) {
	t.Cleanup(func() { jsonOut = false })
	fakeControl(t, map[string]http.HandlerFunc{
		"GET /clients/check": func(w http.ResponseWriter, _ *http.Request) {
			_ = json.NewEncoder(w).Encode([]clients.Finding{
				{Level: "ok", Harness: "omp", Client: "omp", Message: "up to date"},
				{Level: "error", Harness: "pi", Client: "pi", Message: "settings missing"},
			})
		},
	})
	var out, errb bytes.Buffer
	err := run([]string{"clients", "check", "--json"}, &out, &errb)
	if err == nil || err.Error() != "clients check: 1 error" {
		t.Fatalf("err = %v, want %q", err, "clients check: 1 error")
	}
	var rep struct {
		OK       bool              `json:"ok"`
		Findings []clients.Finding `json:"findings"`
	}
	if err := json.Unmarshal(out.Bytes(), &rep); err != nil || rep.OK || len(rep.Findings) != 2 || rep.Findings[1].Message != "settings missing" {
		t.Fatalf("output %q: %+v, %v; want ok false and both findings", out.String(), rep, err)
	}
}
