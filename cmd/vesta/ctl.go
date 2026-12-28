package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net"
	"net/http"
	"net/url"
	"os"
	"os/signal"
	"path/filepath"
	"regexp"
	"strings"
	"syscall"

	"github.com/vestahq/vesta/internal/config"
	"github.com/vestahq/vesta/internal/deploy"
)

// ctlSocket returns the control socket path. Tests replace it.
var ctlSocket = func() string {
	return filepath.Join(config.StateDir(), "control.sock")
}

// call sends one request to the control socket. With --host it asks this Host's daemon to run the route on that Fleet
// Host (/forward/NAME/route), which sends this Host's key for it; the reply, a stream or a long wait included, comes
// back through the socket. body is marshaled to JSON (nil for no body). A 2xx
// reply is decoded into out (nil to ignore it). A non-2xx reply becomes an error carrying the
// server's message. Ctrl-C cancels the request, and the server then cancels the work behind it
// through the request context. The client sets no timeout: `up` may wait for readiness for minutes.
func call(method, path string, body, out any) error {
	var rd io.Reader
	if body != nil {
		b, err := json.Marshal(body)
		if err != nil {
			return err
		}
		rd = bytes.NewReader(b)
	}
	route, _, _ := strings.Cut(path, "?")
	if hostName != "" {
		path = "/forward/" + url.PathEscape(hostName) + path
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	defer stop()
	sock := ctlSocket()
	tr := &http.Transport{DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
		var d net.Dialer
		return d.DialContext(ctx, "unix", sock)
	}}
	defer tr.CloseIdleConnections()
	client := &http.Client{Transport: tr}
	req, err := http.NewRequestWithContext(ctx, method, "http://vesta"+path, rd)
	if err != nil {
		return err
	}
	resp, err := client.Do(req)
	if err != nil {
		if ctx.Err() != nil {
			return interruptedError{method, route}
		}
		if errors.Is(err, fs.ErrNotExist) || errors.Is(err, syscall.ECONNREFUSED) {
			return fmt.Errorf("no vesta serve answers on %s. First time: vesta service install (on a machine without systemd, start vesta serve yourself). Otherwise: vesta service status shows whether it runs, and vesta doctor says why it does not", sock)
		}
		return fmt.Errorf("control socket %s: %w", sock, err)
	}
	defer resp.Body.Close()
	if resp.StatusCode >= 300 {
		var e struct {
			Error string       `json:"error"`
			Hint  *deploy.Hint `json:"hint"`
		}
		if err := json.NewDecoder(resp.Body).Decode(&e); err != nil || e.Error == "" {
			if resp.StatusCode == http.StatusNotFound {
				// Every control route answers errors as JSON; the mux's plain "404 page not found" means this
				// Host's daemon has no such route: it was started before this vesta was built.
				return fmt.Errorf("this Host's vesta serve is older than this vesta (it has no route %s %s): restart it", method, route)
			}
			return fmt.Errorf("control %s %s: %s", method, path, resp.Status)
		}
		return errors.New(forHost(e.Error, e.Hint))
	}
	if out != nil && resp.StatusCode != http.StatusNoContent {
		return json.NewDecoder(resp.Body).Decode(out)
	}
	return nil
}

// interruptedError is a call the user ended with Ctrl-C. The server cancels the work behind it, but a Deployment the
// call had started loading may go on: a command that starts one says so (runUp).
type interruptedError struct{ method, route string }

func (e interruptedError) Error() string { return e.method + " " + e.route + ": interrupted" }

// hintCommand finds a command line in a daemon's message that predates Hint.Next.
var hintCommand = regexp.MustCompile(`\bvesta (up|down|free|keep|install|ps|fit)\b`)

// forHost words a daemon's message for the Host --host named: the commands it tells the user to run take --host, and
// "this host" is that Host, since the daemon answering knows nothing of the Host the user asked it to forward to.
// Without --host, or when the message already names one, it is unchanged. The next step comes from the error's Hint,
// which writes the commands that take --host itself (Hint.NextFor); only a daemon that sends no Next, and a message
// that has no Hint, are searched for commands with hintCommand. "held by vesta free" is prose about who holds the
// cards, not a command, and stays as it is.
func forHost(msg string, hint *deploy.Hint) string {
	if hostName == "" || strings.Contains(msg, "--host") {
		return msg
	}
	msg = strings.ReplaceAll(msg, "not on this host", "not on "+hostName)
	if hint != nil && hint.Next != "" {
		return strings.Replace(msg, hint.NextFor(""), hint.NextFor(hostName), 1)
	}
	var b strings.Builder
	last := 0
	for _, m := range hintCommand.FindAllStringSubmatchIndex(msg, -1) {
		if strings.HasSuffix(msg[:m[0]], " by ") {
			continue
		}
		b.WriteString(msg[last:m[3]])
		b.WriteString(" --host " + hostName)
		last = m[3]
	}
	b.WriteString(msg[last:])
	return b.String()
}

// printJSON writes v as indented JSON.
func printJSON(out io.Writer, v any) error {
	enc := json.NewEncoder(out)
	enc.SetIndent("", "  ")
	return enc.Encode(v)
}
