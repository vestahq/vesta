package ui

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/vestahq/vesta/internal/config"
	"github.com/vestahq/vesta/internal/control"
	"github.com/vestahq/vesta/internal/fleet"
)

// asLocal sends a request that looks like a browser on the Host itself: from loopback, naming the Host by a loopback
// address. tweak may then make it look like something else.
func (u *testUI) asLocal(method, target, body string, tweak func(*http.Request), cookies ...*http.Cookie) *httptest.ResponseRecorder {
	req := httptest.NewRequest(method, target, strings.NewReader(body))
	req.RemoteAddr = "127.0.0.1:50000"
	req.Host = "127.0.0.1:7700"
	req.Header.Set(csrfHeader, "1")
	if tweak != nil {
		tweak(req)
	}
	for _, c := range cookies {
		req.AddCookie(c)
	}
	rec := httptest.NewRecorder()
	u.h.ServeHTTP(rec, req)
	return rec
}

// notLocal are the requests the Host must treat as remote, each a way a request can reach the loopback listener
// without being a browser on the Host: from another address, through a proxy, or from a page of another site.
var notLocal = map[string]func(*http.Request){
	"a remote address":      func(r *http.Request) { r.RemoteAddr = "100.64.0.9:50000" },
	"a LAN address by name": func(r *http.Request) { r.RemoteAddr = "192.168.1.5:50000"; r.Host = "192.168.1.5:7700" },
	"a proxy's X-Forwarded-For": func(r *http.Request) {
		r.Header.Set("X-Forwarded-For", "100.64.0.9")
	},
	"a proxy's Forwarded":   func(r *http.Request) { r.Header.Set("Forwarded", "for=100.64.0.9") },
	"a tailscale serve":     func(r *http.Request) { r.Header.Set("Tailscale-User-Login", "a@b.c") },
	"a remote name in Host": func(r *http.Request) { r.Host = "kelymaster.tail1234.ts.net:7700" },
	"a rebound page's Host": func(r *http.Request) { r.Host = "evil.example:7700" },
	"a cross-site Origin":   func(r *http.Request) { r.Header.Set("Origin", "http://evil.example") },
	"a cross-site fetch":    func(r *http.Request) { r.Header.Set("Sec-Fetch-Site", "cross-site") },
	"an unparsable address": func(r *http.Request) { r.RemoteAddr = "garbage" },
}

func TestPairInfoSaysWhichHostThisIsAndOffersLocalPairingOnlyToTheHost(t *testing.T) {
	u := newTestUI(t)
	u.h = Handler(Deps{Control: http.NotFoundHandler(), Keys: u.keys, Pairing: u.codes,
		Host:  config.Host{Name: "kelycube"},
		Fleet: testFleet{peers: []fleet.Peer{{Name: "kelymaster", URL: "http://100.64.0.2:7700", Cards: []string{"rtx-3090-24gb"}}}}})

	info := func(rec *httptest.ResponseRecorder) PairInfo {
		t.Helper()
		mustStatus(t, rec, http.StatusOK)
		var got PairInfo
		if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil {
			t.Fatal(err)
		}
		return got
	}
	got := info(u.asLocal(http.MethodGet, "/ui/api/pair?name=chrome-linux", "", nil))
	if got.Host != "kelycube" || got.Address != "127.0.0.1:7700" || !got.Local || got.Suggested != "chrome-linux" {
		t.Fatalf("local info = %+v", got)
	}
	if len(got.Peers) != 1 || got.Peers[0].Name != "kelymaster" || got.Peers[0].UI != "http://100.64.0.2:7700/ui/" {
		t.Fatalf("peers = %+v", got.Peers)
	}
	for name, tweak := range notLocal {
		if got := info(u.asLocal(http.MethodGet, "/ui/api/pair", "", tweak)); got.Local {
			t.Errorf("%s is offered local pairing", name)
		}
	}
}

func TestPairInfoSuggestsAFreeName(t *testing.T) {
	u := newTestUI(t)
	u.webCookie(t, "chrome-linux")
	if _, err := u.keys.Add("omp", "omp"); err != nil {
		t.Fatal(err)
	}
	for target, want := range map[string]string{
		"/ui/api/pair?name=chrome-linux":   "chrome-linux-2",
		"/ui/api/pair?name=omp":            "omp-2",
		"/ui/api/pair?name=firefox":        "firefox",
		"/ui/api/pair?name=Not%20a%20name": "browser",
		"/ui/api/pair":                     "browser",
	} {
		var got PairInfo
		rec := u.asLocal(http.MethodGet, target, "", nil)
		if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil || got.Suggested != want {
			t.Errorf("%s suggests %q (%v), want %q", target, got.Suggested, err, want)
		}
	}
}

