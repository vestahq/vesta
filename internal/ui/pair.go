package ui

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"time"

	"github.com/vestahq/vesta/internal/clients"
	"github.com/vestahq/vesta/internal/httpjson"
)

// cookieMaxAge is one year in seconds.
const cookieMaxAge = 365 * 24 * 60 * 60

// pairReadTimeout bounds how long apiPair waits for a request body. The route needs no login, so a device that sends
// its body slowly must not hold the connection open.
var pairReadTimeout = 10 * time.Second

// errOtherHarness marks a pairing whose name belongs to a client of another harness.
var errOtherHarness = errors.New("name belongs to a client of another harness")

// pairAPI is /ui/api/pair: GET says who this Host is, POST trades a code.
func (h *handler) pairAPI(w http.ResponseWriter, r *http.Request) {
	if r.Method == http.MethodGet {
		h.apiPairInfo(w, r)
		return
	}
	h.apiPair(w, r)
}

// apiPair is POST /ui/api/pair. It trades a pairing code for the vesta_ui cookie. It needs no cookie, but it does
// need the CSRF header.
func (h *handler) apiPair(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		w.Header().Set("Allow", "GET, POST")
		httpjson.Error(w, http.StatusMethodNotAllowed, "method not allowed")
		return
	}
	if !csrfOK(w, r) {
		return
	}
	var req struct {
		Code string `json:"code"`
	}
	// A ResponseWriter without a connection (httptest.ResponseRecorder) has no deadline to set.
	if err := http.NewResponseController(w).SetReadDeadline(time.Now().Add(pairReadTimeout)); err != nil &&
		!errors.Is(err, http.ErrNotSupported) {
		httpjson.Error(w, http.StatusInternalServerError, "set read deadline: "+err.Error())
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, 1<<10)
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		httpjson.Error(w, http.StatusBadRequest, "bad request body")
		return
	}
	name, ok := h.d.Pairing.Consume(req.Code)
	if !ok {
		httpjson.Error(w, http.StatusUnauthorized, "pairing code is unknown, already used or expired")
		return
	}
	token, err := h.pair(name)
	if err != nil {
		pairError(w, err)
		return
	}
	setSession(w, token)
	httpjson.Write(w, http.StatusOK, map[string]string{"name": name})
}

// setSession gives the browser the cookie that holds a web client's token, for a year.
func setSession(w http.ResponseWriter, token string) {
	http.SetCookie(w, &http.Cookie{
		Name:     cookieName,
		Value:    token,
		Path:     "/ui",
		MaxAge:   cookieMaxAge,
		HttpOnly: true,
		SameSite: http.SameSiteStrictMode,
	})
}

// pairError replies with the status a failed pair deserves.
func pairError(w http.ResponseWriter, err error) {
	switch {
	case errors.Is(err, errOtherHarness):
		httpjson.Error(w, http.StatusConflict, err.Error())
	case errors.Is(err, clients.ErrInvalid):
		httpjson.Error(w, http.StatusBadRequest, err.Error())
	default:
		httpjson.Error(w, http.StatusInternalServerError, err.Error())
	}
}

// pair makes name a web client and returns its token. A web client of that name is replaced, so re-pairing a
// device works. A client of another harness is never replaced.
func (h *handler) pair(name string) (string, error) {
	for _, c := range h.d.Keys.List() {
		if c.Name != name {
			continue
		}
		if c.Harness != "web" {
			return "", fmt.Errorf("%w: client %q already exists with harness %s", errOtherHarness, name, c.Harness)
		}
		if err := h.d.Keys.Remove(name); err != nil {
			return "", err
		}
	}
	return h.d.Keys.Add(name, "web")
}
