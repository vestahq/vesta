package peerapi

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"sync/atomic"
	"syscall"
	"testing"
	"time"

	"github.com/vestahq/vesta/internal/fleet"
)

func key(string) (string, bool) { return "tok", true }

func kindOf(t *testing.T, err error) Kind {
	t.Helper()
	pe, ok := errors.AsType[*Error](err)
	if !ok {
		t.Fatalf("err = %v, want *Error", err)
	}
	return pe.Kind
}

func TestGetSendsTheKeyAndDecodes(t *testing.T) {
	var auth, path string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		auth, path = r.Header.Get("Authorization"), r.URL.RequestURI()
		_, _ = w.Write([]byte(`{"host":"vicuna","version":"abc1234","control":true}`))
	}))
	defer srv.Close()
	var got HelloReply
	// A trailing slash on the peer's URL must not double the one in the path.
	p := fleet.Peer{Name: "vicuna", URL: srv.URL + "/"}
	if err := New().Get(context.Background(), p, key, Measured+"?since=7d", time.Second, &got); err != nil {
		t.Fatal(err)
	}
	if auth != "Bearer tok" || path != Measured+"?since=7d" {
		t.Fatalf("auth %q path %q", auth, path)
	}
	if got.Version != "abc1234" || !got.Control {
		t.Fatalf("got %+v", got)
	}
}

func TestGetSaysWhyItFailed(t *testing.T) {
	status := http.StatusOK
	body := `{}`
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(status)
		_, _ = w.Write([]byte(body))
	}))
	defer srv.Close()
	p := fleet.Peer{Name: "vicuna", URL: srv.URL}
	get := func() error { return New().Get(context.Background(), p, key, Hello, time.Second, &HelloReply{}) }

	for _, tc := range []struct {
		status int
		body   string
		want   Kind
		reason string
	}{
		{http.StatusUnauthorized, "", KindBadKey, "bad key"},
		{http.StatusForbidden, "", KindBadKey, "bad key"},
		{http.StatusNotFound, "", KindOutdated, "older vesta"},
		{http.StatusBadGateway, "", KindStatus, "502 Bad Gateway"},
		{http.StatusOK, "not json", KindBadReply, "bad reply"},
	} {
		status, body = tc.status, tc.body
		err := get()
		if kindOf(t, err) != tc.want || Reason(err) != tc.reason {
			t.Errorf("status %d: %v (reason %q), want %q", tc.status, err, Reason(err), tc.reason)
		}
	}

	err := New().Get(context.Background(), p, func(string) (string, bool) { return "", false }, Hello, time.Second, &HelloReply{})
	if kindOf(t, err) != KindNoKey {
		t.Errorf("no key: %v", err)
	}

	srv.Close()
	err = get()
	if kindOf(t, err) != KindRefused || Reason(err) != "refused" {
		t.Errorf("closed server: %v", err)
	}
}

func TestGetTimesOut(t *testing.T) {
	release := make(chan struct{})
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		select {
		case <-release:
		case <-r.Context().Done():
		}
	}))
	defer srv.Close()
	defer close(release)
	start := time.Now()
	err := New().Get(context.Background(), fleet.Peer{Name: "guanaco", URL: srv.URL}, key, Hello, 50*time.Millisecond, &HelloReply{})
	if kindOf(t, err) != KindTimeout || Reason(err) != "timeout" {
		t.Fatalf("err = %v, want a timeout", err)
	}
	if time.Since(start) > 2*time.Second {
		t.Fatalf("waited %v for a 50ms timeout", time.Since(start))
	}
}

func TestGetTellsCallerCancelFromTimeout(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { <-r.Context().Done() }))
	defer srv.Close()
	ctx, cancel := context.WithCancel(context.Background())
	time.AfterFunc(20*time.Millisecond, cancel)
	c := New()
	p := fleet.Peer{Name: "vicuna", URL: srv.URL}
	err := c.GetUnlessDown(ctx, p, key, Hello, 5*time.Second, &HelloReply{})
	if kindOf(t, err) != KindCanceled {
		t.Fatalf("err = %v", err)
	}
	if c.Down("vicuna") {
		t.Fatal("a caller that left marked the peer down")
	}
}

