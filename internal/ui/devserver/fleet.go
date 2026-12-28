//go:build uidev

package main

import (
	"context"
	"fmt"
	"log"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"time"

	"github.com/vestahq/vesta/internal/clients"
	"github.com/vestahq/vesta/internal/config"
	"github.com/vestahq/vesta/internal/control"
	"github.com/vestahq/vesta/internal/cookbook"
	"github.com/vestahq/vesta/internal/cookbook/draft"
	"github.com/vestahq/vesta/internal/deploy"
	"github.com/vestahq/vesta/internal/endpoint"
	"github.com/vestahq/vesta/internal/fit"
	"github.com/vestahq/vesta/internal/fleet"
	"github.com/vestahq/vesta/internal/telemetry"
)

// devFleet builds this Host's Fleet: dev-peer, a second Host run in this process (devPeer); dev-old, an older vesta
// with no hello and no control routes; and dev-down, where nothing listens. selfURL and selfKeys let dev-peer call
// this Host back, as vicuna calls alpaca. withOld is false for the trio fixture, which leaves dev-old out. origin is
// the Cookbook's remote: dev-peer keeps a checkout of it and pulls it every peerPull, so a Pool saved on this Host
// reaches it a moment later, as it does a Host with pull_cookbook.
func devFleet(ctx context.Context, dir string, cat *cookbook.Live, selfURL string, selfKeys *clients.Keys,
	stopping <-chan struct{}, withOld bool, origin string, peerPull time.Duration) (*fleet.Fleet, error) {
	selfToken, err := selfKeys.Add("peer-"+peerHost, "peer")
	if err != nil {
		return nil, err
	}
	peerURL, peerKey, err := devPeer(ctx, filepath.Join(dir, "peer"), cat, selfURL, selfToken, stopping, origin, peerPull)
	if err != nil {
		return nil, err
	}
	old, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return nil, err
	}
	go func() {
		_ = (&http.Server{Handler: http.NotFoundHandler(), ReadHeaderTimeout: 10 * time.Second}).Serve(old)
	}()

	fl, err := fleet.Open(config.ConfigDir(), host)
	if err != nil {
		return nil, err
	}
	peers := []struct {
		peer  fleet.Peer
		token string
	}{
		{fleet.Peer{Name: peerHost, URL: peerURL, Cards: []string{peerCard}}, peerKey},
		{fleet.Peer{Name: oldHost, URL: "http://" + old.Addr().String(), Cards: []string{oldCard}}, fakeToken},
		{fleet.Peer{Name: downHost, URL: "http://127.0.0.1:9", Cards: []string{downCard}}, fakeToken}, // the discard port
	}
	if !withOld {
		peers = slices.Delete(peers, 1, 2)
	}
	for _, p := range peers {
		if err := fl.Put(p.peer); err != nil {
			return nil, err
		}
		if err := fl.SetToken(p.peer.Name, p.token); err != nil {
			return nil, err
		}
	}
	return fl, nil
}

