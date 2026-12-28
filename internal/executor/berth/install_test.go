package berth

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/vestahq/vesta/internal/usersession"
)

// fakeRelease serves a shell script as the release binary. Its calls are logged to a file next to it.
func fakeRelease(t *testing.T) (url, sum, logPath string) {
	t.Helper()
	logPath = filepath.Join(t.TempDir(), "calls.log")
	script := []byte(fmt.Sprintf("#!/bin/sh\necho \"$@\" >> %s\n", logPath))
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write(script)
	}))
	t.Cleanup(srv.Close)
	h := sha256.Sum256(script)
	return srv.URL + "/berth-linux-amd64", hex.EncodeToString(h[:]), logPath
}

// recorder is a Runner that logs each command instead of running it.
type recorder struct{ calls []string }

func (r *recorder) run(_ context.Context, _ io.Writer, name string, args ...string) error {
	r.calls = append(r.calls, strings.Join(append([]string{name}, args...), " "))
	return nil
}

func assertCalls(t *testing.T, got, want []string) {
	t.Helper()
	if strings.Join(got, "\n") != strings.Join(want, "\n") {
		t.Errorf("commands:\n%s\nwant:\n%s", strings.Join(got, "\n"), strings.Join(want, "\n"))
	}
}

func TestInstallDownloadsVerifiesAndRunsBerth(t *testing.T) {
	url, sum, logPath := fakeRelease(t)
	dir := t.TempDir()
	bin := filepath.Join(dir, "bin", "berth")
	cfg := filepath.Join(dir, "cfg", "berth.toml")
	var out bytes.Buffer
	err := Install(context.Background(), InstallOptions{Bin: bin, ConfigPath: cfg, URL: url, SHA256: sum, Out: &out})
	if err != nil {
		t.Fatal(err)
	}
	info, err := os.Stat(bin)
	if err != nil {
		t.Fatal(err)
	}
	if info.Mode().Perm() != 0o755 {
		t.Errorf("binary mode = %v; want 0755", info.Mode().Perm())
	}
	if _, err := os.Stat(cfg); err != nil {
		t.Errorf("berth.toml not written: %v", err)
	}
	calls, err := os.ReadFile(logPath)
	if err != nil {
		t.Fatal(err)
	}
	want := "config check --config " + cfg + " --strict\nservice install\n"
	if string(calls) != want {
		t.Errorf("berth calls:\n%s\nwant:\n%s", calls, want)
	}
}

func TestInstallRefusesWrongChecksum(t *testing.T) {
	url, _, _ := fakeRelease(t)
	dir := t.TempDir()
	bin := filepath.Join(dir, "berth")
	err := Install(context.Background(), InstallOptions{
		Bin: bin, ConfigPath: filepath.Join(dir, "berth.toml"), URL: url,
		SHA256: strings.Repeat("0", 64), Out: &bytes.Buffer{},
	})
	if err == nil || !strings.Contains(err.Error(), "refusing to install") {
		t.Fatalf("err = %v; want a refusal", err)
	}
	if _, statErr := os.Stat(bin); statErr == nil {
		t.Error("binary written despite the checksum mismatch")
	}
}

func TestInstallKeepsExistingConfig(t *testing.T) {
	url, sum, _ := fakeRelease(t)
	dir := t.TempDir()
	cfg := filepath.Join(dir, "berth.toml")
	if err := os.WriteFile(cfg, []byte("# mine\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	err := Install(context.Background(), InstallOptions{
		Bin: filepath.Join(dir, "berth"), ConfigPath: cfg, URL: url, SHA256: sum, Out: &bytes.Buffer{},
	})
	if err != nil {
		t.Fatal(err)
	}
	got, err := os.ReadFile(cfg)
	if err != nil {
		t.Fatal(err)
	}
	if string(got) != "# mine\n" {
		t.Errorf("config overwritten: %q", got)
	}
}

