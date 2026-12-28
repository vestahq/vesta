package launch

import (
	"crypto/sha256"
	"encoding/hex"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/vestahq/vesta/internal/config"
	"github.com/vestahq/vesta/internal/cookbook"
	"github.com/vestahq/vesta/internal/executor"
	"github.com/vestahq/vesta/internal/fit/fittest"
	"github.com/vestahq/vesta/internal/install/mark"
)

const testRev = "4f0da7ac82069f402dc4efe401c40374c288350a"

// setup points XDG_STATE_HOME at a temp dir and returns a Host with an empty store.
func setup(t *testing.T) config.Host {
	t.Helper()
	t.Setenv("XDG_STATE_HOME", t.TempDir())
	return config.Host{Name: "test", Store: t.TempDir(), Adopted: map[string]string{}}
}

// put writes dir/name with body and returns the path.
func put(t *testing.T, dir, name, body string) string {
	t.Helper()
	p := filepath.Join(dir, name)
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
	return p
}

func TestRenderHostLaunch(t *testing.T) {
	h := setup(t)
	models := t.TempDir()
	put(t, models, "Inkling-2-Mini-NVFP4-q8.basalt", "w")
	h.Adopted["thinkingmachines/Inkling-2-Mini@"+testRev] = models
	bin := put(t, t.TempDir(), "basalt", "engine-bytes")
	sum := sha256.Sum256([]byte("engine-bytes"))
	l := cookbook.Launch{
		ID:      "basalt-test",
		Kind:    "host",
		Engine:  "basalt",
		Install: "file://" + bin + "#sha256=" + hex.EncodeToString(sum[:]),
		Command: []string{bin, "serve", "--model", "models/Inkling-2-Mini-NVFP4-q8.basalt"},
		Env:     map[string]string{"B": "2", "A": "1"},
		Port:    18101,
		Weights: []cookbook.Weights{{
			Repo: "thinkingmachines/Inkling-2-Mini", Revision: testRev,
			At: "models", Layout: "dir", Files: cookbook.OneOrMany{"Inkling-2-Mini-NVFP4-q8.basalt"},
		}},
	}
	c := &cookbook.Catalog{Launches: map[string]cookbook.Launch{l.ID: l}}
	r := cookbook.Recipe{ID: "rtx-5090-32gb/m.basalt.256k", Engine: "basalt-test@abc", Card: "rtx-5090-32gb"}

	spec, url, err := Render(h, c, r)
	if err != nil {
		t.Fatal(err)
	}
	wantDir := filepath.Join(os.Getenv("XDG_STATE_HOME"), "vesta", "run", "basalt-test")
	if spec.Name != "m.basalt.256k" || spec.Dir != wantDir {
		t.Fatalf("spec = %+v", spec)
	}
	if url != "http://127.0.0.1:18101" || spec.Container != "" {
		t.Fatalf("URL/Container = %q/%q", url, spec.Container)
	}
	if !slices.Equal(spec.Env, []string{"A=1", "B=2"}) {
		t.Fatalf("Env = %v", spec.Env)
	}
	if !slices.Equal(spec.Argv, l.Command) {
		t.Fatalf("Argv = %v, want %v", spec.Argv, l.Command)
	}
	link, err := os.Readlink(filepath.Join(wantDir, "models"))
	if err != nil {
		t.Fatal(err)
	}
	if link != models {
		t.Fatalf("symlink -> %q, want %q", link, models)
	}
}

func TestRenderHostRejectsChangedEngine(t *testing.T) {
	h := setup(t)
	bin := put(t, t.TempDir(), "basalt", "engine-bytes")
	l := cookbook.Launch{
		ID:      "b",
		Kind:    "host",
		Command: []string{bin},
		Install: "file://" + bin + "#sha256=" + strings.Repeat("0", 64),
		Port:    1,
	}
	c := &cookbook.Catalog{Launches: map[string]cookbook.Launch{"b": l}}
	_, _, err := Render(h, c, cookbook.Recipe{ID: "r/x", Engine: "b@0"})
	if err == nil || !strings.Contains(err.Error(), "changed since the launch was pinned") {
		t.Fatalf("err = %v, want the changed-engine error", err)
	}
}