// devPeer runs dev-peer in this process: its own Manager over a fake executor, its own telemetry, client keys and
// Fleet (this Host as its peer), behind a real endpoint. It returns the endpoint's URL and the key that calls it.
func devPeer(ctx context.Context, dir string, cat *cookbook.Live, selfURL, selfToken string,
	stopping <-chan struct{}, origin string, peerPull time.Duration) (string, string, error) {
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return "", "", err
	}
	checkout := filepath.Join(dir, "cookbook")
	if out, err := exec.Command("git", "clone", "-q", origin, checkout).CombinedOutput(); err != nil {
		return "", "", fmt.Errorf("git clone %s: %w: %s", origin, err, out)
	}
	go pullEvery(ctx, checkout, peerPull)
	h := config.Host{Name: peerHost, Cards: []string{peerCard}, Store: filepath.Join(dir, "store")}
	if err := writeStore(h.Store); err != nil {
		return "", "", err
	}
	st, err := telemetry.Open(filepath.Join(dir, "telemetry.db"))
	if err != nil {
		return "", "", err
	}
	if *week {
		const stem = "glimmer-9b.fake.128k"
		if err := seedWeek(st, time.Now(), weekHost{name: peerHost, total: 24 * gib, clients: []string{"omp", "peer-" + host + "/omp"},
			models: []weekModel{{stem, peerCard + "/" + stem, 8 * gib, 131}}}); err != nil {
			return "", "", err
		}
	}
	if err := seedPeer(st, time.Now()); err != nil {
		return "", "", err
	}
	if err := seedBusyPeer(st, time.Now(), "glimmer-9b.fake.128k"); err != nil {
		return "", "", err
	}
	keys, err := clients.OpenKeys(dir)
	if err != nil {
		return "", "", err
	}
	token, err := keys.Add("peer-"+host, "peer")
	if err != nil {
		return "", "", err
	}
	fl, err := fleet.Open(dir, peerHost)
	if err != nil {
		return "", "", err
	}
	if err := fl.Put(fleet.Peer{Name: host, URL: selfURL, Cards: []string{cardID}}); err != nil {
		return "", "", err
	}
	if err := fl.SetToken(host, selfToken); err != nil {
		return "", "", err
	}
	mgr := deploy.New(h, cat, newFakeExec(0, 0), st)
	go func() {
		if err := mgr.Watch(ctx); err != nil && ctx.Err() == nil {
			log.Printf("peer watch: %v", err)
		}
	}()
	room := func() fit.Report { return fit.Rooms(h, fit.Real, cat.Current(), st) }
	ctl := control.Handler(control.Deps{Host: h, Catalog: cat, Manager: mgr, Keys: keys, Store: st, Fleet: fl,
		Drafts: &draft.Store{Dir: checkout}, Stopping: stopping, Models: control.NewModelsSource(nil, room)})
	ep := endpoint.New(endpoint.Deps{Host: h, Catalog: cat, Manager: mgr, Keys: keys, Store: st, Fleet: fl, Speeds: st,
		Room: room, Control: ctl, Version: "dev", Stopping: stopping})
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return "", "", err
	}
	go func() { _ = (&http.Server{Handler: ep.Handler(), ReadHeaderTimeout: 10 * time.Second}).Serve(ln) }()
	return "http://" + ln.Addr().String(), token, nil
}

// pullEvery fast-forwards the checkout in dir to its remote every interval until ctx ends: a Host with pull_cookbook.
func pullEvery(ctx context.Context, dir string, interval time.Duration) {
	t := time.NewTicker(interval)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
			if out, err := exec.CommandContext(ctx, "git", "-C", dir, "pull", "-q", "--ff-only").CombinedOutput(); err != nil && ctx.Err() == nil {
				log.Printf("peer pull: %v: %s", err, out)
			}
		}
	}
}

// seedPeer gives dev-peer an hour of idle samples and 31 answers of its glimmer recipe at about 131 t/s, so its rail,
// charts and measured speed have data.
func seedPeer(st *telemetry.Store, now time.Time) error {
	for i := 0; i < 360; i++ {
		err := st.AddSample(telemetry.Sample{At: now.Add(-time.Hour + time.Duration(i)*10*time.Second), Host: peerHost,
			VRAMUsed: gib + uint64(i%5)<<20, VRAMTotal: 24 * gib, PowerW: 22, TempC: 41, RAMUsed: 12 * gib, RAMTotal: 32 * gib})
		if err != nil {
			return err
		}
	}
	const stem = "glimmer-9b.fake.128k"
	for i := 0; i < 31; i++ {
		err := st.AddRequest(telemetry.Request{At: now.Add(-50*time.Minute + time.Duration(i)*time.Minute), Host: peerHost,
			Deployment: stem, Recipe: peerCard + "/" + stem, Client: "omp", API: "chat", Status: 200, Outcome: "ok",
			PromptTokens: 900, OutputTokens: 300, TTFTMS: 180, DurationMS: 2480, PrefillTPS: 2100,
			DecodeTPS: 131.4 + float64(i%3) - 1})
		if err != nil {
			return err
		}
	}
	return nil
}
