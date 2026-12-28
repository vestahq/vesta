package main

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/vestahq/vesta/internal/config"
)

const rtxCard = `{"id":"rtx-4060-laptop-8gb","name":"RTX 4060 Laptop","vendor":"nvidia","backend":"nvidia","vram_gb":8,"match":{"names":["RTX 4060 Laptop"]}}`

// fakeTarballs answers each managed repo's tarball URL with a Registry holding one card, and records the URLs.
type fakeTarballs struct{ urls []string }

func (f *fakeTarballs) RoundTrip(r *http.Request) (*http.Response, error) {
	f.urls = append(f.urls, r.URL.String())
	var buf bytes.Buffer
	gz := gzip.NewWriter(&buf)
	tw := tar.NewWriter(gz)
	body := []byte(rtxCard)
	tw.WriteHeader(&tar.Header{Name: "repo-abc/registry/cards/nvidia/rtx-4060-laptop-8gb.json", Typeflag: tar.TypeReg, Mode: 0o644, Size: int64(len(body))})
	tw.Write(body)
	tw.Close()
	gz.Close()
	return &http.Response{StatusCode: 200, Status: "200 OK", Body: io.NopCloser(&buf), Header: http.Header{}}, nil
}

func useTarballs(t *testing.T) *fakeTarballs {
	t.Helper()
	ft := &fakeTarballs{}
	old := registryHTTP
	registryHTTP = &http.Client{Transport: ft}
	t.Cleanup(func() { registryHTTP = old })
	return ft
}

// useGit replaces gitRun: a clone writes a Registry with one card at its target, and every call is recorded.
func useGit(t *testing.T) *[]string {
	t.Helper()
	var calls []string
	old := gitRun
	gitRun = func(_ context.Context, args ...string) (string, error) {
		calls = append(calls, strings.Join(args, " "))
		if args[0] == "clone" {
			p := filepath.Join(args[len(args)-1], "registry", "cards", "nvidia", "rtx-4060-laptop-8gb.json")
			os.MkdirAll(filepath.Dir(p), 0o755)
			return "", os.WriteFile(p, []byte(rtxCard), 0o644)
		}
		return "", nil
	}
	t.Cleanup(func() { gitRun = old })
	return &calls
}

func readRegistries(t *testing.T) config.Registries {
	t.Helper()
	h, err := config.Load(config.DefaultPath())
	if err != nil {
		t.Fatal(err)
	}
	return h.Registry
}

func wantList(t *testing.T, rs config.Registries) {
	t.Helper()
	want := managedRegistries()
	if len(rs) != 2 || rs[0] != want[0] || rs[1] != want[1] || rs[0].Name != "vesta" || rs[1].Name != "sybil" {
		t.Errorf("registry = %+v, want the Vesta Registry then Sybil's, %+v", rs, want)
	}
}

func TestInitClonesBothRegistriesVestaFirst(t *testing.T) {
	f := newInitFixture(t, "")
	calls := useGit(t)
	f.env.getRegistry = func(ctx context.Context, repo registryRepo, git bool) error {
		if !git {
			t.Error("git is there, yet the tarball was asked for")
		}
		return cloneRegistry(ctx, repo)
	}
	if out, err := f.run(t, initOpts{yes: true, noService: true}); err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	if len(*calls) != 2 || !strings.Contains((*calls)[0], "https://github.com/vestahq/recipes") || !strings.Contains((*calls)[1], "sybil-solutions/local-ai-registry") {
		t.Errorf("git calls = %q", *calls)
	}
	wantList(t, readRegistries(t))
	for _, r := range managedRepos() {
		if _, err := os.Stat(filepath.Join(r.registryPath(), "cards")); err != nil {
			t.Errorf("%s is not cloned: %v", r.name, err)
		}
	}
}

func TestInitTarballFallbackForBothRegistries(t *testing.T) {
	f := newInitFixture(t, "")
	ft := useTarballs(t)
	f.env.lookPath = func(name string) (string, error) {
		if name == "git" || name == "tailscale" {
			return "", errors.New("absent")
		}
		return "/usr/bin/" + name, nil
	}
	f.env.getRegistry = func(ctx context.Context, repo registryRepo, git bool) error {
		if git {
			t.Error("no git, yet a clone was asked for")
		}
		return fetchRegistryTarball(ctx, repo)
	}
	if out, err := f.run(t, initOpts{yes: true, noService: true}); err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	if len(ft.urls) != 2 || !strings.Contains(ft.urls[0], "repos/vestahq/recipes/tarball") || !strings.Contains(ft.urls[1], "sybil-solutions/local-ai-registry/tarball") {
		t.Errorf("tarballs = %q", ft.urls)
	}
	wantList(t, readRegistries(t))
	for _, r := range managedRepos() {
		if _, err := os.Stat(filepath.Join(r.registryPath(), "cards", "nvidia", "rtx-4060-laptop-8gb.json")); err != nil {
			t.Errorf("%s is not unpacked: %v", r.name, err)
		}
	}
}

