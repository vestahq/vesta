package main

import (
	"archive/tar"
	"bufio"
	"bytes"
	"compress/gzip"
	"context"
	"errors"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/vestahq/vesta/internal/config"
	"github.com/vestahq/vesta/internal/cookbook"
	"github.com/vestahq/vesta/internal/preflight"
	"github.com/vestahq/vesta/internal/service"
	"github.com/vestahq/vesta/internal/usersession"
)

// initFixture is a throwaway home with an init environment that has one NVIDIA card and records what it was asked to do.
type initFixture struct {
	env      initEnv
	home     string
	registry int // times the Registry was fetched
	berth    int
	commands []string // what the service runner ran
	pinged   bool     // vesta serve "answers" once the service was started
}

func newInitFixture(t *testing.T, stdin string) *initFixture {
	t.Helper()
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git is not installed")
	}
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("XDG_CONFIG_HOME", filepath.Join(home, ".config"))
	t.Setenv("XDG_DATA_HOME", filepath.Join(home, ".local", "share"))
	t.Setenv("XDG_STATE_HOME", filepath.Join(home, ".local", "state"))
	f := &initFixture{home: home}
	spec := service.Spec{GOOS: "linux", UID: 1000, User: "me", Home: home, ConfigDir: filepath.Join(home, ".config"), Exe: filepath.Join(home, ".local", "bin", "vesta")}
	f.env = initEnv{
		goos: "linux", goarch: "amd64", home: home,
		in: bufio.NewReader(strings.NewReader(stdin)),
		pre: preflight.Env{
			LookPath: func(string) (string, error) { return "/usr/bin/x", nil },
			NvidiaGPUs: func(context.Context) ([]preflight.GPU, error) {
				return []preflight.GPU{{Name: "NVIDIA GeForce RTX 4060 Laptop GPU", MemMiB: 8188}}, nil
			},
			AMDGPUs: func() []string { return nil },
		},
		lookPath: func(name string) (string, error) {
			if name == "tailscale" {
				return "", errors.New("absent")
			}
			return "/usr/bin/" + name, nil
		},
		run: func(_ context.Context, name string, args ...string) (string, error) {
			f.commands = append(f.commands, name+" "+strings.Join(args, " "))
			if name == "systemctl" && len(args) > 1 && args[1] == "enable" {
				f.pinged = true
			}
			return "", nil
		},
		hostname: func() (string, error) { return "Alpaca.local", nil },
		now:      time.Now,
		sleep:    func(time.Duration) {},
		getRegistry: func(_ context.Context, repo registryRepo, _ bool) error {
			dir := repo.dir()
			f.registry++
			card := `{"id":"rtx-4060-laptop-8gb","name":"RTX 4060 Laptop","vendor":"nvidia","backend":"nvidia","vram_gb":8,"match":{"names":["RTX 4060 Laptop"]}}`
			small := `{"id":"rtx-3050-4gb","name":"RTX 3050","vendor":"nvidia","backend":"nvidia","vram_gb":4}`
			for id, body := range map[string]string{"rtx-4060-laptop-8gb": card, "rtx-3050-4gb": small} {
				p := filepath.Join(dir, "registry", "cards", "nvidia", id+".json")
				if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
					return err
				}
				if err := os.WriteFile(p, []byte(body), 0o644); err != nil {
					return err
				}
			}
			return nil
		},
		installBerth: func(context.Context, io.Writer) error { f.berth++; return nil },
		service:      func() (service.Spec, error) { return spec, nil },
		ping: func() error {
			if f.pinged {
				return nil
			}
			return errors.New("no daemon")
		},
		doctor: func(out io.Writer) error { io.WriteString(out, "doctor ran\n"); return nil },
		pair:   func(out io.Writer) error { io.WriteString(out, "pairing url\n"); return nil },
	}
	return f
}

