package endpoint

import (
	"context"
	"net/http"
	"strings"

	"github.com/vestahq/vesta/internal/control"
	"github.com/vestahq/vesta/internal/httpjson"
	"github.com/vestahq/vesta/internal/peerapi"
)

// hello tells another Host who this is and whether it serves control routes. An older vesta answers 404.
func (s *Server) hello(w http.ResponseWriter, r *http.Request) {
	reply := peerapi.HelloReply{Host: s.deps.Host.Name, Version: s.deps.Version, Control: s.deps.Control != nil,
		Cards: s.deps.Host.Cards}
	if s.deps.CardState != nil {
		reply.GPULost, reply.GPUUnusable = s.deps.CardState()
	}
	httpjson.Write(w, http.StatusOK, reply)
}

// control runs one of the peer-callable control routes for a peer: another Host forwarding its UI's or CLI's call (Host switcher
// spec, decisions 1 to 3). It runs here and is never forwarded again. A stream ends when the peer's key is removed or
// shutdown begins.
func (s *Server) control(w http.ResponseWriter, r *http.Request) {
	if s.deps.Control == nil {
		writeError(w, r, http.StatusNotFound, "this Host does not serve control routes")
		return
	}
	if clientFrom(r.Context()).Harness != "peer" {
		writeError(w, r, http.StatusForbidden, "only peer Hosts may call control routes")
		return
	}
	route := strings.TrimPrefix(r.URL.Path, peerapi.ControlPrefix)
	if !control.PeerRoute(r.Method, route) {
		// No ReplyHeader: the caller forwards only routes of its own allowlist, so this 404 means this vesta is older.
		writeError(w, r, http.StatusNotFound, control.NoSuchRoute)
		return
	}
	w.Header().Set(control.ReplyHeader, "1")
	ctx, cancel := context.WithCancel(r.Context())
	defer cancel()
	go func() {
		select {
		case <-s.deps.Stopping:
			cancel()
		case <-ctx.Done():
		}
	}()
	token := tokenFrom(r.Context())
	inner := r.Clone(control.WithAuthorizer(control.WithPeerCall(ctx), func() bool {
		c, ok := s.deps.Keys.Lookup(token)
		return ok && c.Harness == "peer"
	}))
	inner.URL.Path = route
	inner.URL.RawPath = ""
	s.deps.Control.ServeHTTP(w, inner)
}
