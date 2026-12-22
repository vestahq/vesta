package control

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/vestahq/vesta/internal/explain"
)

func TestExplainRoute(t *testing.T) {
	var got explain.Request
	var gotPeer bool
	d := newUIDeps(t)
	d.Explain = func(_ context.Context, req explain.Request, peer bool) (explain.Reply, error) {
		got, gotPeer = req, peer
		if req.Model == "bad" {
			return explain.Reply{}, explain.Badf("no such thing")
		}
		return explain.Reply{Host: "test", Pool: req.Model}, nil
	}
	h := Handler(d)

	rr := do(h, http.MethodPost, "/pools/explain", `{"model":"auto","shape":{"prompt_tokens":7,"tools":true},"what_if":{"card_taken":true},"fresh":true}`)
	if rr.Code != http.StatusOK || !strings.Contains(rr.Body.String(), `"pool":"auto"`) {
		t.Fatalf("%d %s", rr.Code, rr.Body)
	}
	if got.Model != "auto" || got.Shape.PromptTokens != 7 || !got.Shape.Tools || !got.WhatIf.CardTaken || !got.Fresh || gotPeer {
		t.Fatalf("hook got %+v, peer %v", got, gotPeer)
	}

	req := httptest.NewRequest(http.MethodPost, "/pools/explain", strings.NewReader(`{"model":"auto","scope":"local"}`)).
		WithContext(WithPeerCall(context.Background()))
	rr = httptest.NewRecorder()
	h.ServeHTTP(rr, req)
	if rr.Code != http.StatusOK || !gotPeer || got.Scope != "local" {
		t.Fatalf("a peer's call: %d, peer %v, %+v", rr.Code, gotPeer, got)
	}

	for name, body := range map[string]string{"not json": `nope`, "unknown field": `{"model":"auto","mode":"x"}`, "refused by the hook": `{"model":"bad"}`} {
		if rr := do(h, http.MethodPost, "/pools/explain", body); rr.Code != http.StatusBadRequest {
			t.Errorf("%s: %d %s, want 400", name, rr.Code, rr.Body)
		}
	}

	d.Explain = nil
	if rr := do(Handler(d), http.MethodPost, "/pools/explain", `{"model":"auto"}`); rr.Code != http.StatusServiceUnavailable {
		t.Errorf("no hook: %d, want 503", rr.Code)
	}
}

func TestExplainIsABrowserAndPeerRoute(t *testing.T) {
	if !UIRoute(http.MethodPost, "/pools/explain") || !PeerRoute(http.MethodPost, "/pools/explain") {
		t.Fatal("POST /pools/explain must be on the browser and peer allowlists")
	}
}
