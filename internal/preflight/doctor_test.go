package preflight

import (
	"context"
	"errors"
	"fmt"
	"runtime"
	"strings"
	"syscall"
	"testing"

	"github.com/vestahq/vesta/internal/config"
	"github.com/vestahq/vesta/internal/cookbook"
	"github.com/vestahq/vesta/internal/usersession"
)

// machineEnv is the machine of a stranger with everything in place: vesta on PATH, one RTX 4060, docker with the
// toolkit, a user session, a free port.
func machineEnv() Env {
	env := okEnv()
	env.Getenv = func(k string) string {
		return map[string]string{"PATH": "/usr/bin:/home/me/.local/bin", "HOME": "/home/me"}[k]
	}
	env.Executable = func() (string, error) { return "/home/me/.local/bin/vesta", nil }
	env.NvidiaGPUs = func(context.Context) ([]GPU, error) {
		return []GPU{{Name: "NVIDIA GeForce RTX 4060 Laptop GPU", MemMiB: 8188}}, nil
	}
	env.AMDGPUs = func() []string { return nil }
	env.DockerGPU = func(context.Context) (DockerGPU, error) { return DockerGPU{Runtimes: []string{"runc", "nvidia"}}, nil }
	env.UserSession = func(context.Context) usersession.Problem { return usersession.Problem{} }
	env.Linger = func(context.Context) (bool, error) { return true, nil }
	env.PortFree = func(string) error { return nil }
	return env
}

// nvidiaCatalog is catalog with real card names and one container recipe.
func nvidiaCatalog() *cookbook.Catalog {
	c := catalog("registry")
	c.Cards = map[string]cookbook.Card{
		"rtx-4060-laptop-8gb": {Name: "GeForce RTX 4060 Laptop GPU", Vendor: "nvidia", VRAMGB: 8},
		"rtx-3060-12gb":       {Name: "GeForce RTX 3060", Vendor: "nvidia", VRAMGB: 12},
		"rtx-3060-ti-8gb":     {Name: "GeForce RTX 3060 Ti", Vendor: "nvidia", VRAMGB: 8, Match: cookbook.CardMatch{Names: []string{"rtx3060ti"}}},
		"x86-64-avx2-cpu":     {Name: "x86-64 AVX2 CPU", Vendor: "cpu"},
	}
	for i := range c.Recipes {
		c.Recipes[i].Card = "rtx-4060-laptop-8gb"
	}
	return c
}

func hostWith(t *testing.T, cards ...string) config.Host {
	h := host(t)
	h.Cards = cards
	return h
}

func levelOf(t *testing.T, fs []Finding, check string) string {
	t.Helper()
	got := find(fs, check)
	if len(got) == 0 {
		t.Fatalf("no %q finding in %v", check, fs)
	}
	return got[0].Level
}

func TestMachineAllGood(t *testing.T) {
	fs := Machine(context.Background(), hostWith(t, "rtx-4060-laptop-8gb"), nvidiaCatalog(), machineEnv())
	for _, f := range fs {
		if f.Level != OK {
			t.Errorf("finding %v; want only ok", f)
		}
	}
	for _, check := range []string{"PATH", "gpu", "card", "docker gpu", "user session", "linger", "port"} {
		if len(find(fs, check)) == 0 {
			t.Errorf("no %s finding in %v", check, fs)
		}
	}
}

