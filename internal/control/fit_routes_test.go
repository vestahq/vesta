package control

import (
	"context"
	"encoding/json"
	"github.com/vestahq/vesta/internal/telemetry"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/vestahq/vesta/internal/cookbook"
	"github.com/vestahq/vesta/internal/fit"
)

func TestFitRouteUnknownModelIs404(t *testing.T) {
	mux := http.NewServeMux()
	fitRoutes(mux, Deps{Catalog: cookbook.NewLive(&cookbook.Catalog{})})
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/fit?model=no-such-model", nil))
	if rec.Code != http.StatusNotFound {
		t.Fatalf("status = %d, want 404; body %s", rec.Code, rec.Body.String())
	}
}

func TestWithUnusableTurnsTheVerdictToNoAndSaysWhy(t *testing.T) {
	a := fit.Answer{Fits: "yes", Source: "measured", Detail: "3 runs"}
	if got := withUnusable(a, ""); got.Fits != a.Fits || got.Detail != a.Detail {
		t.Fatalf("withUnusable with working cards = %+v, want it unchanged", got)
	}
	got := withUnusable(a, "NVML does not start: reboot, or reload the nvidia module")
	if got.Fits != "no" || got.Detail != "gpu-unusable: NVML does not start: reboot, or reload the nvidia module; 3 runs" {
		t.Fatalf("withUnusable = %+v", got)
	}
}

// GET /fit names the largest processes outside Vesta, in the Detail a person reads and in "others" for a program.
func TestFitRouteNamesWhoHoldsTheCard(t *testing.T) {
	d := newUIDeps(t)
	cat := uiTestCatalog()
	cat.Cards = map[string]cookbook.Card{uiCard: {ID: uiCard, VRAMGB: 32}}
	d.Catalog = cookbook.NewLive(cat)
	d.Foreign = &Foreign{Holders: func(context.Context) ([]telemetry.Holder, error) {
		return []telemetry.Holder{{PID: 2214, Name: "gnome-shell", Bytes: 7600 << 20, Kind: "graphics"}}, nil
	}}
	rr := do(Handler(d), http.MethodGet, "/fit?model=inkling", "")
	if rr.Code != http.StatusOK {
		t.Fatalf("code = %d; body %s", rr.Code, rr.Body.String())
	}
	var reply FitReply
	if err := json.Unmarshal(rr.Body.Bytes(), &reply); err != nil {
		t.Fatal(err)
	}
	if len(reply.Others) != 1 || reply.Others[0].Name != "gnome-shell" || !strings.Contains(reply.Detail, "gnome-shell 7.4 GiB") {
		t.Fatalf("reply %+v; want gnome-shell in others and in the detail", reply)
	}
	if rr := do(Handler(Deps{Host: d.Host, Catalog: d.Catalog, Manager: d.Manager, Store: d.Store}), http.MethodGet, "/fit?model=inkling", ""); strings.Contains(rr.Body.String(), `"others"`) {
		t.Fatalf("a Host that cannot say has others: %s", rr.Body.String())
	}
}