// A Host init set up before the Vesta Registry has the string form: a second run turns it into the list and fetches
// only the clone that is missing.
func TestInitSecondRunUpgradesTheStringForm(t *testing.T) {
	f := newInitFixture(t, "")
	f.env.getRegistry = func(ctx context.Context, repo registryRepo, git bool) error {
		f.registry++
		return cloneRegistry(ctx, repo)
	}
	useGit(t)
	p := filepath.Join(sybilRepo.registryPath(), "cards", "nvidia", "rtx-4060-laptop-8gb.json")
	os.MkdirAll(filepath.Dir(p), 0o755)
	os.WriteFile(p, []byte(rtxCard), 0o644)
	cook := filepath.Join(f.home, "vesta-cookbook")
	host := `{"name":"mine","cards":["rtx-4060-laptop-8gb"],"cookbook":"` + cook + `","registry":"` + sybilRepo.registryPath() + `"}`
	os.MkdirAll(filepath.Dir(config.DefaultPath()), 0o755)
	os.WriteFile(config.DefaultPath(), []byte(host), 0o644)

	out, err := f.run(t, initOpts{yes: true, dryRun: true})
	if err != nil || !strings.Contains(out, `"name": "vesta"`) {
		t.Fatalf("dry run: %v\n%s", err, out)
	}
	if got, _ := os.ReadFile(config.DefaultPath()); string(got) != host || f.registry != 0 {
		t.Fatalf("a dry run changed host.json to %s or fetched %d", got, f.registry)
	}
	if out, err := f.run(t, initOpts{yes: true, noService: true}); err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	wantList(t, readRegistries(t))
	if f.registry != 1 {
		t.Errorf("fetched %d Registries, want only the Vesta one", f.registry)
	}
	if bak, _ := os.ReadFile(config.DefaultPath() + ".bak"); string(bak) != host {
		t.Errorf("host.json.bak = %s", bak)
	}
}

func TestInitLeavesAHandWrittenRegistryListAlone(t *testing.T) {
	f := newInitFixture(t, "")
	dir := filepath.Join(f.home, "mine")
	os.MkdirAll(filepath.Join(dir, "cards"), 0o755)
	host := `{"name":"mine","cards":["x"],"cookbook":"` + filepath.Join(f.home, "vesta-cookbook") + `","registry":[{"name":"mine","path":"` + dir + `"}]}`
	os.MkdirAll(filepath.Dir(config.DefaultPath()), 0o755)
	os.WriteFile(config.DefaultPath(), []byte(host), 0o644)
	if out, err := f.run(t, initOpts{yes: true, noService: true}); err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	var m map[string]json.RawMessage
	b, _ := os.ReadFile(config.DefaultPath())
	json.Unmarshal(b, &m)
	if got := compactJSON(m["registry"]); got != `[{"name":"mine","path":"`+dir+`"}]` || f.registry != 0 {
		t.Errorf("registry = %s, fetched %d", got, f.registry)
	}
}

func TestRegistryUpdateOverBothClonesAndTarballs(t *testing.T) {
	f := newInitFixture(t, "")
	_ = f
	calls := useGit(t)
	ft := useTarballs(t)
	h := config.Host{Registry: managedRegistries()}
	// The Vesta Registry is a git clone, Sybil's an unpacked tarball.
	os.MkdirAll(filepath.Join(vestaRepo.dir(), ".git"), 0o755)
	os.MkdirAll(sybilRepo.registryPath(), 0o755)
	var out bytes.Buffer
	if err := registryUpdate(context.Background(), h, &out); err != nil {
		t.Fatalf("%v\n%s", err, out.String())
	}
	if len(*calls) != 1 || !strings.HasPrefix((*calls)[0], "-C "+vestaRepo.dir()+" pull") {
		t.Errorf("git calls = %q", *calls)
	}
	if len(ft.urls) != 1 || !strings.Contains(ft.urls[0], "local-ai-registry/tarball") {
		t.Errorf("tarballs = %q", ft.urls)
	}
	if _, err := os.Stat(filepath.Join(sybilRepo.registryPath(), "cards", "nvidia", "rtx-4060-laptop-8gb.json")); err != nil {
		t.Errorf("Sybil's tarball is not unpacked: %v", err)
	}
	// Now the other way round: the Vesta Registry without git is replaced by its tarball.
	os.RemoveAll(filepath.Join(vestaRepo.dir(), ".git"))
	out.Reset()
	if err := registryUpdate(context.Background(), h, &out); err != nil {
		t.Fatalf("%v\n%s", err, out.String())
	}
	if len(ft.urls) != 3 || !strings.Contains(ft.urls[1], "repos/vestahq/recipes/tarball") || !strings.Contains(out.String(), "vesta: replaced by the newest tarball") {
		t.Errorf("tarballs = %q, output %s", ft.urls, out.String())
	}
}

func TestRegistryFindingWarnsWithoutTheVestaRegistry(t *testing.T) {
	newInitFixture(t, "")
	sybil := config.Registries{{Name: "sybil", Path: sybilRepo.registryPath()}}
	got := registryFinding(config.Host{Registry: sybil})
	if len(got) != 1 || got[0].Level != "warn" || !strings.Contains(got[0].Fix, "vesta init") || !strings.Contains(got[0].Fix, vestaRepo.registryPath()) {
		t.Errorf("finding = %+v", got)
	}
	if got := registryFinding(config.Host{Registry: managedRegistries()}); got != nil {
		t.Errorf("a Host with the list warns: %+v", got)
	}
	if got := registryFinding(config.Host{Registry: config.Registries{{Name: "mine", Path: vestaRepo.registryPath()}}}); got != nil {
		t.Errorf("a Host with init's recipes clone warns: %+v", got)
	}
}
