package control

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/vestahq/vesta/internal/telemetry"
)

func decodeMetrics(t *testing.T, rr *httptest.ResponseRecorder) MetricsReply {
	t.Helper()
	var reply MetricsReply
	if err := json.Unmarshal(rr.Body.Bytes(), &reply); err != nil {
		t.Fatal(err)
	}
	return reply
}

func TestMetricsRouteEmptyHost(t *testing.T) {
	rr := do(Handler(newUIDeps(t)), http.MethodGet, "/metrics", "")
	if rr.Code != http.StatusOK {
		t.Fatalf("code = %d; body %s", rr.Code, rr.Body.String())
	}
	reply := decodeMetrics(t, rr)
	if reply.Host != "test" {
		t.Fatalf("host = %q, want test", reply.Host)
	}
	if reply.Deployment != nil {
		t.Fatalf("deployment = %+v, want nil", reply.Deployment)
	}
	if reply.Sample != nil {
		t.Fatalf("sample = %+v, want nil", reply.Sample)
	}
	if len(reply.GPULost) != 0 {
		t.Fatalf("gpu_lost = %v, want []", reply.GPULost)
	}
	if len(reply.Claims) != 0 {
		t.Fatalf("claims = %v, want []", reply.Claims)
	}
	if reply.Held {
		t.Fatal("held = true, want false")
	}
	if len(reply.Aliases) != 2 || reply.Aliases[0] != "coder-3d" || reply.Aliases[1] != "inkling" {
		t.Fatalf("aliases = %v, want [coder-3d inkling]", reply.Aliases)
	}
	if len(reply.Speeds) != 0 {
		t.Fatalf("speeds = %v, want empty", reply.Speeds)
	}
	if reply.Window != "24h" {
		t.Fatalf("window = %q, want 24h", reply.Window)
	}
	if !strings.Contains(rr.Body.String(), `"gpu_lost":[]`) {
		t.Fatalf("gpu_lost must encode as [], body %s", rr.Body.String())
	}
	if !strings.Contains(rr.Body.String(), `"aliases":["coder-3d","inkling"]`) {
		t.Fatalf("aliases must encode sorted, body %s", rr.Body.String())
	}
}

func TestMetricsRouteWithSampleAndSpeeds(t *testing.T) {
	d := newUIDeps(t)
	if err := d.Store.AddSample(telemetry.Sample{Host: "test", At: time.Now(), VRAMUsed: 30 << 30, VRAMTotal: 48 << 30, UtilPct: 62}); err != nil {
		t.Fatal(err)
	}
	entry := telemetry.Request{
		Host:         "test",
		At:           time.Now(),
		Recipe:       uiIDBasalt,
		API:          "chat",
		Status:       200,
		Outcome:      "ok",
		PromptTokens: 1200,
		OutputTokens: 400,
		TTFTMS:       340,
		DurationMS:   2000,
		PrefillTPS:   98,
		DecodeTPS:    171,
	}
	if err := d.Store.AddRequest(entry); err != nil {
		t.Fatal(err)
	}
	rr := do(Handler(d), http.MethodGet, "/metrics", "")
	if rr.Code != http.StatusOK {
		t.Fatalf("code = %d; body %s", rr.Code, rr.Body.String())
	}
	reply := decodeMetrics(t, rr)
	if reply.Sample == nil || reply.Sample.VRAMUsed != 30<<30 {
		t.Fatalf("sample = %+v, want the stored sample", reply.Sample)
	}
	speed, ok := reply.Speeds[uiIDBasalt]
	if !ok {
		t.Fatalf("speeds = %v, want %s", reply.Speeds, uiIDBasalt)
	}
	if speed.Runs != 1 || speed.DecodeTPS != 171 {
		t.Fatalf("speed = %+v, want 1 run at 171 tok/s", speed)
	}
}

func TestMetricsRouteWindowIsPassedThrough(t *testing.T) {
	rr := do(Handler(newUIDeps(t)), http.MethodGet, "/metrics?since=7d", "")
	if rr.Code != http.StatusOK {
		t.Fatalf("code = %d; body %s", rr.Code, rr.Body.String())
	}
	reply := decodeMetrics(t, rr)
	if reply.Window != "7d" {
		t.Fatalf("window = %q, want 7d", reply.Window)
	}
}

func TestMetricsRouteBadWindowIs400(t *testing.T) {
	rr := do(Handler(newUIDeps(t)), http.MethodGet, "/metrics?since=nope", "")
	if rr.Code != http.StatusBadRequest {
		t.Fatalf("code = %d, want 400; body %s", rr.Code, rr.Body.String())
	}
}

// GET /metrics carries who holds the card, so a peer's metrics and the fleet say it too.
func TestMetricsRouteCarriesVRAMUsers(t *testing.T) {
	d := newUIDeps(t)
	d.Foreign = &Foreign{Holders: func(context.Context) ([]telemetry.Holder, error) {
		return []telemetry.Holder{{PID: 2214, Name: "gnome-shell", Bytes: 7 << 30, Kind: "graphics"}}, nil
	}}
	reply := decodeMetrics(t, do(Handler(d), http.MethodGet, "/metrics", ""))
	if reply.VRAMUsers == nil || len(reply.VRAMUsers.Others) != 1 || reply.VRAMUsers.Others[0].Name != "gnome-shell" {
		t.Fatalf("vram_users = %+v", reply.VRAMUsers)
	}
	if reply := decodeMetrics(t, do(Handler(newUIDeps(t)), http.MethodGet, "/metrics", "")); reply.VRAMUsers != nil {
		t.Fatalf("vram_users = %+v on a Host that cannot say, want null", reply.VRAMUsers)
	}
}