// Docker without the NVIDIA container toolkit is blocking and says how to get it; --deep proves it with a container.
func TestMachineDockerWithoutToolkit(t *testing.T) {
	env := machineEnv()
	env.DockerGPU = func(context.Context) (DockerGPU, error) { return DockerGPU{Runtimes: []string{"runc"}}, nil }
	fs := Machine(context.Background(), hostWith(t, "rtx-4060-laptop-8gb"), nvidiaCatalog(), env)
	got := find(fs, "docker")
	if len(got) != 1 || got[0].Level != Error || !strings.Contains(got[0].Message, "NVIDIA container toolkit is missing") ||
		!strings.Contains(got[0].Fix, "nvidia-ctk runtime configure") {
		t.Fatalf("docker findings %+v; want one error naming the toolkit and the fix", got)
	}

	// A CDI device counts as a GPU runtime.
	env.DockerGPU = func(context.Context) (DockerGPU, error) {
		return DockerGPU{Devices: []string{"nvidia.com/gpu=all"}}, nil
	}
	if lvl := levelOf(t, Machine(context.Background(), hostWith(t, "rtx-4060-laptop-8gb"), nvidiaCatalog(), env), "docker gpu"); lvl != OK {
		t.Errorf("CDI device: level %s; want ok", lvl)
	}

	env.DockerDeep = func(context.Context) error { return errors.New("could not select device driver") }
	fs = Machine(context.Background(), hostWith(t, "rtx-4060-laptop-8gb"), nvidiaCatalog(), env)
	if got := find(fs, "docker gpu"); len(got) != 1 || got[0].Level != Error || !strings.Contains(got[0].Message, "could not select device driver") {
		t.Errorf("--deep failure: %+v; want an error with docker's words", got)
	}
	env.DockerDeep = func(context.Context) error { return nil }
	if lvl := levelOf(t, Machine(context.Background(), hostWith(t, "rtx-4060-laptop-8gb"), nvidiaCatalog(), env), "docker gpu"); lvl != OK {
		t.Errorf("--deep success: level %s; want ok", lvl)
	}
}

// Docker without the NVIDIA runtime blocks nothing where no NVIDIA card is: a Mac (docker in Colima, no host.json yet,
// as vesta init asks) or an AMD machine.
func TestMachineDockerWithoutNVIDIACard(t *testing.T) {
	mac := machineEnv()
	mac.NvidiaGPUs = func(context.Context) ([]GPU, error) { return nil, errors.New("nvidia-smi: not found") }
	mac.DockerGPU = func(context.Context) (DockerGPU, error) { return DockerGPU{Runtimes: []string{"runc"}}, nil }
	mac.Sysctl = func(_ context.Context, key string) (string, error) {
		return map[string]string{"machdep.cpu.brand_string": "Apple M6", "hw.memsize": "25769803776"}[key], nil
	}
	for name, h := range map[string]config.Host{"no host.json": {Executor: config.ExecutorLocal}, "apple card": hostWith(t, "apple-m6-24gb")} {
		for _, f := range Machine(context.Background(), h, nil, mac) {
			if f.Level == Error || strings.HasPrefix(f.Check, "docker") {
				t.Errorf("Mac, %s: %v; want no docker finding and no error", name, f)
			}
		}
	}
	amd := mac
	amd.Sysctl = nil
	amd.AMDGPUs = func() []string { return []string{"1002:744c"} }
	if got := find(Machine(context.Background(), config.Host{}, nil, amd), "docker"); len(got) != 0 {
		t.Errorf("AMD, no host.json: %+v; want no docker finding", got)
	}
}

// A toolkit nobody needs (only Nix recipes, no container) is a warning; docker that does not answer is reported by the
// docker finding of Run, not twice.
func TestMachineDockerRuntimeFollowsTheRecipes(t *testing.T) {
	env := machineEnv()
	env.DockerGPU = func(context.Context) (DockerGPU, error) { return DockerGPU{}, nil }
	cat := nvidiaCatalog()
	cat.Recipes = cat.Recipes[1:] // the Nix recipe only
	if lvl := levelOf(t, Machine(context.Background(), hostWith(t, "rtx-4060-laptop-8gb"), cat, env), "docker"); lvl != Warn {
		t.Errorf("no container recipe: level %s; want warn", lvl)
	}
	env.DockerInfo = func(context.Context) error { return errors.New("down") }
	if got := find(Machine(context.Background(), hostWith(t, "rtx-4060-laptop-8gb"), nvidiaCatalog(), env), "docker"); len(got) != 0 {
		t.Errorf("docker down: %v; want Run's finding alone", got)
	}
}

