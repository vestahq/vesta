package endpoint

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/vestahq/vesta/internal/clients"
	"github.com/vestahq/vesta/internal/config"
	"github.com/vestahq/vesta/internal/cookbook"
	"github.com/vestahq/vesta/internal/deploy"
	"github.com/vestahq/vesta/internal/duration"
	"github.com/vestahq/vesta/internal/fit"
	"github.com/vestahq/vesta/internal/telemetry"
)

type fakeKeys map[string]clients.Client

func (k fakeKeys) Lookup(token string) (clients.Client, bool) {
	c, ok := k[token]
	return c, ok
}

func (k fakeKeys) List() []clients.Client {
	var out []clients.Client
	for _, c := range k {
		out = append(out, c)
	}
	return out
}

type fakeManager struct {
	status    deploy.Status
	err       error             // every Acquire after failFirst fails with it
	failFirst []error           // the first Acquires fail with these, in order
	active    deploy.Status     // what Active reports; Name "" is none
	delay     time.Duration     // Acquire waits this long, or until ctx is done
	orderWait map[string]string // recipe -> what OrderWait says
	calls     []string
	held      atomic.Int32 // Acquires not yet released
	shared    bool         // what SharedDuring reports: a Group's other member held the card meanwhile
}

func (m *fakeManager) Acquire(ctx context.Context, name string, cause deploy.Cause) (deploy.Status, func(), error) {
	m.calls = append(m.calls, name+" "+string(cause))
	if len(m.failFirst) > 0 {
		err := m.failFirst[0]
		m.failFirst = m.failFirst[1:]
		return deploy.Status{}, func() {}, err
	}
	if m.delay > 0 {
		select {
		case <-time.After(m.delay):
		case <-ctx.Done():
			return deploy.Status{}, func() {}, ctx.Err()
		}
	}
	if m.err != nil {
		return m.status, func() {}, m.err
	}
	m.held.Add(1)
	return m.status, sync.OnceFunc(func() { m.held.Add(-1) }), nil
}

// AcquireInOrder is Acquire with " in order" after the call it records, refused as the Manager would while orderWait has a
// reason for the recipe.
func (m *fakeManager) AcquireInOrder(ctx context.Context, name string, cause deploy.Cause) (deploy.Status, func(), error) {
	return m.Acquire(ctx, name, cause+" in order")
}

func (m *fakeManager) OrderWait(r cookbook.Recipe, others bool) string { return m.orderWait[r.ID] }

func (m *fakeManager) Active() (deploy.Status, bool) { return m.active, m.active.Name != "" }

func (m *fakeManager) Loaded() []deploy.Status {
	if m.active.Name == "" {
		return nil
	}
	return []deploy.Status{m.active}
}

func (m *fakeManager) SharedDuring(from, to time.Time) bool { return m.shared }

type fakeRecorder struct {
	reqs  []telemetry.Request
	steps []telemetry.Step
	cwds  map[[2]string]string // Client and session -> folder
}

func (r *fakeRecorder) SetSession(client, session, cwd string, _ time.Time) error {
	if r.cwds == nil {
		r.cwds = map[[2]string]string{}
	}
	r.cwds[[2]string{client, session}] = cwd
	return nil
}

func (r *fakeRecorder) SessionCwd(client, session string) (string, error) {
	return r.cwds[[2]string{client, session}], nil
}

func (r *fakeRecorder) AddStep(x telemetry.Step) error {
	r.steps = append(r.steps, x)
	return nil
}

func (r *fakeRecorder) AddRequest(q telemetry.Request) error {
	r.reqs = append(r.reqs, q)
	return nil
}

const (
	idBasalt = "rtx-5090-32gb/inkling-2-mini.basalt.256k"
	idCoder  = "rtx-5090-32gb/inkling-2-mini-3d-coder.llama.cpp.64k"
	idOther  = "other-card/x.y"
)