func TestServiceConfigPathIgnoresBerthConfigEnv(t *testing.T) {
	if runtime.GOOS == "darwin" {
		t.Skip("darwin: ServiceConfigPath is under ~/Library/Application Support, not XDG_CONFIG_HOME (macOS Host, slice 2)")
	}
	xdg := t.TempDir()
	t.Setenv("XDG_CONFIG_HOME", xdg)
	t.Setenv("BERTH_CONFIG", "/etc/berth.toml")
	got, err := ServiceConfigPath()
	if err != nil {
		t.Fatal(err)
	}
	if want := filepath.Join(xdg, "berth", "berth.toml"); got != want {
		t.Errorf("ServiceConfigPath() = %q; want %q", got, want)
	}
}

func TestInstallFreshInstallDoesNotRestart(t *testing.T) {
	url, sum, _ := fakeRelease(t)
	dir := t.TempDir()
	bin := filepath.Join(dir, "berth")
	cfg := filepath.Join(dir, "berth.toml")
	rec := &recorder{}
	err := Install(context.Background(), InstallOptions{
		Bin: bin, ConfigPath: cfg, URL: url, SHA256: sum, Out: &bytes.Buffer{}, Run: rec.run,
	})
	if err != nil {
		t.Fatal(err)
	}
	assertCalls(t, rec.calls, []string{
		bin + " config check --config " + cfg + " --strict",
		bin + " service install",
	})
}

func TestInstallSameHashRerunKeepsBinaryAndDoesNotRestart(t *testing.T) {
	url, sum, _ := fakeRelease(t)
	dir := t.TempDir()
	bin := filepath.Join(dir, "berth")
	cfg := filepath.Join(dir, "berth.toml")
	opts := InstallOptions{Bin: bin, ConfigPath: cfg, URL: url, SHA256: sum, Out: &bytes.Buffer{}}
	if err := Install(context.Background(), opts); err != nil {
		t.Fatal(err)
	}
	old := time.Now().Add(-time.Hour).Truncate(time.Second)
	if err := os.Chtimes(bin, old, old); err != nil {
		t.Fatal(err)
	}
	rec := &recorder{}
	opts.Run = rec.run
	if err := Install(context.Background(), opts); err != nil {
		t.Fatal(err)
	}
	info, err := os.Stat(bin)
	if err != nil {
		t.Fatal(err)
	}
	if !info.ModTime().Equal(old) {
		t.Errorf("binary rewritten on a same-hash rerun: mtime %v, want %v", info.ModTime(), old)
	}
	assertCalls(t, rec.calls, []string{
		bin + " config check --config " + cfg + " --strict",
		bin + " service install",
	})
}

func TestInstallDifferentHashReplacesBinaryAndRestartsBerthd(t *testing.T) {
	url, sum, _ := fakeRelease(t)
	dir := t.TempDir()
	bin := filepath.Join(dir, "berth")
	cfg := filepath.Join(dir, "berth.toml")
	if err := os.WriteFile(bin, []byte("old berth"), 0o755); err != nil {
		t.Fatal(err)
	}
	rec := &recorder{}
	var out bytes.Buffer
	err := Install(context.Background(), InstallOptions{
		Bin: bin, ConfigPath: cfg, URL: url, SHA256: sum, Out: &out, Run: rec.run,
	})
	if err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(bin)
	if err != nil {
		t.Fatal(err)
	}
	h := sha256.Sum256(data)
	if got := hex.EncodeToString(h[:]); got != sum {
		t.Errorf("binary sha256 = %s after upgrade; want %s", got, sum)
	}
	assertCalls(t, rec.calls, []string{
		bin + " config check --config " + cfg + " --strict",
		bin + " service install",
		"systemctl --user restart berthd",
	})
	if !strings.Contains(out.String(), "restarted berthd") {
		t.Errorf("output does not report the restart:\n%s", out.String())
	}
}

