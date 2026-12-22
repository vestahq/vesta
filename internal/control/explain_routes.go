package control

import (
	"context"
	"errors"
	"io"
	"net/http"

	"github.com/vestahq/vesta/internal/explain"
	"github.com/vestahq/vesta/internal/httpjson"
	"github.com/vestahq/vesta/internal/strictjson"
)

// explainBodyLimit bounds a POST /pools/explain body; a Pool as edited is a few hundred bytes.
const explainBodyLimit = 1 << 16

type peerCallKey struct{}

// WithPeerCall returns ctx marking a call that came from a peer Host, for the routes that honour an option only a peer
// may send (explain's scope "local").
func WithPeerCall(ctx context.Context) context.Context {
	return context.WithValue(ctx, peerCallKey{}, true)
}

// fromPeer reports whether r was forwarded by a peer Host.
func fromPeer(r *http.Request) bool {
	v, _ := r.Context().Value(peerCallKey{}).(bool)
	return v
}

// explainRoutes registers POST /pools/explain: the dry run of a Pool request, what it would do now across the Fleet
// and why (ADR 0022). Deps.Explain decides; it changes nothing on the Host. A request a Pool would refuse is a 200
// whose endpoint.error says so; only a malformed one is a 400.
func explainRoutes(mux *http.ServeMux, d Deps) {
	mux.HandleFunc("POST /pools/explain", func(w http.ResponseWriter, r *http.Request) {
		if d.Explain == nil {
			httpjson.Error(w, http.StatusServiceUnavailable, "this Host cannot explain a request")
			return
		}
		b, err := io.ReadAll(http.MaxBytesReader(w, r.Body, explainBodyLimit))
		if err != nil {
			httpjson.Error(w, http.StatusBadRequest, "read the body: "+err.Error())
			return
		}
		var req explain.Request
		if err := strictjson.Decode(b, &req); err != nil {
			httpjson.Error(w, http.StatusBadRequest, "the body must be an explain request: "+err.Error())
			return
		}
		reply, err := d.Explain(r.Context(), req, fromPeer(r))
		if bad, ok := errors.AsType[*explain.BadRequest](err); ok {
			httpjson.Error(w, http.StatusBadRequest, bad.Msg)
			return
		}
		if err != nil {
			httpjson.Error(w, http.StatusInternalServerError, err.Error())
			return
		}
		httpjson.Write(w, http.StatusOK, reply)
	})
}