func testCatalog() *cookbook.Catalog {
	return &cookbook.Catalog{
		Recipes: []cookbook.Recipe{
			{ID: idBasalt, Card: "rtx-5090-32gb", Engine: "basalt@0123456789ab"},
			{ID: idCoder, Card: "rtx-5090-32gb", Engine: "llamacpp-inkling@89abcdef0123"},
			{ID: idOther, Card: "other-card", Engine: "basalt@0123456789ab"},
		},
		Launches: map[string]cookbook.Launch{
			"basalt":           {ID: "basalt", Engine: "basalt"},
			"llamacpp-inkling": {ID: "llamacpp-inkling", Engine: "llama.cpp"},
		},
		Aliases: map[string]string{
			"inkling":   idBasalt,
			"coder-3d":  idCoder,
			"elsewhere": idOther,
		},
		Dialects: map[string]string{
			"basalt":           "basalt",
			"llamacpp-inkling": "llamacpp-inkling",
		},
	}
}

func testHost() config.Host {
	return config.Host{Name: "gpu-a", Cards: []string{"rtx-5090-32gb"}}
}

type harness struct {
	srv  *Server
	mgr  *fakeManager
	rec  *fakeRecorder
	stop chan struct{} // closed to begin shutdown
}

func newHarness(upstream string) *harness { return newHarnessWith(upstream, nil) }

// newHarnessWith is newHarness with fl as the fleet. Its keys hold "key-omp" (omp), "key-web" (a paired browser) and
// "key-peer" (peer-vicuna, a peer Host's client).
func newHarnessWith(upstream string, fl Fleet) *harness {
	mgr := &fakeManager{status: deploy.Status{
		Name:   "inkling-2-mini.basalt.256k",
		Recipe: idBasalt,
		State:  deploy.Ready,
		URL:    upstream,
		Served: "served-inkling",
	}}
	rec := &fakeRecorder{}
	stop := make(chan struct{})
	srv := New(Deps{
		Host:    testHost(),
		Catalog: cookbook.NewLive(testCatalog()),
		Manager: mgr,
		Keys: fakeKeys{
			"key-omp":  {Name: "omp", Harness: "omp"},
			"key-web":  {Name: "deck", Harness: "web"},
			"key-peer": {Name: "peer-vicuna", Harness: "peer"},
		},
		Store:    rec,
		Fleet:    fl,
		Stopping: stop,
	})
	return &harness{srv: srv, mgr: mgr, rec: rec, stop: stop}
}

func (h *harness) do(method, path, auth, body string) *httptest.ResponseRecorder {
	req := httptest.NewRequest(method, path, strings.NewReader(body))
	if auth != "" {
		req.Header.Set("Authorization", auth)
	}
	rr := httptest.NewRecorder()
	h.srv.Handler().ServeHTTP(rr, req)
	return rr
}

func TestAuthRejectsMissingAndUnknownKeys(t *testing.T) {
	h := newHarness("http://unused")
	for _, auth := range []string{"", "Bearer nope", "Bearer "} {
		rr := h.do("GET", "/v1/models", auth, "")
		if rr.Code != http.StatusUnauthorized {
			t.Fatalf("auth %q: code = %d, want 401", auth, rr.Code)
		}
	}
}

func TestAuthAcceptsBearerAndXAPIKey(t *testing.T) {
	h := newHarness("http://unused")
	if rr := h.do("GET", "/v1/models", "Bearer key-omp", ""); rr.Code != http.StatusOK {
		t.Fatalf("bearer: code = %d, want 200", rr.Code)
	}
	req := httptest.NewRequest("GET", "/v1/models", nil)
	req.Header.Set("x-api-key", "key-omp")
	rr := httptest.NewRecorder()
	h.srv.Handler().ServeHTTP(rr, req)
	if rr.Code != http.StatusOK {
		t.Fatalf("x-api-key: code = %d, want 200", rr.Code)
	}
}

func TestModelsListsAliasesOnHostCards(t *testing.T) {
	h := newHarness("http://unused")
	rr := h.do("GET", "/v1/models", "Bearer key-omp", "")
	var got struct {
		Object string `json:"object"`
		Data   []struct {
			ID      string `json:"id"`
			Object  string `json:"object"`
			OwnedBy string `json:"owned_by"`
		} `json:"data"`
	}
	if err := json.Unmarshal(rr.Body.Bytes(), &got); err != nil {
		t.Fatalf("decode: %v; body %s", err, rr.Body.String())
	}
	if got.Object != "list" {
		t.Fatalf("object = %q, want list", got.Object)
	}
	var ids []string
	for _, m := range got.Data {
		if m.Object != "model" || m.OwnedBy != "gpu-a" {
			t.Fatalf("bad entry %+v", m)
		}
		ids = append(ids, m.ID)
	}
	if want := []string{"coder-3d", "inkling"}; !reflect.DeepEqual(ids, want) {
		t.Fatalf("ids = %v, want %v (elsewhere is on another card and must be absent)", ids, want)
	}
}

