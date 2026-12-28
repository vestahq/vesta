package control

// browserRoutes lists the control routes the web UI may call, as "METHOD /path". The UI checks a paired browser's
// calls against it. Routes only the CLI uses stay off it (peerOnlyRoutes), so a stolen cookie cannot reach them.
var browserRoutes = map[string]bool{
	"GET /status":           true,
	"GET /ps":               true,
	"GET /series":           true,
	"GET /activity":         true,
	"GET /events":           true,
	"GET /requests":         true,
	"GET /stream":           true,
	"GET /fit":              true,
	"GET /pools":            true,
	"GET /pools/candidates": true,
	"POST /pools/order":     true,
	"POST /pools/edit":      true,
	"POST /pools/explain":   true,
	"GET /plans":            true,
	"GET /roles":            true,
	"POST /up":              true,
	"POST /down":            true,
	"POST /free":            true,
	"GET /keep":             true,
	"POST /keep":            true,
	"POST /berth/start":     true,

	"GET /models":          true,
	"GET /metrics":         true,
	"GET /profiles":        true,
	"POST /drafts/preview": true,
	"POST /drafts":         true,
	"DELETE /drafts":       true,

	"GET /auditions":           true,
	"GET /auditions/next":      true,
	"POST /auditions/verdicts": true,
	"POST /auditions/save":     true,

	"GET /exams":             true,
	"POST /exams/exercises":  true,
	"GET /exams/reports":     true,
	"GET /exams/runs":        true,
	"POST /exams/runs":       true,
	"DELETE /exams/runs":     true,
	"GET /exams/runs/review": true,
	"POST /exams/runs/save":  true,

	"GET /install":  true,
	"POST /install": true,
	"GET /start":    true,
}

// peerOnlyRoutes are the control routes the CLI calls and the web UI does not: they run on this Host (the CLI's
// socket) and on a peer (vesta --host, through /forward), but no browser reaches them.
var peerOnlyRoutes = map[string]bool{
	"POST /auditions/import": true,
	"DELETE /install":        true,
	// A browser paired on one Host is paired on the others through these (ADR 0023): the Host it is paired with asks
	// the peer for a code to hand the browser, and tells every peer to remove a web client it removed.
	"POST /ui/handoff": true,
	"POST /ui/revoke":  true,
}

// UIRoute reports whether the web UI may call method on path, a control route without any prefix.
func UIRoute(method, path string) bool {
	return browserRoutes[method+" "+path]
}

// PeerRoute reports whether method on path may run on a peer Host for another Host: the browser routes (the Host
// switcher spec, decision 2) and the routes the CLI reaches with `vesta --host`.
func PeerRoute(method, path string) bool {
	key := method + " " + path
	return browserRoutes[key] || peerOnlyRoutes[key]
}

// ReplyHeader marks every reply of a control route a peer's endpoint serves, so the forwarding Host tells a route's
// own 404 from an endpoint without control routes (an older vesta).
const ReplyHeader = "X-Vesta-Control"