func (f *initFixture) run(t *testing.T, o initOpts) (string, error) {
	t.Helper()
	var out bytes.Buffer
	err := runInitWith(context.Background(), o, f.env, &out)
	return out.String(), err
}

func TestInitDryRunChangesNothing(t *testing.T) {
	f := newInitFixture(t, "")
	out, err := f.run(t, initOpts{yes: true, dryRun: true})
	if err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	for _, want := range []string{"would clone", "would create the Cookbook", "would write " + config.DefaultPath(), "would install Berth", "would install and start the user service", "systemctl --user enable --now vesta.service"} {
		if !strings.Contains(out, want) {
			t.Errorf("output lacks %q:\n%s", want, out)
		}
	}
	entries, _ := os.ReadDir(f.home)
	if len(entries) != 0 {
		t.Errorf("a dry run wrote %v", entries)
	}
	if f.registry+f.berth != 0 || len(f.commands) != 0 {
		t.Errorf("a dry run fetched %d, installed berth %d, ran %v", f.registry, f.berth, f.commands)
	}
}

func TestInitWritesAHostAndAnotherRunChangesNothing(t *testing.T) {
	f := newInitFixture(t, "")
	out, err := f.run(t, initOpts{yes: true})
	if err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	h, err := config.Load(config.DefaultPath())
	if err != nil {
		t.Fatal(err)
	}
	if h.Name != "alpaca" || len(h.Cards) != 1 || h.Cards[0] != "rtx-4060-laptop-8gb" ||
		h.Cookbook != filepath.Join(f.home, "vesta-cookbook") || len(h.Registry) != 2 ||
		h.Registry[0].Name != "vesta" || h.Registry[0].Path != filepath.Join(f.home, ".local", "share", "vesta", "recipes-repo", "registry") ||
		h.Registry[1].Name != "sybil" || h.Registry[1].Path != filepath.Join(f.home, ".local", "share", "vesta", "registry-repo", "registry") ||
		h.Registry[0].Role != config.RoleUpstream || h.Registry[1].Role != config.RoleUpstream ||
		len(h.Listen) != 1 || h.Listen[0] != "127.0.0.1:7700" || h.Berth.Bin != filepath.Join(f.home, ".local", "bin", "berth") {
		t.Errorf("host.json = %+v", h)
	}
	if _, err := cookbook.Load(h.Cookbook, "cookbook"); err != nil {
		t.Errorf("the Cookbook does not load: %v", err)
	}
	unit, err := os.ReadFile(filepath.Join(f.home, ".config", "systemd", "user", "vesta.service"))
	if err != nil || !strings.Contains(string(unit), "ExecStart=%h/.local/bin/vesta serve") {
		t.Errorf("unit = %q, %v", unit, err)
	}
	for _, want := range []string{"doctor ran", "pairing url", "next: vesta try"} {
		if !strings.Contains(out, want) {
			t.Errorf("output lacks %q:\n%s", want, out)
		}
	}

	hostBefore, _ := os.ReadFile(config.DefaultPath())
	regs := f.registry
	out2, err := f.run(t, initOpts{yes: true})
	if err != nil {
		t.Fatalf("second run: %v\n%s", err, out2)
	}
	hostAfter, _ := os.ReadFile(config.DefaultPath())
	if !bytes.Equal(hostBefore, hostAfter) {
		t.Errorf("a second run changed host.json:\n%s\n%s", hostBefore, hostAfter)
	}
	if _, err := os.Stat(config.DefaultPath() + ".bak"); err == nil {
		t.Error("a second run made a host.json.bak")
	}
	if f.registry != regs || f.registry != 2 {
		t.Error("a second run fetched the Registry again")
	}
	if strings.Contains(out2, "restart") {
		t.Errorf("a second run restarted the service:\n%s", out2)
	}
}