// wantError checks an error response: its status and its exact JSON body.
func wantError(t *testing.T, rr *httptest.ResponseRecorder, status int, want string) {
	t.Helper()
	if rr.Code != status {
		t.Fatalf("code = %d, want %d; body %s", rr.Code, status, rr.Body.String())
	}
	var got, wantV any
	if err := json.Unmarshal(rr.Body.Bytes(), &got); err != nil {
		t.Fatalf("body %q is not JSON: %v", rr.Body.String(), err)
	}
	if err := json.Unmarshal([]byte(want), &wantV); err != nil {
		t.Fatal(err)
	}
	// An Anthropic-shaped error also names the request, as the reply's Request-Id header does.
	if m, ok := got.(map[string]any); ok && m["type"] == "error" {
		if id, _ := m["request_id"].(string); id == "" || id != rr.Header().Get("Request-Id") {
			t.Fatalf("body %s: request_id is not the Request-Id header %q", rr.Body.String(), rr.Header().Get("Request-Id"))
		}
		delete(m, "request_id")
	}
	if !reflect.DeepEqual(got, wantV) {
		t.Fatalf("body = %s, want %s", rr.Body.String(), want)
	}
}

func TestErrorBodiesUseTheCallersAPIShape(t *testing.T) {
	h := newHarness("http://unused")
	cases := []struct {
		name, path, auth, body string
		status                 int
		want                   string
	}{
		{"openai no key", "/v1/chat/completions", "", `{}`, 401,
			`{"error":{"message":"missing API key","type":"authentication_error","param":null,"code":null}}`},
		{"anthropic no key", "/v1/messages", "", `{}`, 401,
			`{"type":"error","error":{"type":"authentication_error","message":"missing API key"}}`},
		{"openai bad body", "/v1/chat/completions", "Bearer key-omp", `[1]`, 400,
			`{"error":{"message":"body must be a JSON object","type":"invalid_request_error","param":null,"code":null}}`},
		{"anthropic bad body", "/v1/messages", "Bearer key-omp", `[1]`, 400,
			`{"type":"error","error":{"type":"invalid_request_error","message":"body must be a JSON object"}}`},
		{"openai unknown model", "/v1/chat/completions", "Bearer key-omp", `{"model":"nope"}`, 404,
			`{"error":{"message":"unknown model \"nope\"","type":"not_found_error","param":null,"code":"model_not_found"}}`},
		{"anthropic unknown model", "/v1/messages", "Bearer key-omp", `{"model":"nope"}`, 404,
			`{"type":"error","error":{"type":"not_found_error","message":"unknown model \"nope\""}}`},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			wantError(t, h.do("POST", c.path, c.auth, c.body), c.status, c.want)
		})
	}
}

// TestEnsureFailureIsRetryableAndShaped: a Deployment that cannot start is a 503 the client may retry.
func TestEnsureFailureIsRetryableAndShaped(t *testing.T) {
	cases := []struct {
		name, path string
		err        error
		retry      string
		anthropic  bool
	}{
		{"openai plain", "/v1/chat/completions", errors.New("boom"), "5", false},
		{"anthropic plain", "/v1/messages", errors.New("boom"), "5", true},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			h := newHarness("http://unused")
			h.mgr.err = c.err
			rr := h.do("POST", c.path, "Bearer key-omp", `{"model":"inkling","max_tokens":8,"messages":[]}`)
			if got := rr.Header().Get("Retry-After"); got != c.retry {
				t.Fatalf("Retry-After = %q, want %q", got, c.retry)
			}
			want := fmt.Sprintf(`{"error":{"message":%q,"type":"service_unavailable_error","param":null,"code":null}}`, c.err.Error())
			if c.anthropic {
				want = fmt.Sprintf(`{"type":"error","error":{"type":"overloaded_error","message":%q}}`, c.err.Error())
			}
			wantError(t, rr, http.StatusServiceUnavailable, want)
		})
	}
}