// A Nix launch's ${nix} is its store path.
func TestRenderHostNixLaunch(t *testing.T) {
	h := setup(t)
	const out = "/nix/store/5n89s7534bd7c8zarvrjyxxdah72cmiw-strata-0.1.40.3"
	l := cookbook.Launch{ID: "strata", Kind: "host", Port: 8080, Install: "nix:" + out,
		Nix:     &cookbook.NixInstall{Package: "strata-0_1_40_3-sm86"},
		Command: []string{"${nix}/bin/strata-serve", "--config", "${nix}/share/x.json", "--port", "8080"}}
	c := &cookbook.Catalog{Launches: map[string]cookbook.Launch{"strata": l}}
	r := cookbook.Recipe{ID: "rtx-3090-24gb/m.strata.128k", Engine: "strata@0"}

	spec, _, err := Render(h, c, r)
	if err != nil {
		t.Fatal(err)
	}
	want := []string{out + "/bin/strata-serve", "--config", out + "/share/x.json", "--port", "8080"}
	if !slices.Equal(spec.Argv, want) {
		t.Fatalf("Argv = %v, want %v", spec.Argv, want)
	}
}

// An archive launch's ${engine} is the directory vesta install unpacked it in, under the data directory.
func TestRenderHostArchiveLaunch(t *testing.T) {
	h := setup(t)
	t.Setenv("XDG_DATA_HOME", t.TempDir())
	sha := strings.Repeat("ab", 32)
	l := cookbook.Launch{ID: "llama-cpp-metal", Kind: "host", Port: 8080,
		Install: "archive:https://example.com/e.tar.gz#sha256=" + sha, Archive: &cookbook.ArchiveInstall{},
		Command: []string{"${engine}/llama-server", "--port", "8080"}}
	c := &cookbook.Catalog{Launches: map[string]cookbook.Launch{"llama-cpp-metal": l}}
	r := cookbook.Recipe{ID: "rtx-3090-24gb/m.llama-cpp-metal.8k", Engine: "llama-cpp-metal@0"}

	spec, _, err := Render(h, c, r)
	if err != nil {
		t.Fatal(err)
	}
	dir := mark.EngineDir("llama-cpp-metal", sha)
	if want := []string{dir + "/llama-server", "--port", "8080"}; !slices.Equal(spec.Argv, want) {
		t.Fatalf("Argv = %v, want %v", spec.Argv, want)
	}
	if !strings.HasPrefix(dir, config.DataDir()+"/engines/llama-cpp-metal/") {
		t.Fatalf("engine dir %s", dir)
	}
}

// The Registry's Metal launches name their binary relative to where the archive unpacks ("llama-b11182/llama-server",
// no ${engine}): it is found there, not in the run directory, while the weights' paths stay relative to the run
// directory the engine starts in. Joined to the run directory, it failed with exit 127.
func TestRenderHostArchiveLaunchRelativeCommand(t *testing.T) {
	h := setup(t)
	t.Setenv("XDG_DATA_HOME", t.TempDir())
	sha := strings.Repeat("cd", 32)
	l := cookbook.Launch{ID: "llama.cpp-metal-q", Kind: "host", Port: 8080,
		Install: "archive:https://example.com/llama-b11182-bin-macos-arm64.tar.gz#sha256=" + sha, Archive: &cookbook.ArchiveInstall{},
		Command: []string{"llama-b11182/llama-server", "-m", "models/q/q.gguf", "--port", "8080"}}
	c := &cookbook.Catalog{Launches: map[string]cookbook.Launch{l.ID: l}}
	spec, _, err := Render(h, c, cookbook.Recipe{ID: "apple-m6-24gb/q.llama.cpp.32k", Engine: l.ID + "@0"})
	if err != nil {
		t.Fatal(err)
	}
	want := []string{mark.EngineDir(l.ID, sha) + "/llama-b11182/llama-server", "-m", "models/q/q.gguf", "--port", "8080"}
	if !slices.Equal(spec.Argv, want) {
		t.Fatalf("Argv = %v, want %v", spec.Argv, want)
	}
	if spec.Dir != mark.RunDir(l.ID) {
		t.Fatalf("Dir = %s, want the run directory %s", spec.Dir, mark.RunDir(l.ID))
	}
}