func TestInitKeepsWhatHostJSONSaysAndBacksItUp(t *testing.T) {
	f := newInitFixture(t, "")
	path := config.DefaultPath()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	orig := `{"name": "mine", "timings": {"ready_timeout": "20m"}}`
	if err := os.WriteFile(path, []byte(orig), 0o644); err != nil {
		t.Fatal(err)
	}
	if out, err := f.run(t, initOpts{yes: true, noService: true}); err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	bak, err := os.ReadFile(path + ".bak")
	if err != nil || string(bak) != orig {
		t.Errorf("host.json.bak = %q, %v", bak, err)
	}
	h, err := config.Load(path)
	if err != nil {
		t.Fatal(err)
	}
	if h.Name != "mine" || h.Timings.ReadyTimeout == nil || h.Timings.ReadyTimeout.D() != 20*time.Minute || len(h.Cards) != 1 {
		t.Errorf("host = %+v", h)
	}
}

func TestInitStopsOnABlockingProblemBeforeWriting(t *testing.T) {
	f := newInitFixture(t, "")
	f.env.pre.NvidiaGPUs = func(context.Context) ([]preflight.GPU, error) { return nil, errors.New("nvidia-smi: not found") }
	f.env.pre.LookPath = func(string) (string, error) { return "", errors.New("absent") }
	out, err := f.run(t, initOpts{yes: true})
	if err == nil {
		t.Fatalf("init went on with no GPU:\n%s", out)
	}
	if !strings.Contains(out, "blocking") || !strings.Contains(out, "written nothing") || !strings.Contains(out, "--cpu") {
		t.Errorf("output = %s", out)
	}
	if entries, _ := os.ReadDir(f.home); len(entries) != 0 || f.registry != 0 {
		t.Errorf("init wrote %v and fetched %d times before stopping", entries, f.registry)
	}
}

func TestInitCPUWritesTheLocalExecutorAndCPUCard(t *testing.T) {
	f := newInitFixture(t, "")
	f.env.pre.NvidiaGPUs = func(context.Context) ([]preflight.GPU, error) { return nil, nil }
	f.env.getRegistry = func(_ context.Context, repo registryRepo, _ bool) error {
		dir := repo.dir()
		p := filepath.Join(dir, "registry", "cards", "cpu", cpuCard+".json")
		os.MkdirAll(filepath.Dir(p), 0o755)
		return os.WriteFile(p, []byte(`{"id":"`+cpuCard+`","name":"x86-64 AVX2 CPU","vendor":"cpu","backend":"cpu","vram_gb":0}`), 0o644)
	}
	if out, err := f.run(t, initOpts{yes: true, cpu: true, noService: true}); err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	h, err := config.Load(config.DefaultPath())
	if err != nil {
		t.Fatal(err)
	}
	if h.Executor != config.ExecutorLocal || len(h.Cards) != 1 || h.Cards[0] != cpuCard || f.berth != 0 {
		t.Errorf("host = %+v, berth installs = %d", h, f.berth)
	}
	// vesta try then picks LFM3 1.7B, which the Registry leaves unrated, over the rated LFM2.5 2.6B.
	if got, err := readStarter(h.Cookbook); err != nil || !slices.Equal(got, []string{"lfm3-1.7b"}) {
		t.Errorf("the Cookbook's starter.json = %v, %v; want [lfm3-1.7b]", got, err)
	}
}

// A machine with no systemd user session (a container, WSL) cannot get the service: a CPU Host, whose executor needs no
// session, still stops before writing anything, and says how to go on without the service.
func TestInitCPUWithoutAUserSessionStopsBeforeWriting(t *testing.T) {
	f := newInitFixture(t, "")
	f.env.pre.NvidiaGPUs = func(context.Context) ([]preflight.GPU, error) { return nil, nil }
	f.env.pre.UserSession = func(context.Context) usersession.Problem {
		return usersession.Problem{Reason: "systemctl is not on PATH", Fix: "run vesta on a systemd machine"}
	}
	out, err := f.run(t, initOpts{yes: true, cpu: true})
	if err == nil || !strings.Contains(out, "written nothing") || !strings.Contains(out, "--no-service") {
		t.Fatalf("err %v, output:\n%s", err, out)
	}
	if entries, _ := os.ReadDir(f.home); len(entries) != 0 || f.registry != 0 {
		t.Errorf("init wrote %v and fetched %d times before stopping", entries, f.registry)
	}
}