// Cards held by vesta free wait on an administrative act, not on time: 409, no Retry-After.
func TestHeldCardsIsAConflict(t *testing.T) {
	h := newHarness("http://unused")
	h.mgr.err = fmt.Errorf("gpu busy: %w", deploy.ErrHeld)
	rr := h.do("POST", "/v1/chat/completions", "Bearer key-omp", `{"model":"inkling","max_tokens":8,"messages":[]}`)
	if got := rr.Header().Get("Retry-After"); got != "" {
		t.Fatalf("Retry-After = %q, want none", got)
	}
	want := fmt.Sprintf(`{"error":{"message":%q,"type":"conflict_error","param":null,"code":null}}`, h.mgr.err.Error())
	wantError(t, rr, http.StatusConflict, want)
	if got := rr.Header().Get("x-should-retry"); got != "false" {
		t.Fatalf("x-should-retry = %q; the SDKs retry a 409 unless it says false", got)
	}
}

// A Host without the RAM for the model, or that has not installed it, conflicts with the request: 409, no
// Retry-After — waiting adds no RAM and installs nothing.
func TestEnsureNoRoomIsNotRetryable(t *testing.T) {
	for _, e := range []error{
		fmt.Errorf("start big: needs 55 GiB RAM; gpu-a has 31 GiB (%w)", deploy.ErrNoRoom),
		fmt.Errorf("start big: not installed on gpu-a: run vesta install big (%w)", fit.ErrNotInstalled),
	} {
		h := newHarness("http://unused")
		h.mgr.err = e
		rr := h.do("POST", "/v1/chat/completions", "Bearer key-omp", `{"model":"inkling","max_tokens":8,"messages":[]}`)
		if got := rr.Header().Get("Retry-After"); got != "" {
			t.Fatalf("%v: Retry-After = %q, want none", e, got)
		}
		if rr.Code != http.StatusConflict || !strings.Contains(rr.Body.String(), "start big") {
			t.Fatalf("%v: %d %s", e, rr.Code, rr.Body)
		}
		if got := rr.Header().Get("x-should-retry"); got != "false" {
			t.Fatalf("%v: x-should-retry = %q, want false", e, got)
		}
	}
}

func TestBodyOverLimitIs413(t *testing.T) {
	h := newHarness("http://unused")
	h.srv.bodyLimit = 16
	rr := h.do("POST", "/v1/messages", "Bearer key-omp", `{"model":"inkling","max_tokens":8}`)
	wantError(t, rr, http.StatusRequestEntityTooLarge,
		`{"type":"error","error":{"type":"request_too_large","message":"request body over 16 bytes"}}`)

	h.srv.bodyLimit = 3 << 20
	rr = h.do("POST", "/v1/messages", "Bearer key-omp", `{"model":"inkling","pad":"`+strings.Repeat("x", 3<<20)+`"}`)
	wantError(t, rr, http.StatusRequestEntityTooLarge,
		`{"type":"error","error":{"type":"request_too_large","message":"request body over 3 MiB"}}`)
}

func TestEngineUnreachableIs502(t *testing.T) {
	h := newHarness("http://127.0.0.1:1")
	rr := h.do("POST", "/v1/chat/completions", "Bearer key-omp", `{"model":"inkling"}`)
	var got struct {
		Error struct {
			Type string  `json:"type"`
			Code *string `json:"code"`
		} `json:"error"`
	}
	if err := json.Unmarshal(rr.Body.Bytes(), &got); err != nil {
		t.Fatalf("body %q is not JSON: %v", rr.Body.String(), err)
	}
	if rr.Code != http.StatusBadGateway || got.Error.Type != "server_error" || got.Error.Code != nil {
		t.Fatalf("code = %d, body %s; want 502 server_error with a null code", rr.Code, rr.Body.String())
	}
}

func TestWebClientsCannotUseInferenceAPI(t *testing.T) {
	h := newHarness("http://unused")
	rr := h.do("GET", "/v1/models", "Bearer key-web", "")
	if rr.Code != http.StatusUnauthorized {
		t.Fatalf("code = %d, want 401; body %s", rr.Code, rr.Body.String())
	}
	body := rr.Body.String()
	if !strings.Contains(body, "authentication_error") || !strings.Contains(body, "web clients cannot use the inference API") {
		t.Fatalf("body = %s, want authentication_error with the web refusal", body)
	}
}