// A Python launch's ${engine} is the environment vesta install built from its lock, in command and in env; its ready
// probe goes with the Spec.
func TestRenderHostPythonLaunch(t *testing.T) {
	h := setup(t)
	t.Setenv("XDG_DATA_HOME", t.TempDir())
	py := &cookbook.PythonInstall{Version: "3.12", Lock: []string{"annotated-doc==0.0.7 --hash=sha256:" + strings.Repeat("ab", 32)}}
	l := cookbook.Launch{ID: "mlx-lm-metal", Kind: "host", Port: 8080, Python: py,
		Ready:   &cookbook.ReadyProbe{Health: "/health", Model: "default_model", Warm: true},
		Command: []string{"${engine}/bin/python", "-m", "mlx_lm", "server"},
		Env:     map[string]string{"HF_HUB_CACHE": "${engine}/hf-hub", "PYTHONNOUSERSITE": "1"}}
	c := &cookbook.Catalog{Launches: map[string]cookbook.Launch{"mlx-lm-metal": l}}
	r := cookbook.Recipe{ID: "apple-m2-16gb/m.mlx-lm-metal.8k", Engine: "mlx-lm-metal@0"}

	spec, _, err := Render(h, c, r)
	if err != nil {
		t.Fatal(err)
	}
	sha, _ := l.PythonLock()
	env := mark.EngineDir("mlx-lm-metal", sha)
	if want := []string{env + "/bin/python", "-m", "mlx_lm", "server"}; !slices.Equal(spec.Argv, want) {
		t.Fatalf("Argv = %v, want %v", spec.Argv, want)
	}
	if want := []string{"HF_HUB_CACHE=" + env + "/hf-hub", "PYTHONNOUSERSITE=1"}; !slices.Equal(spec.Env, want) {
		t.Fatalf("Env = %v, want %v", spec.Env, want)
	}
	if want := (executor.Ready{Health: "/health", Model: "default_model", Warm: true}); spec.Ready == nil || *spec.Ready != want {
		t.Fatalf("Ready = %+v, want %+v", spec.Ready, want)
	}

	l.Python = &cookbook.PythonInstall{Version: "3.12", Lock: []string{"annotated-doc>=0.0.7"}}
	c.Launches["mlx-lm-metal"] = l
	if _, _, err := Render(h, c, r); err == nil || !strings.Contains(err.Error(), "lock") {
		t.Fatalf("a lock that pins nothing rendered: %v", err)
	}
}

func TestRenderContainerLaunch(t *testing.T) {
	h := setup(t)
	gguf := "gguf/Inkling-2-Mini-3D-Coder-Q8_0.gguf"
	dir := filepath.Join(h.Store, "ccore", "Inkling-2-Mini-3D-Coder@"+testRev)
	fittest.PutWeights(t, h, cookbook.Weights{Repo: "ccore/Inkling-2-Mini-3D-Coder", Revision: testRev},
		map[string]int64{gguf: 1})
	digest := "b7aae6d85a7bca20154a82ee6537d37dd84af390f8c6e2495279978b45c60853"
	l := cookbook.Launch{
		ID:         "llama.cpp-b12651-inkling-2-mini-3d-coder-q8-0-64k-rtx-5090-32gb",
		Engine:     "llama.cpp",
		Image:      "llama-server:latest@sha256:" + digest,
		Entrypoint: cookbook.OneOrMany{"/app/llama-server"},
		Args:       []string{"-m", "/models/coder/" + gguf, "-c", "65536"},
		Port:       8080,
		Weights: []cookbook.Weights{{
			Repo: "ccore/Inkling-2-Mini-3D-Coder", Revision: testRev,
			At: "/models/coder", Layout: "dir", Files: cookbook.OneOrMany{gguf},
		}},
	}
	c := &cookbook.Catalog{Launches: map[string]cookbook.Launch{l.ID: l}}
	r := cookbook.Recipe{ID: "rtx-5090-32gb/inkling-2-mini.llama.cpp.64k", Engine: l.ID + "@" + digest[:12], Card: "rtx-5090-32gb"}

	spec, url, err := Render(h, c, r)
	if err != nil {
		t.Fatal(err)
	}
	wantArgv := []string{
		"docker", "run", "--rm",
		"--name", "vesta-inkling-2-mini.llama.cpp.64k",
		"--label", "vesta.deployment=inkling-2-mini.llama.cpp.64k",
		"--gpus", "all",
		"-p", "127.0.0.1:18200:8080",
		"-v", dir + ":/models/coder:ro",
		"--entrypoint", "/app/llama-server",
		"llama-server@sha256:" + digest,
		"-m", "/models/coder/" + gguf, "-c", "65536",
	}
	if !slices.Equal(spec.Argv, wantArgv) {
		t.Fatalf("argv:\n got %q\nwant %q", spec.Argv, wantArgv)
	}
	if spec.Container != "vesta-inkling-2-mini.llama.cpp.64k" || url != "http://127.0.0.1:18200" {
		t.Fatalf("Container/URL = %q/%q", spec.Container, url)
	}
}

