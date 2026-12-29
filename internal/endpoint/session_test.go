package endpoint

import (
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/vestahq/vesta/internal/telemetry"
)

// ask sends one chat request for model with key and the headers h, and returns the answer's status.
func (h *harness) ask(key, model string, header map[string]string) int {
	req := httptest.NewRequest(http.MethodPost, "/v1/chat/completions", strings.NewReader(`{"model":"`+model+`","messages":[]}`))
	req.Header.Set("Authorization", "Bearer "+key)
	for k, v := range header {
		req.Header.Set(k, v)
	}
	rr := httptest.NewRecorder()
	h.srv.Handler().ServeHTTP(rr, req)
	return rr.Code
}

func (h *harness) declare(t *testing.T, key, body string) {
	t.Helper()
	if rr := h.do(http.MethodPost, "/v1/vesta/session", "Bearer "+key, body); rr.Code != http.StatusNoContent {
		t.Fatalf("POST /v1/vesta/session %s: %d %s", body, rr.Code, rr.Body)
	}
}

const folder = "/home/me/src/ñu 100%"

// A request is placed in the folder its own session declared, and in none when that session declared nothing: not in the
// one of another session, nor of another Client that uses the same id.
func TestARequestIsPlacedInTheFolderItsSessionDeclared(t *testing.T) {
	var engine http.Header
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		engine = r.Header.Clone()
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, oaiReply)
	}))
	defer ts.Close()
	h := newHarnessWith(ts.URL, nil)
	h.declare(t, "key-omp", `{"session":"s-1","cwd":"`+folder+`"}`)
	h.declare(t, "key-peer", `{"session":"s-9","cwd":"/elsewhere"}`)

	for _, c := range []struct {
		name         string
		header       map[string]string
		session, cwd string
	}{
		{"its session", map[string]string{"X-Session-Id": "s-1"}, "s-1", folder},
		{"a side turn of it", map[string]string{"X-Session-Id": "s-1:side:160713f1"}, "s-1", folder},
		{"a session that declared nothing", map[string]string{"X-Session-Id": "s-2"}, "s-2", ""},
		{"another Client's session", map[string]string{"X-Session-Id": "s-9"}, "s-9", ""},
		{"no session", nil, "", ""},
		{"an id too long to keep", map[string]string{"X-Session-Id": strings.Repeat("x", 201)}, "", ""},
		{"a peer's headers from a Client that is none", map[string]string{sessionHeader: "s-1", cwdHeader: "/etc"}, "", ""},
	} {
		h.rec.reqs = nil
		if code := h.ask("key-omp", "inkling", c.header); code != http.StatusOK || len(h.rec.reqs) != 1 {
			t.Fatalf("%s: %d with %d records", c.name, code, len(h.rec.reqs))
		}
		if q := h.rec.reqs[0]; q.Session != c.session || q.Cwd != c.cwd {
			t.Errorf("%s: recorded in %q, %q; want %q, %q", c.name, q.Session, q.Cwd, c.session, c.cwd)
		}
		if engine.Get(sessionHeader) != "" || engine.Get(cwdHeader) != "" {
			t.Errorf("%s: the engine was told %v", c.name, engine)
		}
	}
}

// The folder goes with a request forwarded to a peer, which records it as the forwarding Host knows it, whatever bytes
// are in its name; the caller cannot name one itself.
func TestTheSessionAndFolderGoWithAForwardedRequest(t *testing.T) {
	ts, got := peerEndpoint(t, func(w http.ResponseWriter) { _, _ = io.WriteString(w, `{"choices":[]}`) })
	h := newHarnessWith("http://unused", cubeFleet(ts.URL, true))
	h.declare(t, "key-omp", `{"session":"s-1","cwd":"`+folder+`"}`)
	h.ask("key-omp", "elsewhere", map[string]string{"X-Session-Id": "s-1:side:1"})
	sent := <-got
	h.ask("key-omp", "elsewhere", map[string]string{"X-Session-Id": "s-2", cwdHeader: "/etc"})
	if p := <-got; p.session != "s-2" || p.cwd != "" {
		t.Fatalf("peer was told %q, %q for a session that declared nothing", p.session, p.cwd)
	}

	var seen map[string]any
	peer := newHarnessWith(upstreamEngine(t, oaiReply, &seen).URL, nil)
	peer.ask("key-peer", "inkling", map[string]string{originHeader: "omp", sessionHeader: sent.session, cwdHeader: sent.cwd})
	if q := peer.rec.reqs[0]; q.Client != "peer-vicuna/omp" || q.Session != "s-1" || q.Cwd != folder {
		t.Fatalf("peer recorded %q in %q, %q; want s-1 in %q", q.Client, q.Session, q.Cwd, folder)
	}
	peer.ask("key-peer", "inkling", map[string]string{originHeader: "omp", "X-Session-Id": "s-1"}) // from a Host on an older vesta
	if q := peer.rec.reqs[1]; q.Session != "" || q.Cwd != "" {
		t.Fatalf("a peer that says nothing was placed in %q, %q", q.Session, q.Cwd)
	}
}

func TestSessionRouteRefusesWhatItCannotKeep(t *testing.T) {
	h := newHarnessWith("http://unused", nil)
	long := strings.Repeat("x", 4097)
	for _, body := range []string{``, `[]`, `{"session":"s"}`, `{"cwd":"/a"}`, `{"session":"s","cwd":"` + long + `"}`, `{"session":"` + long + `","cwd":"/a"}`} {
		if rr := h.do(http.MethodPost, "/v1/vesta/session", "Bearer key-omp", body); rr.Code != http.StatusBadRequest {
			t.Errorf("%.40q: %d, want 400", body, rr.Code)
		}
	}
	if rr := h.do(http.MethodPost, "/v1/vesta/session", "", `{"session":"s","cwd":"/a"}`); rr.Code != http.StatusUnauthorized {
		t.Errorf("without a key: %d, want 401", rr.Code)
	}
	if len(h.rec.cwds) != 0 {
		t.Errorf("kept %v", h.rec.cwds)
	}
}

// A call reported to a Provider declares its session as well, and its record says where it came from.
func TestAReportPlacesItsSession(t *testing.T) {
	var seen map[string]any
	h := newHarnessWith(upstreamEngine(t, oaiReply, &seen).URL, nil)
	body := `{"model":"anthropic/opus","outcome":"ok","session":"s-1","cwd":"/src/a"}`
	if rr := h.do(http.MethodPost, "/v1/vesta/report", "Bearer key-omp", body); rr.Code != http.StatusNoContent {
		t.Fatalf("%d %s", rr.Code, rr.Body)
	}
	h.ask("key-omp", "inkling", map[string]string{"X-Session-Id": "s-1"})
	if len(h.rec.reqs) != 2 {
		t.Fatalf("%d records, want the reported call and the request", len(h.rec.reqs))
	}
	for i, q := range h.rec.reqs {
		if (telemetry.Request{Session: q.Session, Cwd: q.Cwd}) != (telemetry.Request{Session: "s-1", Cwd: "/src/a"}) {
			t.Errorf("record %d is in %q, %q", i, q.Session, q.Cwd)
		}
	}
}