func TestInitAsksThreeQuestionsAtMost(t *testing.T) {
	f := newInitFixture(t, "\n\n\n")
	f.env.lookPath = func(name string) (string, error) { return "/usr/bin/" + name, nil } // tailscale is here
	f.env.run = func(_ context.Context, name string, args ...string) (string, error) {
		if name == "tailscale" {
			return "100.64.0.7\n", nil
		}
		f.pinged = true
		return "", nil
	}
	out, err := f.run(t, initOpts{})
	if err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	if n := strings.Count(out, "Right?") + strings.Count(out, "Where should your Cookbook") + strings.Count(out, "tailnet address"); n != 3 {
		t.Errorf("%d questions, want 3:\n%s", n, out)
	}
	h, _ := config.Load(config.DefaultPath())
	if len(h.Listen) != 1 {
		t.Errorf("an empty answer to the tailnet question listened on %v", h.Listen)
	}
}

func TestChooseCard(t *testing.T) {
	cat := &cookbook.Catalog{Cards: map[string]cookbook.Card{
		"rtx-4060-laptop-8gb": {Vendor: "nvidia", VRAMGB: 8, Name: "RTX 4060 Laptop"},
		"rtx-3050-4gb":        {Vendor: "nvidia", VRAMGB: 4, Name: "RTX 3050"},
		"rtx-3090-24gb":       {Vendor: "nvidia", VRAMGB: 24, Name: "RTX 3090"},
	}}
	for _, c := range []struct {
		gpu      preflight.GPU
		id       string
		estimate bool
	}{
		{preflight.GPU{Name: "NVIDIA GeForce RTX 4060 Laptop GPU", MemMiB: 8188}, "rtx-4060-laptop-8gb", false},
		{preflight.GPU{Name: "NVIDIA GeForce RTX 4070", MemMiB: 12282}, "rtx-4060-laptop-8gb", true}, // nearest smaller
	} {
		id, est, why := chooseCard(cat, hardware{nvidia: []preflight.GPU{c.gpu}})
		if id != c.id || est != c.estimate {
			t.Errorf("%s: got %q estimate %v (%s), want %q %v", c.gpu, id, est, why, c.id, c.estimate)
		}
	}
	if id, _, why := chooseCard(cat, hardware{nvidia: []preflight.GPU{{Name: "Tiny", MemMiB: 2048}}}); id != "" || why == "" {
		t.Errorf("a card smaller than every one got %q", id)
	}
}

func TestHostNameFrom(t *testing.T) {
	for in, want := range map[string]string{"Alpaca.local": "alpaca", "my_Box": "my-box", "": "vesta", "...": "vesta"} {
		if got := hostNameFrom(in); got != want {
			t.Errorf("hostNameFrom(%q) = %q, want %q", in, got, want)
		}
	}
}

func tarball(t *testing.T, files map[string]string) *bytes.Reader {
	t.Helper()
	var buf bytes.Buffer
	gz := gzip.NewWriter(&buf)
	tw := tar.NewWriter(gz)
	for name, body := range files {
		if err := tw.WriteHeader(&tar.Header{Name: name, Mode: 0o644, Size: int64(len(body)), Typeflag: tar.TypeReg}); err != nil {
			t.Fatal(err)
		}
		tw.Write([]byte(body))
	}
	tw.Close()
	gz.Close()
	return bytes.NewReader(buf.Bytes())
}

