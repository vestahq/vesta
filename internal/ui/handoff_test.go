package ui

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/vestahq/vesta/internal/clients"
	"github.com/vestahq/vesta/internal/config"
	"github.com/vestahq/vesta/internal/control"
	"github.com/vestahq/vesta/internal/fleet"
	"github.com/vestahq/vesta/internal/pairing"
)

// twoHosts is a Fleet of kelycube (the testUI) and kelymaster, which is a real control handler and web UI over its
// own clients, reached by kelycube through a stand-in for its endpoint that checks the peer key and the allowlist.
type twoHosts struct {
	cube   *testUI
	master http.Handler
	keys   *clients.Keys // kelymaster's
}

func newTwoHosts(t *testing.T) twoHosts {
	t.Helper()
	keys, err := clients.OpenKeys(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	codes := pairing.New(time.Now)
	ctl := control.Handler(control.Deps{Host: config.Host{Name: "kelymaster"}, Keys: keys, Pairing: codes})
	status := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { _, _ = w.Write([]byte(`{"host":"kelymaster"}`)) })
	master := Handler(Deps{Control: status, Keys: keys, Pairing: codes, Host: config.Host{Name: "kelymaster"}})
	endpoint := http.NewServeMux()
	endpoint.HandleFunc("/v1/vesta/control/", func(w http.ResponseWriter, r *http.Request) {
		route := strings.TrimPrefix(r.URL.Path, "/v1/vesta/control")
		if r.Header.Get("Authorization") != "Bearer tok-master" || !control.PeerRoute(r.Method, route) {
			http.Error(w, "refused", http.StatusForbidden)
			return
		}
		inner := r.Clone(r.Context())
		inner.URL.Path = route
		ctl.ServeHTTP(w, inner)
	})
	srv := httptest.NewServer(endpoint)
	t.Cleanup(srv.Close)

	cube := newTestUI(t)
	cube.h = Handler(Deps{Control: http.NotFoundHandler(), Keys: cube.keys, Pairing: cube.codes, Host: config.Host{Name: "kelycube"},
		Fleet: testFleet{
			peers:  []fleet.Peer{{Name: "kelymaster", URL: srv.URL, Cards: []string{"rtx-3090-24gb"}}},
			tokens: map[string]string{"kelymaster": "tok-master"},
		}})
	return twoHosts{cube: cube, master: master, keys: keys}
}

func (h twoHosts) onMaster(method, target, body string, cookies ...*http.Cookie) *httptest.ResponseRecorder {
	req := httptest.NewRequest(method, target, strings.NewReader(body))
	req.Header.Set(csrfHeader, "1")
	for _, c := range cookies {
		req.AddCookie(c)
	}
	rec := httptest.NewRecorder()
	h.master.ServeHTTP(rec, req)
	return rec
}

// handoff asks kelycube, as the browser holding c, to hand it to kelymaster, then follows the link it gets: the
// code in its fragment is posted to kelymaster's pairing route, as the page there does. It returns kelymaster's
// cookie.
func (h twoHosts) handoff(t *testing.T, c *http.Cookie) *http.Cookie {
	t.Helper()
	rec := h.cube.do(http.MethodPost, "/ui/api/handoff", `{"host":"kelymaster"}`, map[string]string{csrfHeader: "1"}, c)
	mustStatus(t, rec, http.StatusOK)
	var reply struct{ URL string }
	if err := json.Unmarshal(rec.Body.Bytes(), &reply); err != nil {
		t.Fatal(err)
	}
	base, code, ok := strings.Cut(reply.URL, "#code=")
	if !ok || !strings.HasSuffix(base, "/ui/pair") {
		t.Fatalf("link %q is not a pairing link of kelymaster's UI", reply.URL)
	}
	body, _ := json.Marshal(map[string]string{"code": code})
	paired := h.onMaster(http.MethodPost, "/ui/api/pair", string(body))
	mustStatus(t, paired, http.StatusOK)
	return cookieFrom(t, paired)
}