func TestMachinePATH(t *testing.T) {
	env := machineEnv()
	env.Getenv = func(k string) string { return map[string]string{"PATH": "/usr/bin", "HOME": "/home/me"}[k] }
	fs := Machine(context.Background(), hostWith(t, "rtx-4060-laptop-8gb"), nvidiaCatalog(), env)
	got := find(fs, "PATH")
	if len(got) != 1 || got[0].Level != Warn || !strings.Contains(got[0].Message, "~/.local/bin is not on PATH") ||
		got[0].Fix != `add it in your shell profile: export PATH="$HOME/.local/bin:$PATH"` {
		t.Errorf("PATH findings %+v; want one warning with the export line", got)
	}
	// An absolute berth.bin in another directory is a second finding; one in the same directory is not.
	h := hostWith(t, "rtx-4060-laptop-8gb")
	h.Berth.Bin = "/opt/berth/berth"
	if got := find(Machine(context.Background(), h, nvidiaCatalog(), env), "PATH"); len(got) != 2 || !strings.Contains(got[1].Message, "`berth`") {
		t.Errorf("berth outside PATH: %+v; want vesta's and berth's", got)
	}
	h.Berth.Bin = "/home/me/.local/bin/berth"
	if got := find(Machine(context.Background(), h, nvidiaCatalog(), env), "PATH"); len(got) != 1 {
		t.Errorf("berth beside vesta: %+v; want one finding", got)
	}
}

// No GPU: Berth cannot run, and the message says whose card is unsupported instead of blaming a contested card.
func TestMachineNoGPU(t *testing.T) {
	env := machineEnv()
	env.NvidiaGPUs = func(context.Context) ([]GPU, error) { return nil, errors.New("exec: not found") }
	env.LookPath = func(f string) (string, error) {
		if f == "nvidia-smi" {
			return "", errors.New("not found")
		}
		return "/usr/bin/" + f, nil
	}
	fs := Machine(context.Background(), hostWith(t, "x86-64-avx2-cpu"), nvidiaCatalog(), env)
	got := find(fs, "gpu")
	if len(got) != 1 || got[0].Level != Error || !strings.Contains(got[0].Message, "not supported by Berth") ||
		!strings.Contains(got[0].Message, "nvidia-smi is not installed") || !strings.Contains(got[0].Message, "Apple Silicon") {
		t.Fatalf("gpu findings %+v; want a blocking Berth message", got)
	}
	// The local executor on a CPU card is fine; with a GPU card it cannot judge memory it cannot read.
	h := hostWith(t, "x86-64-avx2-cpu")
	h.Executor = config.ExecutorLocal
	if lvl := levelOf(t, Machine(context.Background(), h, nvidiaCatalog(), env), "gpu"); lvl != OK {
		t.Errorf("local executor, CPU card: level %s; want ok", lvl)
	}
	h = hostWith(t, "rtx-4060-laptop-8gb")
	h.Executor = config.ExecutorLocal
	got = find(Machine(context.Background(), h, nvidiaCatalog(), env), "gpu")
	if len(got) != 1 || got[0].Level != Error || !strings.Contains(got[0].Message, "no GPU can be read here") {
		t.Errorf("local executor, GPU card: %+v; want an error", got)
	}
}

func TestMachineCardVersusMachine(t *testing.T) {
	cat := nvidiaCatalog()
	fs := Machine(context.Background(), hostWith(t, "rtx-3060-12gb"), cat, machineEnv())
	got := find(fs, "card")
	if len(got) != 1 || got[0].Level != Error ||
		!strings.Contains(got[0].Message, "host.json cards is rtx-3060-12gb, but this machine has NVIDIA GeForce RTX 4060 Laptop GPU (8 GiB), which is rtx-4060-laptop-8gb") ||
		!strings.Contains(got[0].Fix, `["rtx-4060-laptop-8gb"]`) {
		t.Fatalf("card findings %+v; want the wrong card named with the right one", got)
	}
	// A card among several that matches is enough.
	if lvl := levelOf(t, Machine(context.Background(), hostWith(t, "rtx-3060-12gb", "rtx-4060-laptop-8gb"), cat, machineEnv()), "card"); lvl != OK {
		t.Errorf("one of two cards matches: level %s; want ok", lvl)
	}
	// "RTX 3060 Ti" is not mistaken for "RTX 3060".
	env := machineEnv()
	env.NvidiaGPUs = func(context.Context) ([]GPU, error) {
		return []GPU{{Name: "NVIDIA GeForce RTX 3060 Ti", MemMiB: 8192}}, nil
	}
	if ids := MatchCards(cat, GPU{Name: "NVIDIA GeForce RTX 3060 Ti", MemMiB: 8192}); fmt.Sprint(ids) != "[rtx-3060-ti-8gb]" {
		t.Errorf("matchCards = %v; want the Ti alone", ids)
	}
	// A GPU the Catalog does not know is a warning with the way to add it.
	env.NvidiaGPUs = func(context.Context) ([]GPU, error) { return []GPU{{Name: "NVIDIA Quadro P400", MemMiB: 2048}}, nil }
	if got := find(Machine(context.Background(), hostWith(t, "rtx-3060-12gb"), cat, env), "card"); len(got) != 1 || got[0].Level != Warn {
		t.Errorf("unknown GPU: %+v; want a warning", got)
	}
}