func TestInstallRunsBinaryByAbsolutePath(t *testing.T) {
	url, sum, _ := fakeRelease(t)
	dir := t.TempDir()
	t.Chdir(dir)
	rec := &recorder{}
	err := Install(context.Background(), InstallOptions{
		Bin: "berth", ConfigPath: filepath.Join(dir, "berth.toml"), URL: url, SHA256: sum,
		Out: &bytes.Buffer{}, Run: rec.run,
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(rec.calls) == 0 {
		t.Fatal("no commands run")
	}
	name := strings.Fields(rec.calls[0])[0]
	if !filepath.IsAbs(name) || filepath.Base(name) != "berth" {
		t.Errorf("berth run as %q; want an absolute path to berth", name)
	}
}

func TestInstallServiceRefusesConfigOutsideServicePath(t *testing.T) {
	url, sum, _ := fakeRelease(t)
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	svc, err := ServiceConfigPath()
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	cfg := filepath.Join(dir, "berth.toml")
	bin := filepath.Join(dir, "berth")
	rec := &recorder{}
	err = Install(context.Background(), InstallOptions{
		Bin: bin, ConfigPath: cfg, URL: url, SHA256: sum, Service: true, Out: &bytes.Buffer{}, Run: rec.run,
	})
	if err == nil || !strings.Contains(err.Error(), cfg) || !strings.Contains(err.Error(), svc) {
		t.Fatalf("err = %v; want a refusal naming %s and %s", err, cfg, svc)
	}
	if _, statErr := os.Stat(bin); statErr == nil {
		t.Error("binary written despite the config path mismatch")
	}
	if len(rec.calls) != 0 {
		t.Errorf("commands run despite the config path mismatch: %v", rec.calls)
	}
}

func TestInstallServiceAcceptsServiceConfigPath(t *testing.T) {
	url, sum, _ := fakeRelease(t)
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	svc, err := ServiceConfigPath()
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	rec := &recorder{}
	err = Install(context.Background(), InstallOptions{
		Bin: filepath.Join(dir, "berth"), ConfigPath: svc, URL: url, SHA256: sum,
		Service: true, Out: &bytes.Buffer{}, Run: rec.run,
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(svc); err != nil {
		t.Errorf("berth.toml not written at the service path: %v", err)
	}
}

// A fresh Host has no ~/.config/systemd/user, which `berth service install` needs to write its unit into.
func TestInstallServiceCreatesSystemdUserDir(t *testing.T) {
	if runtime.GOOS == "darwin" {
		t.Skip("darwin: berth runs as a launchd agent there, there is no systemd user dir")
	}
	url, sum, _ := fakeRelease(t)
	cfgHome := t.TempDir()
	t.Setenv("XDG_CONFIG_HOME", cfgHome)
	svc, err := ServiceConfigPath()
	if err != nil {
		t.Fatal(err)
	}
	unitDir := filepath.Join(cfgHome, "systemd", "user")
	var existed bool
	run := func(_ context.Context, _ io.Writer, _ string, args ...string) error {
		if len(args) == 2 && args[0] == "service" && args[1] == "install" {
			_, statErr := os.Stat(unitDir)
			existed = statErr == nil
		}
		return nil
	}
	err = Install(context.Background(), InstallOptions{
		Bin: filepath.Join(t.TempDir(), "berth"), ConfigPath: svc, URL: url, SHA256: sum,
		Service: true, Out: &bytes.Buffer{}, Run: run,
	})
	if err != nil {
		t.Fatal(err)
	}
	if !existed {
		t.Errorf("%s did not exist when `berth service install` ran", unitDir)
	}
}

// A failed `berth service install` on a machine with no user session says why systemctl --user cannot work and what to
// do, instead of Berth's empty "daemon-reload failed:"; with a user session the failure is left as it is.
func TestInstallServiceFailureNamesTheMissingUserSession(t *testing.T) {
	url, sum, _ := fakeRelease(t)
	cfgHome := t.TempDir()
	t.Setenv("XDG_CONFIG_HOME", cfgHome)
	svc, err := ServiceConfigPath()
	if err != nil {
		t.Fatal(err)
	}
	failing := func(_ context.Context, _ io.Writer, _ string, args ...string) error {
		if len(args) == 2 && args[0] == "service" {
			return fmt.Errorf("berth service install: exit status 1")
		}
		return nil
	}
	for _, c := range []struct {
		name    string
		problem usersession.Problem
		want    []string
	}{
		{"no session", usersession.Problem{Reason: "XDG_RUNTIME_DIR is empty", Fix: "log in again"},
			[]string{"exit status 1", "systemctl --user cannot run here: XDG_RUNTIME_DIR is empty", "fix: log in again", "vesta doctor"}},
		{"session works", usersession.Problem{}, []string{"exit status 1"}},
	} {
		err := Install(context.Background(), InstallOptions{
			Bin: filepath.Join(t.TempDir(), "berth"), ConfigPath: svc, URL: url, SHA256: sum, Service: true, Out: &bytes.Buffer{},
			Run: failing, Session: func(context.Context) usersession.Problem { return c.problem },
		})
		if err == nil {
			t.Fatalf("%s: want the failure", c.name)
		}
		for _, w := range c.want {
			if !strings.Contains(err.Error(), w) {
				t.Errorf("%s: error %q lacks %q", c.name, err, w)
			}
		}
		if c.problem == (usersession.Problem{}) && strings.Contains(err.Error(), "systemctl --user cannot run here") {
			t.Errorf("%s: blamed the session when there is one: %v", c.name, err)
		}
	}
}

// A pinned binary already in place is kept without a download, so a re-run works offline.
func TestInstallPinnedBinaryInPlaceSkipsDownload(t *testing.T) {
	var hits atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		http.Error(w, "offline", http.StatusServiceUnavailable)
	}))
	t.Cleanup(srv.Close)
	dir := t.TempDir()
	bin := filepath.Join(dir, "berth")
	script := []byte("#!/bin/sh\n")
	if err := os.WriteFile(bin, script, 0o755); err != nil {
		t.Fatal(err)
	}
	h := sha256.Sum256(script)
	rec := &recorder{}
	err := Install(context.Background(), InstallOptions{
		Bin: bin, ConfigPath: filepath.Join(dir, "berth.toml"), URL: srv.URL + "/berth-linux-amd64",
		SHA256: hex.EncodeToString(h[:]), Out: &bytes.Buffer{}, Run: rec.run,
	})
	if err != nil {
		t.Fatal(err)
	}
	if n := hits.Load(); n != 0 {
		t.Errorf("%d HTTP requests; want none for a pinned binary already in place", n)
	}
	assertCalls(t, rec.calls, []string{
		bin + " config check --config " + filepath.Join(dir, "berth.toml") + " --strict",
		bin + " service install",
	})
}

// berthd comes back after any exit: the installed drop-in sets Restart=always.
func TestInstallServiceSetsRestartAlways(t *testing.T) {
	if runtime.GOOS == "darwin" {
		t.Skip("darwin: launchd, no systemd drop-in")
	}
	url, sum, _ := fakeRelease(t)
	cfgHome := t.TempDir()
	t.Setenv("XDG_CONFIG_HOME", cfgHome)
	svc, err := ServiceConfigPath()
	if err != nil {
		t.Fatal(err)
	}
	rec := &recorder{}
	err = Install(context.Background(), InstallOptions{
		Bin: filepath.Join(t.TempDir(), "berth"), ConfigPath: svc, URL: url, SHA256: sum,
		Service: true, Out: &bytes.Buffer{}, Run: rec.run,
	})
	if err != nil {
		t.Fatal(err)
	}
	got, err := os.ReadFile(filepath.Join(cfgHome, "systemd", "user", "berthd.service.d", "vesta.conf"))
	if err != nil || !strings.Contains(string(got), "Restart=always") || !strings.Contains(string(got), "RestartSec=2") {
		t.Errorf("drop-in = %q, %v; want Restart=always and RestartSec=2", got, err)
	}
}

// An arm64 Host gets Berth's arm64 binary, not the amd64 one that would not run there; an architecture Berth does not
// ship refuses before downloading.
func TestReleasePerArchitecture(t *testing.T) {
	for arch, file := range map[string]string{"amd64": "berth-linux-amd64", "arm64": "berth-linux-arm64"} {
		url, sum, ok := release(arch)
		if !ok || !strings.HasSuffix(url, "/"+ReleaseVersion+"/"+file) || len(sum) != 64 {
			t.Errorf("%s: %s %s %v", arch, url, sum, ok)
		}
	}
	if _, _, ok := release("riscv64"); ok {
		t.Fatal("riscv64 has no Berth binary")
	}
}
