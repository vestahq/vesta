package control

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/vestahq/vesta/internal/clients"
	"github.com/vestahq/vesta/internal/config"
	"github.com/vestahq/vesta/internal/fleet"
	"github.com/vestahq/vesta/internal/pairing"
)

// revokeHost is a Host with a control mux of the routes a client's removal touches.
type revokeHost struct {
	keys *clients.Keys
	mux  *http.ServeMux
}

func newRevokeHost(t *testing.T, name string, fl *fleet.Fleet) revokeHost {
	t.Helper()
	keys, err := clients.OpenKeys(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	d := Deps{Host: config.Host{Name: name}, Keys: keys, Fleet: fl, Pairing: pairing.New(time.Now)}
	mux := http.NewServeMux()
	clientRoutes(mux, d)
	pairRoutes(mux, d)
	return revokeHost{keys: keys, mux: mux}
}

func (h revokeHost) do(method, path, body string) *httptest.ResponseRecorder {
	rec := httptest.NewRecorder()
	h.mux.ServeHTTP(rec, httptest.NewRequest(method, path, strings.NewReader(body)))
	return rec
}

// peerEndpoint serves h's control routes as a peer's endpoint does: for the peer key, and the allowlist's routes only.
func peerEndpoint(t *testing.T, h revokeHost, key string) *httptest.Server {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		route := strings.TrimPrefix(r.URL.Path, "/v1/vesta/control")
		if r.Header.Get("Authorization") != "Bearer "+key || !PeerRoute(r.Method, route) {
			http.Error(w, "refused", http.StatusForbidden)
			return
		}
		inner := r.Clone(r.Context())
		inner.URL.Path = route
		h.mux.ServeHTTP(w, inner)
	}))
	t.Cleanup(srv.Close)
	return srv
}

func fleetOf(t *testing.T, peers map[string]string) *fleet.Fleet {
	t.Helper()
	fl, err := fleet.Open(t.TempDir(), "kelycube")
	if err != nil {
		t.Fatal(err)
	}
	for name, url := range peers {
		if err := fl.Put(fleet.Peer{Name: name, URL: url, Cards: []string{"rtx-3090-24gb"}}); err != nil {
			t.Fatal(err)
		}
		if err := fl.SetToken(name, "tok-"+name); err != nil {
			t.Fatal(err)
		}
	}
	return fl
}

func has(keys *clients.Keys, name string) bool {
	for _, c := range keys.List() {
		if c.Name == name {
			return true
		}
	}
	return false
}

func TestRemovingAWebClientRemovesItOnEveryPeer(t *testing.T) {
	master := newRevokeHost(t, "kelymaster", nil)
	gone := httptest.NewServer(http.NotFoundHandler())
	gone.Close()
	cube := newRevokeHost(t, "kelycube", fleetOf(t, map[string]string{
		"kelymaster": peerEndpoint(t, master, "tok-kelymaster").URL,
		"vicuna":     gone.URL,
	}))
	for _, h := range []revokeHost{cube, master} {
		if _, err := h.keys.Add("laptop", "web"); err != nil {
			t.Fatal(err)
		}
		if _, err := h.keys.Add("phone", "web"); err != nil {
			t.Fatal(err)
		}
	}

	rec := cube.do(http.MethodDelete, "/clients/laptop", "")
	if rec.Code != http.StatusOK {
		t.Fatalf("status %d: %s", rec.Code, rec.Body)
	}
	var got struct {
		Peers []PeerRevoke `json:"peers"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil {
		t.Fatal(err)
	}
	if len(got.Peers) != 2 {
		t.Fatalf("peers = %+v", got.Peers)
	}
	byHost := map[string]PeerRevoke{}
	for _, p := range got.Peers {
		byHost[p.Host] = p
	}
	if p := byHost["kelymaster"]; !p.Removed || p.Error != "" {
		t.Fatalf("kelymaster = %+v, want removed", p)
	}
	if p := byHost["vicuna"]; p.Removed || !strings.Contains(p.Error, "vicuna") {
		t.Fatalf("vicuna = %+v, want an error naming it: the removal must say what it could not reach", p)
	}
	if has(cube.keys, "laptop") || has(master.keys, "laptop") {
		t.Fatal("laptop is still paired on a Host that answered")
	}
	if !has(cube.keys, "phone") || !has(master.keys, "phone") {
		t.Fatal("another browser was removed with it")
	}
}

func TestRemovingAWebClientWorksFromAHostThatNeverPairedIt(t *testing.T) {
	master := newRevokeHost(t, "kelymaster", nil)
	cube := newRevokeHost(t, "kelycube", fleetOf(t, map[string]string{"kelymaster": peerEndpoint(t, master, "tok-kelymaster").URL}))
	if _, err := master.keys.Add("laptop", "web"); err != nil {
		t.Fatal(err)
	}
	mustOK(t, cube.do(http.MethodDelete, "/clients/laptop", ""))
	if has(master.keys, "laptop") {
		t.Fatal("kelymaster still has laptop")
	}
	if rec := cube.do(http.MethodDelete, "/clients/laptop", ""); rec.Code != http.StatusNotFound {
		t.Fatalf("a name no Host holds: status %d, want 404", rec.Code)
	}
}

func TestRemovingAClientOfAnotherHarnessStaysOnThisHost(t *testing.T) {
	master := newRevokeHost(t, "kelymaster", nil)
	cube := newRevokeHost(t, "kelycube", fleetOf(t, map[string]string{"kelymaster": peerEndpoint(t, master, "tok-kelymaster").URL}))
	for _, h := range []revokeHost{cube, master} {
		if _, err := h.keys.Add("omp", "omp"); err != nil {
			t.Fatal(err)
		}
	}
	mustOK(t, cube.do(http.MethodDelete, "/clients/omp", ""))
	if has(cube.keys, "omp") || !has(master.keys, "omp") {
		t.Fatal("removing the omp client must touch this Host only")
	}
}

func TestAPeerCannotRemoveAClientThatIsNotABrowser(t *testing.T) {
	master := newRevokeHost(t, "kelymaster", nil)
	if _, err := master.keys.Add("omp", "omp"); err != nil {
		t.Fatal(err)
	}
	if _, err := master.keys.Add("peer-kelycube", "peer"); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"omp", "peer-kelycube"} {
		rec := master.do(http.MethodPost, "/ui/revoke", `{"name":"`+name+`"}`)
		if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"removed":false`) || !has(master.keys, name) {
			t.Fatalf("revoke %s: status %d body %s; the client must stay", name, rec.Code, rec.Body)
		}
	}
}

func mustOK(t *testing.T, rec *httptest.ResponseRecorder) {
	t.Helper()
	if rec.Code != http.StatusOK {
		t.Fatalf("status %d: %s", rec.Code, rec.Body)
	}
}