func TestGetUnlessDownSkipsAPeerThatCannotBeDialed(t *testing.T) {
	srv := httptest.NewServer(http.NotFoundHandler())
	url := srv.URL
	srv.Close() // nothing listens there any more
	now := time.Date(2026, 12, 8, 12, 0, 0, 0, time.UTC)
	c := New()
	c.now = func() time.Time { return now }
	p := fleet.Peer{Name: "guanaco", URL: url}
	ask := func() error { return c.GetUnlessDown(context.Background(), p, key, Hello, time.Second, &HelloReply{}) }

	if kindOf(t, ask()) != KindRefused || !c.Down("guanaco") {
		t.Fatal("a refused dial did not mark the peer down")
	}
	now = now.Add(DownFor - time.Second)
	if kindOf(t, ask()) != KindDown {
		t.Fatal("a peer down 29 s ago was asked again")
	}
	now = now.Add(2 * time.Second)
	if kindOf(t, ask()) != KindRefused {
		t.Fatalf("after %v the peer was not asked again", DownFor)
	}
}

// A Host that is off drops the SYNs: the read's timeout (shorter than DialTimeout) ends the wait with a bare context
// error, which still is a failure to connect. 192.0.2.1 is TEST-NET-1, which nothing answers; an environment with no
// route answers at once with a dial error, which says the same.
func TestGetUnlessDownMarksAPeerThatDoesNotAnswerTheDial(t *testing.T) {
	c := New()
	p := fleet.Peer{Name: "guanaco", URL: "http://192.0.2.1:7700"}
	start := time.Now()
	err := c.GetUnlessDown(context.Background(), p, key, Hello, 100*time.Millisecond, &HelloReply{})
	pe, ok := errors.AsType[*Error](err)
	if !ok || !pe.Dial {
		t.Fatalf("err = %v, want a dial failure", err)
	}
	if time.Since(start) > 2*time.Second {
		t.Fatalf("waited %v for a 100ms timeout", time.Since(start))
	}
	if !c.Down("guanaco") {
		t.Fatal("the peer that did not answer the dial was not marked down")
	}
	if kindOf(t, c.GetUnlessDown(context.Background(), p, key, Hello, 100*time.Millisecond, &HelloReply{})) != KindDown {
		t.Fatal("the down peer was asked again")
	}
}

// A peer that connected is up: a slow answer, a 5xx, a bad reply or a dropped connection says nothing of its other
// routes (a chat completion), so none of them marks it down.
func TestGetUnlessDownDoesNotMarkAPeerThatConnected(t *testing.T) {
	release := make(chan struct{})
	defer close(release)
	var mode atomic.Value
	mode.Store("slow")
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch mode.Load() {
		case "slow":
			select {
			case <-release:
			case <-r.Context().Done():
			}
		case "5xx":
			w.WriteHeader(http.StatusServiceUnavailable)
		case "bad":
			_, _ = w.Write([]byte("not json"))
		case "drop":
			conn, _, err := w.(http.Hijacker).Hijack()
			if err == nil {
				conn.Close()
			}
		}
	}))
	defer srv.Close()
	c := New()
	p := fleet.Peer{Name: "vicuna", URL: srv.URL}
	for _, m := range []string{"slow", "5xx", "bad", "drop"} {
		mode.Store(m)
		err := c.GetUnlessDown(context.Background(), p, key, Hello, 50*time.Millisecond, &HelloReply{})
		if err == nil || kindOf(t, err) == KindDown {
			t.Fatalf("%s: err = %v, want a failed call", m, err)
		}
		if c.Down("vicuna") {
			t.Fatalf("%s: the peer was marked down", m)
		}
	}
}

func TestDialErrorSaysWhetherTheFailureWasInConnecting(t *testing.T) {
	timeout := &net.OpError{Op: "dial", Net: "tcp", Err: os.ErrDeadlineExceeded}
	if e := DialError(context.Background(), "x", "/p", timeout); e.Kind != KindTimeout || !e.Dial {
		t.Fatalf("dial timeout: %+v", e)
	}
	if e := DialError(context.Background(), "x", "/p", fmt.Errorf("Get: %w", context.DeadlineExceeded)); e.Kind != KindTimeout || e.Dial {
		t.Fatalf("response timeout: %+v", e)
	}
	read := &net.OpError{Op: "read", Net: "tcp", Err: syscall.ECONNRESET}
	if e := DialError(context.Background(), "x", "/p", read); e.Dial {
		t.Fatalf("broken connection: %+v", e)
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if e := DialError(ctx, "x", "/p", timeout); e.Kind != KindCanceled || e.Dial {
		t.Fatalf("caller left: %+v", e)
	}
}

func TestGetUnlessDownDoesNotMarkAPeerThatRefusedTheKey(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(http.StatusUnauthorized) }))
	defer srv.Close()
	c := New()
	p := fleet.Peer{Name: "vicuna", URL: srv.URL}
	if kindOf(t, c.GetUnlessDown(context.Background(), p, key, Hello, time.Second, &HelloReply{})) != KindBadKey || c.Down("vicuna") {
		t.Fatal("a refused key is the peer answering")
	}
}