func TestUntarStripDropsTheTopDirectoryAndRefusesEscapes(t *testing.T) {
	dir := t.TempDir()
	if err := untarStrip(tarball(t, map[string]string{"owner-repo-abc/registry/cards/a.json": "{}", "owner-repo-abc/README.md": "hi"}), dir); err != nil {
		t.Fatal(err)
	}
	if b, err := os.ReadFile(filepath.Join(dir, "registry", "cards", "a.json")); err != nil || string(b) != "{}" {
		t.Errorf("a.json = %q, %v", b, err)
	}
	if err := untarStrip(tarball(t, map[string]string{"x/../../evil": "no"}), t.TempDir()); err == nil {
		t.Error("a path that leaves the directory was unpacked")
	}
}

func TestRegistryUpdatePullsAGitCloneFastForwardOnly(t *testing.T) {
	root := t.TempDir()
	clone := filepath.Join(root, "reg")
	os.MkdirAll(filepath.Join(clone, ".git"), 0o755)
	var calls [][]string
	old := gitRun
	gitRun = func(_ context.Context, args ...string) (string, error) { calls = append(calls, args); return "", nil }
	defer func() { gitRun = old }()
	h := config.Host{Registry: config.Registries{{Name: "registry", Path: filepath.Join(clone, "registry"), Role: config.RoleUpstream}}}
	var out bytes.Buffer
	if err := registryUpdate(context.Background(), h, &out); err != nil {
		t.Fatal(err)
	}
	if len(calls) != 1 || strings.Join(calls[0], " ") != "-C "+clone+" pull --ff-only --quiet" {
		t.Errorf("git calls = %v", calls)
	}
	gitRun = func(context.Context, ...string) (string, error) {
		return "fatal: not possible to fast-forward", errors.New("exit 128")
	}
	if err := registryUpdate(context.Background(), h, &out); err == nil || !strings.Contains(out.String(), "not possible to fast-forward") {
		t.Errorf("a failed pull: err %v, out %s", err, out.String())
	}
}

func TestServicePlans(t *testing.T) {
	spec := service.Spec{GOOS: "linux", UID: 1000, User: "me", Home: "/home/me", ConfigDir: "/home/me/.config", Exe: "/opt/bin/vesta"}
	body, err := spec.Render()
	if err != nil || !strings.Contains(string(body), "ExecStart=/opt/bin/vesta serve") || !strings.Contains(string(body), "KillMode=mixed") {
		t.Errorf("unit = %s, %v", body, err)
	}
	mac := service.Spec{GOOS: "darwin", UID: 501, Home: "/Users/me", Exe: "/Users/me/.local/bin/vesta"}
	plist, err := mac.Render()
	if err != nil || strings.Contains(string(plist), "@HOME@") || !strings.Contains(string(plist), "<string>/Users/me/.local/bin/vesta</string>") {
		t.Errorf("plist = %s, %v", plist, err)
	}
	plan, _ := mac.Install(true)
	if got := strings.Join(plan.Descs(), "\n"); !strings.Contains(got, "launchctl bootstrap gui/501 /Users/me/Library/LaunchAgents/app.getvesta.vesta.plist") {
		t.Errorf("plan = %s", got)
	}
	bad := spec
	bad.Exe = "/opt/my bin/vesta"
	if _, err := bad.Render(); err == nil {
		t.Error("a path with a space went into the unit")
	}
}

