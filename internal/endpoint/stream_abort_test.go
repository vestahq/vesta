package endpoint

import (
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/vestahq/vesta/internal/telemetry"
)

// lockedRecorder is a recorder a real server's handler goroutine and the test may both touch.
type lockedRecorder struct {
	mu   sync.Mutex
	reqs []telemetry.Request
}

func (r *lockedRecorder) AddRequest(q telemetry.Request) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.reqs = append(r.reqs, q)
	return nil
}

func (r *lockedRecorder) AddStep(telemetry.Step) error { return nil }

func (r *lockedRecorder) SetSession(_, _, _ string, _ time.Time) error { return nil }

func (r *lockedRecorder) SessionCwd(_, _ string) (string, error) { return "", nil }

func (r *lockedRecorder) all() []telemetry.Request {
	r.mu.Lock()
	defer r.mu.Unlock()
	return append([]telemetry.Request(nil), r.reqs...)
}

// waitFor returns the rows once there are n of them. A handler records after it has written the reply, so a client
// that has read the whole reply may look before the row exists; it gives up after 5 s and returns what it has.
func (r *lockedRecorder) waitFor(t *testing.T, n int) []telemetry.Request {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for {
		if rows := r.all(); len(rows) >= n || time.Now().After(deadline) {
			return rows
		}
		time.Sleep(time.Millisecond)
	}
}

// cutStream is a server that writes one SSE event and then drops the connection without ending the chunked body.
func cutStream(t *testing.T) *httptest.Server {
	t.Helper()
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.Copy(io.Discard, r.Body)
		w.Header().Set("Content-Type", "text/event-stream")
		_, _ = io.WriteString(w, "data: {\"n\":1}\n\n")
		w.(http.Flusher).Flush()
		conn, _, err := w.(http.Hijacker).Hijack()
		if err != nil {
			t.Errorf("hijack: %v", err)
			return
		}
		_ = conn.Close()
	}))
	t.Cleanup(ts.Close)
	return ts
}

// serve puts h's endpoint on a real listener, with a recorder safe to read while it runs.
func serve(t *testing.T, h *harness) (*httptest.Server, *lockedRecorder) {
	t.Helper()
	rec := &lockedRecorder{}
	h.srv.deps.Store = rec
	ts := httptest.NewServer(h.srv.Handler())
	t.Cleanup(ts.Close)
	return ts, rec
}

func post(t *testing.T, base, body string) *http.Response {
	t.Helper()
	req, err := http.NewRequest(http.MethodPost, base+"/v1/chat/completions", strings.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Authorization", "Bearer key-omp")
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("post: %v", err)
	}
	t.Cleanup(func() { res.Body.Close() })
	return res
}

func TestEngineThatCutsTheStreamBreaksTheClientsReply(t *testing.T) {
	engine := cutStream(t)
	ts, rec := serve(t, newHarness(engine.URL))
	res := post(t, ts.URL, `{"model":"inkling","stream":true,"messages":[]}`)
	b, err := io.ReadAll(res.Body)
	if err == nil {
		t.Fatalf("the client read a clean end of %q after the engine cut the stream", b)
	}
	if !strings.Contains(string(b), `"n":1`) {
		t.Errorf("event before the cut lost: %q", b)
	}
	got := rec.all()
	if len(got) != 1 || got[0].Outcome != "error" || got[0].Status != http.StatusOK {
		t.Fatalf("telemetry %+v, want one 200 row with outcome error", got)
	}
}

func TestPeerThatCutsTheStreamBreaksTheClientsReply(t *testing.T) {
	peer := cutStream(t)
	ts, _ := serve(t, newHarnessWith("http://unused", cubeFleet(peer.URL, true)))
	res := post(t, ts.URL, `{"model":"elsewhere","stream":true,"messages":[]}`)
	b, err := io.ReadAll(res.Body)
	if err == nil {
		t.Fatalf("the client read a clean end of %q after the peer cut the stream", b)
	}
	if !strings.Contains(string(b), `"n":1`) {
		t.Errorf("event before the cut lost: %q", b)
	}
}

func TestDownPeerIsMarkedAnsweredAtOnceAndRecorded(t *testing.T) {
	gone := httptest.NewServer(http.NotFoundHandler())
	url := gone.URL
	gone.Close() // nothing listens there any more
	h := newHarnessWith("http://unused", cubeFleet(url, true))
	ts, rec := serve(t, h)

	first := post(t, ts.URL, `{"model":"elsewhere","messages":[]}`)
	b1, _ := io.ReadAll(first.Body)
	if first.StatusCode != http.StatusServiceUnavailable || !strings.Contains(string(b1), "host vicuna is unreachable: ") {
		t.Fatalf("first: %d %s", first.StatusCode, b1)
	}
	if !h.srv.peers.Down("vicuna") {
		t.Fatal("an unreachable peer is not marked down")
	}

	// The peer is up again, yet it is not asked while it is marked down.
	hits := 0
	back := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { hits++ }))
	t.Cleanup(back.Close)
	h.srv.deps.Fleet = cubeFleet(back.URL, true)
	second := post(t, ts.URL, `{"model":"elsewhere","messages":[]}`)
	b2, _ := io.ReadAll(second.Body)
	if second.StatusCode != http.StatusServiceUnavailable || second.Header.Get("Retry-After") != "30" ||
		!strings.Contains(string(b2), "host vicuna is unreachable: down, not asked again yet") {
		t.Fatalf("second: %d %s", second.StatusCode, b2)
	}
	if hits != 0 {
		t.Fatalf("a down peer was dialed %d times", hits)
	}

	rows := rec.all()
	if len(rows) != 2 {
		t.Fatalf("%d telemetry rows, want 2", len(rows))
	}
	for _, q := range rows {
		if q.Status != http.StatusServiceUnavailable || q.Outcome != "error" || q.Client != "omp" || q.API != "chat" {
			t.Errorf("row %+v", q)
		}
	}
}