func TestPairLocalPairsABrowserOnTheHostWithoutACode(t *testing.T) {
	u := newTestUI(t)
	rec := u.asLocal(http.MethodPost, "/ui/api/pair/local", `{"name":"laptop"}`, nil)
	mustStatus(t, rec, http.StatusOK)
	c := cookieFrom(t, rec)
	if !c.HttpOnly || c.SameSite != http.SameSiteStrictMode || c.MaxAge != 31536000 {
		t.Fatalf("cookie %+v lacks HttpOnly, SameSite=Strict or Max-Age=31536000", c)
	}
	if cl, ok := u.keys.Lookup(c.Value); !ok || cl.Name != "laptop" || cl.Harness != "web" {
		t.Fatalf("cookie resolves to %+v, %v; want web client laptop", cl, ok)
	}
	mustStatus(t, u.do(http.MethodGet, "/ui/api/status", "", nil, c), http.StatusOK)
}

func TestPairLocalIsRefusedToEveryRemoteRequest(t *testing.T) {
	for name, tweak := range notLocal {
		u := newTestUI(t)
		for _, route := range []string{"/ui/api/pair/local", "/ui/api/pair/link"} {
			rec := u.asLocal(http.MethodPost, route, `{"name":"laptop"}`, tweak)
			if rec.Code != http.StatusForbidden {
				t.Errorf("%s from %s: status %d, want 403; body %s", route, name, rec.Code, rec.Body)
			}
			if len(rec.Result().Cookies()) != 0 {
				t.Errorf("%s from %s set a cookie", route, name)
			}
		}
		if got := u.keys.List(); len(got) != 0 {
			t.Errorf("%s made a client: %+v", name, got)
		}
	}
}

func TestPairLocalChecksTheRequest(t *testing.T) {
	u := newTestUI(t)
	if _, err := u.keys.Add("omp", "omp"); err != nil {
		t.Fatal(err)
	}
	noCSRF := func(r *http.Request) { r.Header.Del(csrfHeader) }
	mustStatus(t, u.asLocal(http.MethodPost, "/ui/api/pair/local", `{"name":"laptop"}`, noCSRF), http.StatusForbidden)
	mustStatus(t, u.asLocal(http.MethodGet, "/ui/api/pair/local", "", nil), http.StatusMethodNotAllowed)
	mustStatus(t, u.asLocal(http.MethodPost, "/ui/api/pair/local", `{"name":"Bad Name"}`, nil), http.StatusBadRequest)
	mustStatus(t, u.asLocal(http.MethodPost, "/ui/api/pair/local", `nope`, nil), http.StatusBadRequest)
	mustStatus(t, u.asLocal(http.MethodPost, "/ui/api/pair/local", `{"name":"omp"}`, nil), http.StatusConflict)
	if got := u.keys.List(); len(got) != 1 {
		t.Fatalf("a refused request left clients %+v", got)
	}
}

func TestPairLinkMakesACodeAndItsQR(t *testing.T) {
	u := newTestUI(t)
	u.h = Handler(Deps{Control: http.NotFoundHandler(), Keys: u.keys, Pairing: u.codes,
		Host: config.Host{Name: "kelycube", Listen: []string{"127.0.0.1:7700", "100.64.0.1:7700"}}})
	rec := u.asLocal(http.MethodPost, "/ui/api/pair/link", `{"name":"phone"}`, nil)
	mustStatus(t, rec, http.StatusOK)
	var got LinkReply
	if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil {
		t.Fatal(err)
	}
	if got.Name != "phone" || len(got.URLs) != 2 || !strings.HasPrefix(got.URLs[0], "http://100.64.0.1:7700/ui/pair#code=") || got.LoopbackOnly {
		t.Fatalf("reply = %+v", got)
	}
	if !strings.HasPrefix(got.QR, "<svg") || !strings.Contains(got.QR, "<path") {
		t.Fatalf("qr = %.80s", got.QR)
	}
	code := strings.TrimPrefix(got.URLs[0][strings.Index(got.URLs[0], "#"):], "#code=")
	if name, ok := u.codes.Consume(code); !ok || name != "phone" {
		t.Fatalf("code consumes as %q, %v; want phone", name, ok)
	}
}

func TestQRSVGIsDeterministicAndDark(t *testing.T) {
	a, err := qrSVG("http://100.64.0.1:7700/ui/pair#code=abc")
	if err != nil {
		t.Fatal(err)
	}
	b, _ := qrSVG("http://100.64.0.1:7700/ui/pair#code=abc")
	if a != b || strings.Count(a, "M") < 20 {
		t.Fatalf("svg %.100s", a)
	}
}

func TestLoopbackNames(t *testing.T) {
	for host, want := range map[string]bool{
		"127.0.0.1:7700": true, "[::1]:7700": true, "localhost:7700": true, "LOCALHOST": true, "127.0.0.1": true,
		"[::ffff:127.0.0.1]:7700": true, "100.64.0.1:7700": false, "localhost.evil.example": false, "": false,
	} {
		if got := loopbackName(hostOnly(host)); got != want {
			t.Errorf("loopbackName(%q) = %v, want %v", host, got, want)
		}
	}
	for _, p := range []string{"/pair/local", "/pair/link", "/handoff"} {
		if control.UIRoute(http.MethodPost, p) {
			t.Errorf("%s is on the browser allowlist", p)
		}
	}
}