// A container launch on a CPU card gets no --gpus: there is no GPU to give, and docker without the NVIDIA toolkit
// refuses the flag.
func TestRenderContainerLaunchOnACPUCard(t *testing.T) {
	h := setup(t)
	l := cookbook.Launch{ID: "llama.cpp-lfm3-cpu", Engine: "llama.cpp", Image: "img@sha256:ab", Port: 8080}
	c := &cookbook.Catalog{Launches: map[string]cookbook.Launch{l.ID: l},
		Cards: map[string]cookbook.Card{"x86-64-avx2-cpu": {Backend: cookbook.BackendCPU}, "rtx-5090-32gb": {Backend: "nvidia"}}}
	for card, gpus := range map[string]bool{"x86-64-avx2-cpu": false, "rtx-5090-32gb": true} {
		spec, _, err := Render(h, c, cookbook.Recipe{ID: card + "/lfm3.llama.cpp.32k", Engine: l.ID + "@ab", Card: card})
		if err != nil {
			t.Fatal(err)
		}
		if got := slices.Contains(spec.Argv, "--gpus"); got != gpus {
			t.Errorf("%s: argv %q has --gpus %v; want %v", card, spec.Argv, got, gpus)
		}
	}
}

func TestRenderContainerRejectsTwoEntrypoints(t *testing.T) {
	h := setup(t)
	l := cookbook.Launch{
		ID:         "x",
		Image:      "img@sha256:ab",
		Entrypoint: cookbook.OneOrMany{"a", "b"},
		Port:       1,
	}
	c := &cookbook.Catalog{Launches: map[string]cookbook.Launch{"x": l}}
	if _, _, err := Render(h, c, cookbook.Recipe{ID: "r/x", Engine: "x@ab"}); err == nil {
		t.Fatal("two entrypoint elements: want error")
	}
}

func TestRenderContainerCache(t *testing.T) {
	h := setup(t)
	l := cookbook.Launch{ID: "vllm-x", Image: "img@sha256:ab", Port: 8000, Cache: "/cache"}
	c := &cookbook.Catalog{Launches: map[string]cookbook.Launch{l.ID: l}}
	r := cookbook.Recipe{ID: "r/x", Engine: "vllm-x@ab"}
	spec, _, err := Render(h, c, r)
	if err != nil {
		t.Fatal(err)
	}
	dir := filepath.Join(os.Getenv("XDG_STATE_HOME"), "vesta", "cache", "vllm-x")
	if i := slices.Index(spec.Argv, dir+":/cache"); i < 1 || spec.Argv[i-1] != "-v" {
		t.Fatalf("argv %q has no read-write -v %s:/cache", spec.Argv, dir)
	}
	if fi, err := os.Stat(dir); err != nil || !fi.IsDir() {
		t.Fatalf("cache dir not created: %v", err)
	}

	l.Cache = "cache"
	c.Launches[l.ID] = l
	if _, _, err := Render(h, c, r); err == nil {
		t.Fatal("relative cache path: want error")
	}
}