func TestMachineUserSessionAndLinger(t *testing.T) {
	env := machineEnv()
	env.UserSession = func(context.Context) usersession.Problem {
		return usersession.Problem{Reason: "XDG_RUNTIME_DIR is empty", Fix: "log in again"}
	}
	h := hostWith(t, "rtx-4060-laptop-8gb")
	got := find(Machine(context.Background(), h, nvidiaCatalog(), env), "user session")
	if len(got) != 1 || got[0].Level != Error || got[0].Fix != "log in again" {
		t.Errorf("Berth Host without a session: %+v; want an error with the fix", got)
	}
	h.Executor = config.ExecutorLocal
	if lvl := levelOf(t, Machine(context.Background(), h, nvidiaCatalog(), env), "user session"); lvl != Warn {
		t.Errorf("local executor without a session: level %s; want warn", lvl)
	}
	env = machineEnv()
	env.Linger = func(context.Context) (bool, error) { return false, nil }
	got = find(Machine(context.Background(), hostWith(t, "rtx-4060-laptop-8gb"), nvidiaCatalog(), env), "linger")
	if len(got) != 1 || got[0].Level != Warn || !strings.Contains(got[0].Fix, "loginctl enable-linger") {
		t.Errorf("linger off: %+v; want a warning with enable-linger", got)
	}
}

func TestMachinePort(t *testing.T) {
	h := hostWith(t, "rtx-4060-laptop-8gb")
	h.Listen = []string{"127.0.0.1:7700"}
	env := machineEnv()
	var tried []string
	env.PortFree = func(addr string) error { tried = append(tried, addr); return &listenError{syscall.EADDRINUSE} }
	env.DialSocket = func(string) error { return errors.New("refused") } // no vesta serve
	got := find(Machine(context.Background(), h, nvidiaCatalog(), env), "port")
	if len(got) != 1 || got[0].Level != Error || !strings.Contains(got[0].Message, "127.0.0.1:7700 is already in use") ||
		!strings.Contains(got[0].Fix, "sport = :7700") {
		t.Fatalf("busy port: %+v; want an error with how to find the holder", got)
	}
	// Our own vesta serve holding it is not a problem.
	env.DialSocket = func(string) error { return nil }
	if got := find(Machine(context.Background(), h, nvidiaCatalog(), env), "port"); len(got) != 1 || got[0].Level != OK || !strings.Contains(got[0].Message, "vesta serve") {
		t.Errorf("own port: %+v; want ok", got)
	}
	// No host.json: the default 7700.
	tried = nil
	Machine(context.Background(), config.Host{}, nil, env)
	if len(tried) != 1 || tried[0] != DefaultListen {
		t.Errorf("tried %v; want %s", tried, DefaultListen)
	}
}

// listenError is an error that wraps an errno the way net.Listen's does.
type listenError struct{ err error }

func (e *listenError) Error() string { return "listen tcp: " + e.err.Error() }
func (e *listenError) Unwrap() error { return e.err }

// The local executor starts container recipes on Linux, where docker runs them on the machine; elsewhere (a Mac) it
// says it cannot.
func TestMachineLocalExecutorAndContainerRecipes(t *testing.T) {
	h := hostWith(t, "rtx-4060-laptop-8gb")
	h.Executor = config.ExecutorLocal
	got := find(Machine(context.Background(), h, nvidiaCatalog(), machineEnv()), "executor")
	switch {
	case runtime.GOOS == "linux":
		if len(got) != 1 || got[0].Level != OK || !strings.Contains(got[0].Message, "which docker starts") {
			t.Errorf("executor findings %+v; want ok: docker starts them", got)
		}
	case len(got) != 1 || got[0].Level != Warn || !strings.Contains(got[0].Message, "run in a container"):
		t.Errorf("executor findings %+v; want a warning about container recipes", got)
	}
	if got := find(Machine(context.Background(), hostWith(t, "rtx-4060-laptop-8gb"), nvidiaCatalog(), machineEnv()), "executor"); len(got) != 0 {
		t.Errorf("Berth executor: %+v; want none", got)
	}
}

