package endpoint

import (
	"encoding/json"
	"fmt"
	"log/slog"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/vestahq/vesta/internal/clients"
	"github.com/vestahq/vesta/internal/telemetry"
)

// Which Harness session a request belongs to, and the folder that session runs in, so telemetry can say which project
// used the card (ADR 0026). The session id comes with the request, in the header omp sends every OpenAI-compatible
// server; the folder never does: the Harness says it once per session, to its own Host. Between Hosts both go in
// headers of Vesta's own, honoured only from a peer client.
const (
	harnessSessionHeader = "X-Session-Id"
	sessionHeader        = "X-Vesta-Session"
	cwdHeader            = "X-Vesta-Cwd" // path-escaped: a folder's name may hold any byte
)

const (
	maxSession = 200
	maxCwd     = 4096
)

// sessionFits answers 400 and reports false when session or cwd is too long to keep.
func sessionFits(w http.ResponseWriter, r *http.Request, session, cwd string) bool {
	if len(session) > maxSession || len(cwd) > maxCwd {
		writeError(w, r, http.StatusBadRequest, fmt.Sprintf("session is at most %d bytes and cwd at most %d", maxSession, maxCwd))
		return false
	}
	return true
}

// session is POST /v1/vesta/session: the calling Client says which folder one of its sessions runs in. It speaks for
// its own sessions only.
func (s *Server) session(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Session string `json:"session"`
		Cwd     string `json:"cwd"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<16)).Decode(&req); err != nil || req.Session == "" || req.Cwd == "" {
		writeError(w, r, http.StatusBadRequest, "the body must name the session and its cwd")
		return
	}
	if !sessionFits(w, r, req.Session, req.Cwd) {
		return
	}
	if err := s.deps.Store.SetSession(clientFrom(r.Context()).Name, req.Session, req.Cwd, time.Now()); err != nil {
		writeError(w, r, http.StatusInternalServerError, err.Error())
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// sessionOf is the session client's request r belongs to and the folder it runs in, "" for each that is not known. A
// peer says both. For any other Client the folder is the one it declared for that very session; a session it declared
// nothing for has none, never a likely one.
func (s *Server) sessionOf(r *http.Request, client clients.Client) (session, cwd string) {
	if client.Harness == "peer" {
		session = r.Header.Get(sessionHeader)
		cwd, err := url.PathUnescape(r.Header.Get(cwdHeader))
		if err != nil || len(session) > maxSession || len(cwd) > maxCwd {
			return "", ""
		}
		return session, cwd
	}
	session = r.Header.Get(harnessSessionHeader)
	if client.Harness == "omp" {
		session, _, _ = strings.Cut(session, ":") // a side turn is "<session>:side:<id>"
	}
	if session == "" || len(session) > maxSession {
		return "", ""
	}
	cwd, err := s.deps.Store.SessionCwd(client.Name, session)
	if err != nil {
		slog.Warn("endpoint: read the session's folder", "err", err) // telemetry only: the request goes on
	}
	return session, cwd
}

// setSession tells the peer h is for which session q was made in, and its folder.
func setSession(h http.Header, q telemetry.Request) {
	if q.Session != "" {
		h.Set(sessionHeader, q.Session)
	}
	if q.Cwd != "" {
		h.Set(cwdHeader, url.PathEscape(q.Cwd))
	}
}