func TestANilClientAsksEachTime(t *testing.T) {
	var c *Client
	c.MarkDown("x")
	if c.Down("x") {
		t.Fatal("a nil Client remembers")
	}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { _, _ = w.Write([]byte(`{}`)) }))
	defer srv.Close()
	if err := c.Get(context.Background(), fleet.Peer{Name: "x", URL: srv.URL}, key, Hello, time.Second, &HelloReply{}); err != nil {
		t.Fatal(err)
	}
}

// Every surface says the same sentence and files a failed call in the same bucket.
func TestClassifyBucketsAndSaysOneText(t *testing.T) {
	for _, c := range []struct {
		name   string
		err    error
		bucket Bucket
		text   string
	}{
		{"no key", &Error{Host: "vicuna", Kind: KindNoKey}, BucketRefused, "no key for vicuna; run vesta host add again"},
		{"bad key", &Error{Host: "vicuna", Kind: KindBadKey}, BucketRefused, "vicuna refused this Host's key; run vesta host add again"},
		{"older vesta", &Error{Host: "vicuna", Kind: KindOutdated}, BucketOutdated, "vicuna runs an older vesta without this route; update it"},
		{"timeout", &Error{Host: "vicuna", Kind: KindTimeout}, BucketUnreachable, "vicuna did not answer: timeout"},
		{"transport error", &Error{Host: "vicuna", Kind: KindUnreachable, Err: errors.New("no route to host")}, BucketUnreachable, "vicuna did not answer: no route to host"},
		{"not a peer error", errors.New("boom"), BucketUnreachable, "did not answer: wrapped: boom"},
	} {
		if b, text := Classify(fmt.Errorf("wrapped: %w", c.err)); b != c.bucket || text != c.text {
			t.Errorf("%s: Classify = %q, %q; want %q, %q", c.name, b, text, c.bucket, c.text)
		}
	}
}

// Open hands back the body of a 200 or 206 and names why anything else failed.
func TestOpenStreamsAndClassifies(t *testing.T) {
	status := http.StatusPartialContent
	var auth, rng string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		auth, rng = r.Header.Get("Authorization"), r.Header.Get("Range")
		w.WriteHeader(status)
		_, _ = w.Write([]byte("bytes"))
	}))
	defer srv.Close()
	p := fleet.Peer{Name: "vicuna", URL: srv.URL}
	c := New()
	res, err := c.Open(context.Background(), p, key, Weights+"/org/m@x/f", http.Header{"Range": {"bytes=5-"}})
	if err != nil {
		t.Fatal(err)
	}
	res.Body.Close()
	if auth != "Bearer tok" || rng != "bytes=5-" {
		t.Fatalf("auth %q range %q", auth, rng)
	}
	for code, kind := range map[int]Kind{http.StatusForbidden: KindBadKey, http.StatusNotFound: KindOutdated, http.StatusBadGateway: KindStatus} {
		status = code
		if _, err := c.Open(context.Background(), p, key, Weights, nil); kindOf(t, err) != kind {
			t.Errorf("%d: err = %v, want kind %v", code, err, kind)
		}
	}
	if _, err := c.Open(context.Background(), p, func(string) (string, bool) { return "", false }, Weights, nil); kindOf(t, err) != KindNoKey {
		t.Errorf("no key: %v", err)
	}
	srv.Close()
	if _, err := c.Open(context.Background(), p, key, Weights, nil); kindOf(t, err) != KindRefused || !c.Down("vicuna") {
		t.Errorf("dead peer: %v, down %v", err, c.Down("vicuna"))
	}
}

func TestPostJSONSendsTheBodyAndTheKeyAndDecodes(t *testing.T) {
	var auth, method, ctype, body string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		auth, method, ctype, body = r.Header.Get("Authorization"), r.Method, r.Header.Get("Content-Type"), string(b)
		_, _ = w.Write([]byte(`{"host":"vicuna"}`))
	}))
	defer srv.Close()
	var got HelloReply
	p := fleet.Peer{Name: "vicuna", URL: srv.URL}
	if err := New().PostJSON(context.Background(), p, key, "/x", map[string]int{"a": 1}, time.Second, &got); err != nil {
		t.Fatal(err)
	}
	if auth != "Bearer tok" || method != http.MethodPost || ctype != "application/json" || body != `{"a":1}` || got.Host != "vicuna" {
		t.Fatalf("auth %q method %q type %q body %q reply %+v", auth, method, ctype, body, got)
	}
}