// A Host whose cards are all CPUs is labelled a CPU evaluation Host, first; any other Host is not.
func TestMachineLabelsACPUEvaluationHost(t *testing.T) {
	cat := nvidiaCatalog()
	cpu := cat.Cards["x86-64-avx2-cpu"]
	cpu.Backend = cookbook.BackendCPU
	cat.Cards["x86-64-avx2-cpu"] = cpu
	h := hostWith(t, "x86-64-avx2-cpu")
	h.Executor = config.ExecutorLocal
	fs := Machine(context.Background(), h, cat, machineEnv())
	if len(fs) == 0 || fs[0].Check != "evaluation" || fs[0].Level != OK || !strings.Contains(fs[0].Message, "CPU evaluation Host (x86-64-avx2-cpu)") {
		t.Errorf("first finding %+v; want the evaluation label", fs[0])
	}
	for _, cards := range [][]string{{"rtx-4060-laptop-8gb"}, {"x86-64-avx2-cpu", "rtx-4060-laptop-8gb"}} {
		if got := find(Machine(context.Background(), hostWith(t, cards...), cat, machineEnv()), "evaluation"); len(got) != 0 {
			t.Errorf("cards %v: %+v; want no evaluation label", cards, got)
		}
	}
}

// berthd's journal line is translated when the card is there but Berth will not take it.
func TestMachineTranslatesBerthsGPUInventory(t *testing.T) {
	env := machineEnv()
	env.DialSocket = func(string) error { return errors.New("refused") }
	env.NvidiaGPUs = func(context.Context) ([]GPU, error) { return nil, nil }
	env.AMDGPUs = func() []string { return []string{"1002:73bf"} }
	env.BerthLog = func(context.Context) string {
		return "started\n[ERROR] gpu inventory: no supported GPU backend: need nvidia-smi or Linux amdgpu with an RDNA3/RDNA4 discrete GPU\n"
	}
	got := find(Machine(context.Background(), hostWith(t, "rtx-4060-laptop-8gb"), nvidiaCatalog(), env), "berth gpu")
	if len(got) != 1 || got[0].Level != Error || !strings.Contains(got[0].Message, "not supported by Berth") || !strings.Contains(got[0].Fix, "gpu inventory: no supported GPU backend") {
		t.Errorf("berth gpu findings %+v; want the translated inventory error", got)
	}
	env.DialSocket = func(string) error { return nil } // berthd answers: its log is not read
	if got := find(Machine(context.Background(), hostWith(t, "rtx-4060-laptop-8gb"), nvidiaCatalog(), env), "berth gpu"); len(got) != 0 {
		t.Errorf("berthd up: %+v; want none", got)
	}
}

// Without host.json the machine checks still run, on the default port.
func TestMachineWithoutAHost(t *testing.T) {
	fs := Machine(context.Background(), config.Host{}, nil, machineEnv())
	for _, check := range []string{"PATH", "gpu", "port", "user session"} {
		if len(find(fs, check)) == 0 {
			t.Errorf("no %s finding without host.json: %v", check, fs)
		}
	}
}

// Docker's permission error gets the group fix, not the generic one.
func TestDockerPermissionDeniedFix(t *testing.T) {
	env := okEnv()
	env.DockerInfo = func(context.Context) error {
		return errors.New("docker info: permission denied while trying to connect to the Docker daemon socket")
	}
	got := find(Run(context.Background(), host(t), catalog("cookbook"), env), "docker")
	if len(got) != 1 || !strings.Contains(got[0].Fix, "usermod -aG docker") || !strings.Contains(got[0].Fix, "log out and in") {
		t.Errorf("docker findings %+v; want the docker group fix", got)
	}
}