// macFixture is initFixture on a Mac mini with an Apple M6 and 24 GB, docker (Colima) on PATH without an NVIDIA
// runtime, and a Registry whose only M6 card is the 16 GB one.
func macFixture(t *testing.T) *initFixture {
	t.Helper()
	f := newInitFixture(t, "")
	f.env.goos, f.env.goarch = "darwin", "arm64"
	f.env.pre.NvidiaGPUs = func(context.Context) ([]preflight.GPU, error) { return nil, errors.New("nvidia-smi: not found") }
	f.env.pre.AMDGPUs = nil
	f.env.pre.Sysctl = func(_ context.Context, key string) (string, error) {
		return map[string]string{"machdep.cpu.brand_string": "Apple M6", "hw.memsize": "25769803776"}[key], nil
	}
	f.env.pre.DockerInfo = func(context.Context) error { return nil }
	f.env.pre.DockerGPU = func(context.Context) (preflight.DockerGPU, error) {
		return preflight.DockerGPU{Runtimes: []string{"io.containerd.runc.v2", "runc"}}, nil
	}
	spec := service.Spec{GOOS: "darwin", UID: 501, Home: f.home, Exe: filepath.Join(f.home, ".local", "bin", "vesta")}
	f.env.service = func() (service.Spec, error) { return spec, nil }
	f.env.run = func(_ context.Context, name string, args ...string) (string, error) {
		f.commands = append(f.commands, name+" "+strings.Join(args, " "))
		if name == "launchctl" && len(args) > 0 && args[0] == "bootstrap" {
			f.pinged = true
		}
		return "", nil
	}
	f.env.getRegistry = func(_ context.Context, repo registryRepo, _ bool) error {
		dir := repo.dir()
		f.registry++
		for id, body := range map[string]string{
			"apple-m6-16gb": `{"id":"apple-m6-16gb","name":"Apple M6","vendor":"apple","backend":"metal","vram_gb":16,"match":{"names":["applem6"]}}`,
			"apple-m4-24gb": `{"id":"apple-m4-24gb","name":"Apple M4","vendor":"apple","backend":"metal","vram_gb":24,"match":{"names":["applem4"]}}`,
		} {
			p := filepath.Join(dir, "registry", "cards", "apple", id+".json")
			if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
				return err
			}
			if err := os.WriteFile(p, []byte(body), 0o644); err != nil {
				return err
			}
		}
		return nil
	}
	return f
}

// On a Mac with docker but no NVIDIA runtime, init does not stop; it writes the Mac's own card (an M6 with 24 GB, which
// no card file names), not the nearest one the Registry has (apple-m4-24gb), and gives its Cookbook the Apple starter.
// A second run with the starter's recipe gone puts it back, in a commit of its own.
func TestInitOnAMac(t *testing.T) {
	f := macFixture(t)
	out, err := f.run(t, initOpts{yes: true})
	if err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	if strings.Contains(out, "NVIDIA container toolkit") {
		t.Errorf("init asked a Mac for the NVIDIA toolkit:\n%s", out)
	}
	h, err := config.Load(config.DefaultPath())
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(h.Cards, []string{"apple-m6-24gb"}) || h.ExecutorKind("darwin") != config.ExecutorLocal {
		t.Fatalf("host.json = %+v; want the apple-m6-24gb card", h)
	}
	starter := filepath.Join(h.Cookbook, "recipes/apple/apple-m6-24gb/lfm3-1.7b.llama.cpp.32k.json")
	if _, err := os.Stat(starter); err != nil {
		t.Fatalf("no Apple starter: %v", err)
	}
	if _, err := loadCatalogFrom(h.Cookbook, h.Registry, h.Cards); err != nil {
		t.Fatalf("the Cookbook does not pass its check: %v", err)
	}

	if err := os.Remove(starter); err != nil {
		t.Fatal(err)
	}
	gitOut(t, h.Cookbook, "commit", "-qam", "drop the starter")
	out, err = f.run(t, initOpts{yes: true})
	if err != nil {
		t.Fatalf("second run: %v\n%s", err, out)
	}
	if !strings.Contains(out, "add the Apple starter for apple-m6-24gb") {
		t.Errorf("second run:\n%s", out)
	}
	if _, err := os.Stat(starter); err != nil {
		t.Fatalf("the starter was not put back: %v", err)
	}
	if got := gitOut(t, h.Cookbook, "log", "-1", "--format=%s"); got != "Add the Apple starter for apple-m6-24gb" {
		t.Errorf("last commit %q", got)
	}
	if st := gitOut(t, h.Cookbook, "status", "--porcelain"); st != "" {
		t.Errorf("the Cookbook is left dirty:\n%s", st)
	}
}