func TestBodyTimeoutFollowsHost(t *testing.T) {
	if got := New(Deps{}).bodyTimeout; got != time.Minute {
		t.Fatalf("unset body_timeout: %v, want 1m", got)
	}
	d := duration.Duration(5 * time.Second)
	h := config.Host{Timings: config.Timings{BodyTimeout: &d}}
	if got := New(Deps{Host: h}).bodyTimeout; got != 5*time.Second {
		t.Fatalf("body_timeout 5s: %v", got)
	}
}

// An unknown route or a wrong method answers JSON in the shape of the API the path belongs to, not the mux's
// text/plain. The 405 keeps the Allow header.
func TestUnknownRoutesAndMethodsAnswerJSON(t *testing.T) {
	h := newHarness("http://unused")
	cases := []struct {
		name, method, path string
		status             int
		want               string
		allow              string
	}{
		{"openai route", "GET", "/v1/nope", 404,
			`{"error":{"message":"no such route: GET /v1/nope","type":"not_found_error","param":null,"code":null}}`, ""},
		{"anthropic route", "GET", "/v1/messages/nope", 404,
			`{"type":"error","error":{"type":"not_found_error","message":"no such route: GET /v1/messages/nope"}}`, ""},
		{"openai method", "POST", "/v1/models", 405,
			`{"error":{"message":"POST is not allowed on /v1/models","type":"invalid_request_error","param":null,"code":null}}`, "GET, HEAD"},
		{"anthropic method", "GET", "/v1/messages", 405,
			`{"type":"error","error":{"type":"invalid_request_error","message":"GET is not allowed on /v1/messages"}}`, "POST"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			rr := h.do(c.method, c.path, "Bearer key-omp", "")
			wantError(t, rr, c.status, c.want)
			if ct := rr.Header().Get("Content-Type"); ct != "application/json" {
				t.Fatalf("Content-Type = %q", ct)
			}
			if got := rr.Header().Get("Allow"); got != c.allow {
				t.Fatalf("Allow = %q, want %q", got, c.allow)
			}
		})
	}
}

// A body without a model is the client's mistake: 400 naming the param, not an unknown model "".
func TestMissingModelIs400(t *testing.T) {
	h := newHarness("http://unused")
	for _, body := range []string{`{}`, `{"model":""}`, `{"model":7}`} {
		wantError(t, h.do("POST", "/v1/chat/completions", "Bearer key-omp", body), 400,
			`{"error":{"message":"model is required","type":"invalid_request_error","param":"model","code":null}}`)
		wantError(t, h.do("POST", "/v1/messages", "Bearer key-omp", body), 400,
			`{"type":"error","error":{"type":"invalid_request_error","message":"model is required"}}`)
	}
	if len(h.mgr.calls) != 0 {
		t.Fatalf("Acquire called for a request with no model: %v", h.mgr.calls)
	}
}

func TestModelByIDAnswersTheListsEntryOrNotFound(t *testing.T) {
	h := newHarness("http://unused")
	rr := h.do("GET", "/v1/models/inkling", "Bearer key-omp", "")
	if rr.Code != http.StatusOK {
		t.Fatalf("found: %d %s", rr.Code, rr.Body)
	}
	var got map[string]any
	if err := json.Unmarshal(rr.Body.Bytes(), &got); err != nil {
		t.Fatal(err)
	}
	want := map[string]any{"id": "inkling", "object": "model", "owned_by": "gpu-a", "created": float64(0), "type": "model",
		"display_name": "inkling", "created_at": "1970-01-01T00:00:00Z"}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("entry = %v, want %v", got, want)
	}
	// "elsewhere" is on another card: the list omits it, so does the lookup.
	wantError(t, h.do("GET", "/v1/models/elsewhere", "Bearer key-omp", ""), 404,
		`{"error":{"message":"unknown model \"elsewhere\"","type":"not_found_error","param":null,"code":"model_not_found"}}`)
	wantError(t, h.do("GET", "/v1/models/org/nope", "Bearer key-omp", ""), 404,
		`{"error":{"message":"unknown model \"org/nope\"","type":"not_found_error","param":null,"code":"model_not_found"}}`)
}

