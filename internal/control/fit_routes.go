package control

import (
	"errors"
	"net/http"
	"strings"

	"github.com/vestahq/vesta/internal/cookbook"
	"github.com/vestahq/vesta/internal/fit"
	"github.com/vestahq/vesta/internal/httpjson"
	"github.com/vestahq/vesta/internal/telemetry"
)

// fitRoutes registers GET /fit, which answers whether a model fits this Host's card.
func fitRoutes(mux *http.ServeMux, d Deps) {
	mux.HandleFunc("GET /fit", fitRoute(d))
}

// FitReply is the GET /fit body: the Answer, with the largest processes outside Vesta that hold card memory now, largest
// first; absent when the Host cannot say. Detail names them too.
type FitReply struct {
	fit.Answer
	Others []telemetry.Holder `json:"others,omitempty"`
}

// fitOthers is how many processes outside Vesta GET /fit names.
const fitOthers = 5

func fitRoute(d Deps) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		model := r.URL.Query().Get("model")
		if model == "" {
			writeError(w, http.StatusBadRequest, errors.New("model is required"))
			return
		}
		a, err := fit.Fit(d.Host, d.machine(), d.Catalog.Current(), d.Store, model)
		if err != nil {
			writeError(w, fitStatus(err), err)
			return
		}
		reply := FitReply{Answer: withUnusable(a, gpuUnusable(d))}
		if u := d.Foreign.Users(r.Context(), d); u != nil && len(u.Others) > 0 {
			reply.Others = u.Others[:min(len(u.Others), fitOthers)]
			reply.Detail = strings.TrimPrefix(reply.Detail+"; other processes hold the card: "+u.Sentence(fitOthers), "; ")
		}
		httpjson.Write(w, http.StatusOK, reply)
	}
}

// withUnusable is a with its verdict turned to "no" while no card can be used (why is not ""): whatever the weights and
// the card's memory say, nothing starts until the driver works.
func withUnusable(a fit.Answer, why string) fit.Answer {
	if why != "" {
		a.Fits = "no"
		a.Detail = "gpu-unusable: " + why + "; " + a.Detail
	}
	return a
}

// fitStatus maps Fit errors to HTTP status codes: an unknown model is 404, an ambiguous name is 400,
// anything else is 500.
func fitStatus(err error) int {
	switch {
	case errors.Is(err, cookbook.ErrNoRecipe):
		return http.StatusNotFound
	case errors.Is(err, cookbook.ErrAmbiguous):
		return http.StatusBadRequest
	default:
		return http.StatusInternalServerError
	}
}