func TestContainerName(t *testing.T) {
	if got, want := containerName("A.b"), "vesta--.b"; got != want {
		t.Fatalf("containerName = %q, want %q", got, want)
	}
}

func TestRenderHostRejectsBadWeightsAt(t *testing.T) {
	cases := []struct {
		name string
		ats  []string
		want string
	}{
		{"parent escape", []string{"../x"}, `"../x"`},
		{"empty", []string{""}, `""`},
		{"dot", []string{"."}, `"."`},
		{"nested", []string{"models", "models/x"}, `"models/x"`},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			h := setup(t)
			bin := put(t, t.TempDir(), "basalt", "x")
			var ws []cookbook.Weights
			for _, at := range tc.ats {
				ws = append(ws, cookbook.Weights{Repo: "thinkingmachines/Inkling-2-Mini", Revision: testRev, At: at, Layout: "dir"})
			}
			l := cookbook.Launch{ID: "b", Kind: "host", Command: []string{bin}, Port: 1, Weights: ws}
			c := &cookbook.Catalog{Launches: map[string]cookbook.Launch{"b": l}}
			_, _, err := Render(h, c, cookbook.Recipe{ID: "r/x", Engine: "b@0"})
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("err = %v, want it to name %s", err, tc.want)
			}
			if _, statErr := os.Lstat(filepath.Join(os.Getenv("XDG_STATE_HOME"), "vesta")); !os.IsNotExist(statErr) {
				t.Fatalf("state dir touched: %v", statErr)
			}
		})
	}
}

// A container launch's config file is written under the state dir and mounted read-only at its path; a host launch
// has no place for one, so Render refuses it.
func TestRenderConfigFile(t *testing.T) {
	h := setup(t)
	l := cookbook.Launch{ID: "tabby", Image: "img@sha256:ab", Port: 5000,
		Config: &cookbook.LaunchConfig{At: "/app/config.yml", Text: "network: {}\n"}}
	c := &cookbook.Catalog{Launches: map[string]cookbook.Launch{l.ID: l}}
	r := cookbook.Recipe{ID: "rtx-5090-32gb/m.tabbyapi.32k", Engine: "tabby@ab", Card: "rtx-5090-32gb"}
	spec, _, err := Render(h, c, r)
	if err != nil {
		t.Fatal(err)
	}
	file := filepath.Join(config.StateDir(), "run", spec.Container, "config.yml")
	if body, err := os.ReadFile(file); err != nil || string(body) != "network: {}\n" {
		t.Fatalf("config file = %q, %v", body, err)
	}
	if want := file + ":/app/config.yml:ro"; !slices.Contains(spec.Argv, want) {
		t.Fatalf("argv %v has no -v %s", spec.Argv, want)
	}

	l.Kind, l.Command = "host", []string{"/bin/true"}
	c.Launches[l.ID] = l
	if _, _, err := Render(h, c, r); err == nil || !strings.Contains(err.Error(), "config file") {
		t.Fatalf("err = %v, want a refusal naming the config file", err)
	}
}

func TestRenderContainerPortFollowsHost(t *testing.T) {
	h := setup(t)
	h.ContainerPort = 18250
	l := cookbook.Launch{ID: "vllm-x", Image: "img@sha256:ab", Port: 8000}
	c := &cookbook.Catalog{Launches: map[string]cookbook.Launch{l.ID: l}}
	spec, url, err := Render(h, c, cookbook.Recipe{ID: "r/x", Engine: "vllm-x@ab"})
	if err != nil {
		t.Fatal(err)
	}
	if i := slices.Index(spec.Argv, "127.0.0.1:18250:8000"); i < 1 || spec.Argv[i-1] != "-p" || url != "http://127.0.0.1:18250" {
		t.Fatalf("argv %q, url %q: want the container published on host.json's container_port 18250", spec.Argv, url)
	}
}
