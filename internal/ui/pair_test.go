package ui

import (
	"bufio"
	"encoding/json"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// pairWith creates a pairing code for name and posts it to /ui/api/pair with the CSRF header.
func pairWith(t *testing.T, u *testUI, name string) *httptest.ResponseRecorder {
	t.Helper()
	code, _ := u.codes.Create(name)
	body, _ := json.Marshal(map[string]string{"code": code})
	return u.do(http.MethodPost, "/ui/api/pair", string(body), map[string]string{"X-Vesta-UI": "1"})
}

// cookieFrom returns the vesta_ui cookie a response set.
func cookieFrom(t *testing.T, rec *httptest.ResponseRecorder) *http.Cookie {
	t.Helper()
	for _, c := range rec.Result().Cookies() {
		if c.Name == cookieName {
			return c
		}
	}
	t.Fatal("no vesta_ui cookie in response")
	return nil
}

func TestPairSetsCookieAndAuthenticates(t *testing.T) {
	u := newTestUI(t)
	rec := pairWith(t, u, "deck")
	mustStatus(t, rec, http.StatusOK)

	c := cookieFrom(t, rec)
	if !c.HttpOnly || c.SameSite != http.SameSiteStrictMode || c.Path != "/ui" || c.MaxAge != 31536000 {
		t.Fatalf("cookie %+v lacks HttpOnly, SameSite=Strict, Path=/ui or Max-Age=31536000", c)
	}
	cl, ok := u.keys.Lookup(c.Value)
	if !ok || cl.Name != "deck" || cl.Harness != "web" {
		t.Fatalf("cookie token resolves to %+v, %v; want web client deck", cl, ok)
	}
	if strings.Contains(rec.Body.String(), c.Value) {
		t.Fatal("token appears in the response body")
	}
	keyFile, err := os.ReadFile(filepath.Join(u.dir, "clients.json"))
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(keyFile), c.Value) {
		t.Fatal("clients store holds the plaintext token")
	}

	mustStatus(t, u.do(http.MethodGet, "/ui/api/status", "", nil, c), http.StatusOK)
}

func TestPairCodeWorksOnce(t *testing.T) {
	u := newTestUI(t)
	code, _ := u.codes.Create("deck")
	body, _ := json.Marshal(map[string]string{"code": code})
	hdr := map[string]string{"X-Vesta-UI": "1"}
	mustStatus(t, u.do(http.MethodPost, "/ui/api/pair", string(body), hdr), http.StatusOK)
	mustStatus(t, u.do(http.MethodPost, "/ui/api/pair", string(body), hdr), http.StatusUnauthorized)
}

func TestPairUnknownAndExpiredCodeIs401(t *testing.T) {
	u := newTestUI(t)
	hdr := map[string]string{"X-Vesta-UI": "1"}
	mustStatus(t, u.do(http.MethodPost, "/ui/api/pair", `{"code":"nope"}`, hdr), http.StatusUnauthorized)

	code, _ := u.codes.Create("deck")
	u.clock.t = u.clock.t.Add(10 * time.Minute)
	body, _ := json.Marshal(map[string]string{"code": code})
	rec := u.do(http.MethodPost, "/ui/api/pair", string(body), hdr)
	mustStatus(t, rec, http.StatusUnauthorized)
	if !strings.Contains(rec.Body.String(), "expired") {
		t.Fatalf("body %q does not name the failure", rec.Body)
	}
}

func TestPairNeedsCSRFHeaderAndValidBody(t *testing.T) {
	u := newTestUI(t)
	code, _ := u.codes.Create("deck")
	body, _ := json.Marshal(map[string]string{"code": code})
	mustStatus(t, u.do(http.MethodPost, "/ui/api/pair", string(body), nil), http.StatusForbidden)
	mustStatus(t, u.do(http.MethodPost, "/ui/api/pair", "not json", map[string]string{"X-Vesta-UI": "1"}), http.StatusBadRequest)
	mustStatus(t, u.do(http.MethodPut, "/ui/api/pair", "", nil), http.StatusMethodNotAllowed)
	if name, ok := u.codes.Consume(code); !ok || name != "deck" {
		t.Fatal("a refused request consumed the code")
	}
}

func TestRePairReplacesWebClient(t *testing.T) {
	u := newTestUI(t)
	first := cookieFrom(t, pairWith(t, u, "deck"))
	second := cookieFrom(t, pairWith(t, u, "deck"))
	if first.Value == second.Value {
		t.Fatal("re-pairing reused the token")
	}
	mustStatus(t, u.do(http.MethodGet, "/ui/api/status", "", nil, first), http.StatusUnauthorized)
	mustStatus(t, u.do(http.MethodGet, "/ui/api/status", "", nil, second), http.StatusOK)
	n := 0
	for _, c := range u.keys.List() {
		if c.Name == "deck" {
			n++
		}
	}
	if n != 1 {
		t.Fatalf("%d clients named deck, want 1", n)
	}
}

func TestPairNameOwnedByOtherHarnessIs409(t *testing.T) {
	u := newTestUI(t)
	omp, err := u.keys.Add("deck", "omp")
	if err != nil {
		t.Fatal(err)
	}
	rec := pairWith(t, u, "deck")
	mustStatus(t, rec, http.StatusConflict)
	if !strings.Contains(rec.Body.String(), "omp") {
		t.Fatalf("body %q does not name the harness", rec.Body)
	}
	if cl, ok := u.keys.Lookup(omp); !ok || cl.Harness != "omp" {
		t.Fatal("the omp client was replaced")
	}
}

// A body that stops arriving is cut off at the read deadline: the route needs no login, so a slow sender must not
// hold its connection.
func TestPairSlowBodyIsCutOffAtTheReadDeadline(t *testing.T) {
	old := pairReadTimeout
	pairReadTimeout = 150 * time.Millisecond
	t.Cleanup(func() { pairReadTimeout = old })
	u := newTestUI(t)
	ts := httptest.NewServer(u.h)
	t.Cleanup(ts.Close)

	conn, err := net.Dial("tcp", ts.Listener.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	_, err = conn.Write([]byte("POST /ui/api/pair HTTP/1.1\r\nHost: x\r\nX-Vesta-UI: 1\r\nContent-Type: application/json\r\n" +
		"Content-Length: 40\r\n\r\n{\"code\":"))
	if err != nil {
		t.Fatal(err)
	}
	// The rest of the body never comes.
	_ = conn.SetReadDeadline(time.Now().Add(5 * time.Second))
	start := time.Now()
	res, err := http.ReadResponse(bufio.NewReader(conn), nil)
	if err != nil {
		t.Fatalf("no answer to a stalled body within 5s: %v", err)
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusBadRequest {
		t.Fatalf("status %d, want 400", res.StatusCode)
	}
	if d := time.Since(start); d > 3*time.Second {
		t.Fatalf("answered after %v, want about the %v deadline", d, pairReadTimeout)
	}
}