// The list and each entry carry the keys of both official schemas: OpenAI's Model (id, object, created integer,
// owned_by) and list (object, data), Anthropic's ModelInfo (type, id, display_name, created_at RFC 3339) and list
// (data, first_id, last_id, has_more), so an SDK of either parses it.
func TestModelsFitsBothOfficialSchemas(t *testing.T) {
	h := newHarness("http://unused")
	rr := h.do("GET", "/v1/models", "Bearer key-omp", "")
	var list map[string]any
	if err := json.Unmarshal(rr.Body.Bytes(), &list); err != nil {
		t.Fatalf("decode: %v; body %s", err, rr.Body)
	}
	if list["object"] != "list" || list["has_more"] != false || list["first_id"] != "coder-3d" || list["last_id"] != "inkling" {
		t.Fatalf("list fields = %v, want object list, has_more false, first_id coder-3d, last_id inkling", list)
	}
	entries, _ := list["data"].([]any)
	if len(entries) != 2 {
		t.Fatalf("data = %v, want two entries", list["data"])
	}
	for _, e := range entries {
		m := e.(map[string]any)
		id, _ := m["id"].(string)
		created, isNum := m["created"].(float64)
		if !isNum || created != float64(int64(created)) {
			t.Fatalf("%s: created = %v, want an integer", id, m["created"])
		}
		if _, err := time.Parse(time.RFC3339, fmt.Sprint(m["created_at"])); err != nil {
			t.Fatalf("%s: created_at = %v, want RFC 3339", id, m["created_at"])
		}
		if m["object"] != "model" || m["type"] != "model" || m["display_name"] != id || m["owned_by"] != "gpu-a" {
			t.Fatalf("entry = %v", m)
		}
	}
}

// An empty list still has the Anthropic cursor keys, as JSON null.
func TestModelsEmptyListHasNullCursors(t *testing.T) {
	h := newHarness("http://unused")
	h.srv.deps.Host.Cards = nil
	rr := h.do("GET", "/v1/models", "Bearer key-omp", "")
	var list map[string]json.RawMessage
	if err := json.Unmarshal(rr.Body.Bytes(), &list); err != nil {
		t.Fatalf("decode: %v; body %s", err, rr.Body)
	}
	if string(list["data"]) != "[]" || string(list["first_id"]) != "null" || string(list["last_id"]) != "null" || string(list["has_more"]) != "false" {
		t.Fatalf("empty list = %s", rr.Body)
	}
}

// RFC 9110 section 11.1: auth schemes are case-insensitive. A Bearer the endpoint does not know does not shadow a
// valid x-api-key; a scheme other than Bearer with no key to fall back on is named.
func TestAuthSchemeAndFallback(t *testing.T) {
	h := newHarness("http://unused")
	for _, tc := range []struct {
		name, auth, xkey string
		code             int
		msg              string
	}{
		{"lower case scheme", "bearer key-omp", "", 200, ""},
		{"upper case scheme", "BEARER key-omp", "", 200, ""},
		{"padded token", "Bearer  key-omp ", "", 200, ""},
		{"unknown bearer, valid x-api-key", "Bearer stale", "key-omp", 200, ""},
		{"padded x-api-key", "", " key-omp ", 200, ""},
		{"unknown bearer, unknown x-api-key", "Bearer stale", "nope", 401, "unknown API key"},
		{"basic with a valid x-api-key", "Basic dXNlcjpwYXNz", "key-omp", 200, ""},
		{"basic alone", "Basic dXNlcjpwYXNz", "", 401, "unsupported auth scheme"},
		{"bare token", "key-omp", "", 401, "unsupported auth scheme"},
		{"bearer without token", "Bearer", "", 401, "missing API key"},
		{"nothing", "", "", 401, "missing API key"},
	} {
		req := httptest.NewRequest("GET", "/v1/models", nil)
		if tc.auth != "" {
			req.Header.Set("Authorization", tc.auth)
		}
		if tc.xkey != "" {
			req.Header.Set("x-api-key", tc.xkey)
		}
		rr := httptest.NewRecorder()
		h.srv.Handler().ServeHTTP(rr, req)
		if rr.Code != tc.code || (tc.msg != "" && !strings.Contains(rr.Body.String(), tc.msg)) {
			t.Fatalf("%s: %d %s, want %d %q", tc.name, rr.Code, rr.Body, tc.code, tc.msg)
		}
	}
}
