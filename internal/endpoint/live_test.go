package endpoint

import (
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/vestahq/vesta/internal/telemetry"
)

// A request is in flight while its engine serves it, under the Client and Deployment its record will name, and no
// longer.
func TestARequestIsInFlightWhileItsEngineServesIt(t *testing.T) {
	live := &telemetry.Live{}
	var during []telemetry.InFlight
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		during = live.List()
		w.WriteHeader(http.StatusInternalServerError)
	}))
	t.Cleanup(ts.Close)
	h := newHarness(ts.URL)
	h.srv.deps.Live = live
	h.do("POST", "/v1/chat/completions", "Bearer key-omp", `{"model":"inkling"}`)
	rec := h.rec.reqs
	if len(during) != 1 || len(rec) != 1 || during[0].Client != rec[0].Client || during[0].Deployment != rec[0].Deployment || !during[0].At.Equal(rec[0].At) {
		t.Fatalf("in flight %+v, recorded %+v; want the same request", during, rec)
	}
	if left := live.List(); len(left) != 0 {
		t.Fatalf("still in flight after the answer: %+v", left)
	}
}