func TestABrowserPairedWithOneHostIsPairedWithTheNextByTheHandoff(t *testing.T) {
	h := newTwoHosts(t)
	cube := h.cube.webCookie(t, "laptop")
	mustStatus(t, h.onMaster(http.MethodGet, "/ui/api/status", "", cube), http.StatusUnauthorized)

	master := h.handoff(t, cube)

	cl, ok := h.keys.Lookup(master.Value)
	if !ok || cl.Name != "laptop" || cl.Harness != "web" {
		t.Fatalf("kelymaster's cookie resolves to %+v, %v; want its web client laptop", cl, ok)
	}
	if master.Value == cube.Value {
		t.Fatal("both Hosts hold the same token: a leak of one would open the other")
	}
	if master.MaxAge != cookieMaxAge {
		t.Fatalf("Max-Age = %d, want a year", master.MaxAge)
	}
	mustStatus(t, h.onMaster(http.MethodGet, "/ui/api/status", "", master), http.StatusOK)
}

func TestHandoffRefusals(t *testing.T) {
	h := newTwoHosts(t)
	hdr := map[string]string{csrfHeader: "1"}
	body := `{"host":"kelymaster"}`
	mustStatus(t, h.cube.do(http.MethodPost, "/ui/api/handoff", body, hdr), http.StatusUnauthorized)
	cube := h.cube.webCookie(t, "laptop")
	mustStatus(t, h.cube.do(http.MethodPost, "/ui/api/handoff", body, nil, cube), http.StatusForbidden)
	mustStatus(t, h.cube.do(http.MethodGet, "/ui/api/handoff", "", hdr, cube), http.StatusMethodNotAllowed)
	mustStatus(t, h.cube.do(http.MethodPost, "/ui/api/handoff", `{"host":"nowhere"}`, hdr, cube), http.StatusNotFound)
	mustStatus(t, h.cube.do(http.MethodPost, "/ui/api/handoff", `{"host":"kelycube"}`, hdr, cube), http.StatusNotFound)

	// The peer's name for the browser belongs to a client that is not a browser: no code, and the reason is said.
	if _, err := h.keys.Add("laptop", "omp"); err != nil {
		t.Fatal(err)
	}
	rec := h.cube.do(http.MethodPost, "/ui/api/handoff", body, hdr, cube)
	mustStatus(t, rec, http.StatusConflict)
	if !strings.Contains(rec.Body.String(), "kelymaster already has a client named laptop") {
		t.Fatalf("body = %s", rec.Body)
	}
}

func TestHandoffNeedsAPeerThatAnswers(t *testing.T) {
	u := newTestUI(t)
	gone := httptest.NewServer(http.NotFoundHandler())
	gone.Close()
	u.h = Handler(Deps{Control: http.NotFoundHandler(), Keys: u.keys, Pairing: u.codes, Host: config.Host{Name: "kelycube"},
		Fleet: testFleet{peers: []fleet.Peer{{Name: "kelymaster", URL: gone.URL, Cards: []string{"x"}}},
			tokens: map[string]string{"kelymaster": "tok"}}})
	c := u.webCookie(t, "laptop")
	rec := u.do(http.MethodPost, "/ui/api/handoff", `{"host":"kelymaster"}`, map[string]string{csrfHeader: "1"}, c)
	mustStatus(t, rec, http.StatusBadGateway)
}

func TestAHandoffCodeWorksOnceAndOnlyForTheBrowsersName(t *testing.T) {
	h := newTwoHosts(t)
	cube := h.cube.webCookie(t, "laptop")
	rec := h.cube.do(http.MethodPost, "/ui/api/handoff", `{"host":"kelymaster"}`, map[string]string{csrfHeader: "1"}, cube)
	var reply struct{ URL string }
	_ = json.Unmarshal(rec.Body.Bytes(), &reply)
	_, code, _ := strings.Cut(reply.URL, "#code=")
	body, _ := json.Marshal(map[string]string{"code": code})
	mustStatus(t, h.onMaster(http.MethodPost, "/ui/api/pair", string(body)), http.StatusOK)
	mustStatus(t, h.onMaster(http.MethodPost, "/ui/api/pair", string(body)), http.StatusUnauthorized)
	if got := h.keys.List(); len(got) != 1 || got[0].Name != "laptop" {
		t.Fatalf("kelymaster's clients = %+v", got)
	}
}
