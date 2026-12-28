package preflight

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"sort"
	"strings"
	"syscall"
	"time"

	"github.com/vestahq/vesta/internal/config"
	"github.com/vestahq/vesta/internal/cookbook"
	"github.com/vestahq/vesta/internal/executor/berth"
	"github.com/vestahq/vesta/internal/executor/local"
	"github.com/vestahq/vesta/internal/usersession"
)

// GPU is one NVIDIA card nvidia-smi lists.
type GPU struct {
	Name   string
	MemMiB uint64
}

// GiB is the card's memory in whole GiB, the way a card file counts it.
func (g GPU) GiB() int { return int((g.MemMiB + 512) / 1024) }

func (g GPU) String() string { return fmt.Sprintf("%s (%d GiB)", g.Name, g.GiB()) }

// DockerGPU is what `docker info` says docker can hand to a container.
type DockerGPU struct {
	Runtimes []string // the names of docker's runtimes
	Devices  []string // the CDI device ids docker discovered, "nvidia.com/gpu=all"
}

// NVIDIA reports whether docker can give a container an NVIDIA card: the nvidia runtime, or an nvidia.com CDI device.
func (d DockerGPU) NVIDIA() bool {
	return slices.Contains(d.Runtimes, "nvidia") || slices.ContainsFunc(d.Devices, func(id string) bool { return strings.HasPrefix(id, "nvidia.com/") })
}

// ToolkitFix is how to get the NVIDIA container toolkit, for the distro this finding is most often read on.
const ToolkitFix = "https://docs.nvidia.com/datacenter/cloud-native/container-toolkit/latest/install-guide.html  " +
	"(Ubuntu: sudo apt install nvidia-container-toolkit && sudo nvidia-ctk runtime configure --runtime=docker && sudo systemctl restart docker)"

// DeepImage is the image `vesta doctor --deep` runs with --gpus all: small, and docker's NVIDIA runtime puts nvidia-smi
// in any container.
const DeepImage = "ubuntu:24.04"

// DefaultListen is where vesta serve listens when host.json lists nothing (a Host without a host.json yet).
const DefaultListen = "127.0.0.1:7700"

// Machine runs the checks `vesta doctor` adds to Run's: the ones about the machine more than the files, each with the
// command that fixes it and never a sudo Vesta runs itself. h is the zero Host and cat nil when host.json did not load;
// the checks that need them are then left out.
func Machine(ctx context.Context, h config.Host, cat *cookbook.Catalog, env Env) []Finding {
	out := evaluation(h, cat)
	out = append(out, pathDirs(h, env)...)
	gpus, nvidia := gpuChecks(ctx, h, cat, env)
	out = append(out, gpus...)
	out = append(out, dockerRuntime(ctx, h, cat, env, nvidia)...)
	out = append(out, userSession(ctx, h, env)...)
	out = append(out, port(h, env)...)
	out = append(out, executorRecipes(h, cat)...)
	return out
}

// pathDirs warns when the directory of the vesta binary, or of an absolute berth.bin, is not on PATH: the shell does not
// find the command by its name, and nothing in the install says so.
func pathDirs(h config.Host, env Env) []Finding {
	if env.Getenv == nil || env.Executable == nil {
		return nil
	}
	dirs := filepath.SplitList(env.Getenv("PATH"))
	on := func(dir string) bool {
		return slices.ContainsFunc(dirs, func(d string) bool { return d != "" && filepath.Clean(d) == filepath.Clean(dir) })
	}
	home := env.Getenv("HOME")
	show := func(dir string) string {
		if home != "" && (dir == home || strings.HasPrefix(dir, home+"/")) {
			return "~" + strings.TrimPrefix(dir, home)
		}
		return dir
	}
	fixFor := func(dir string) string {
		d := show(dir)
		if strings.HasPrefix(d, "~") {
			d = "$HOME" + d[1:]
		}
		return fmt.Sprintf("add it in your shell profile: export PATH=%q", d+":$PATH")
	}
	var out []Finding
	checked := map[string]bool{}
	check := func(name, bin string) {
		dir := filepath.Dir(bin)
		if checked[dir] {
			return
		}
		checked[dir] = true
		if on(dir) {
			out = append(out, Finding{Level: OK, Check: "PATH", Message: fmt.Sprintf("%s is on PATH (%s)", show(dir), name)})
			return
		}
		out = append(out, Finding{Warn, "PATH", fmt.Sprintf("%s is not on PATH, so typing `%s` in a shell does not find it", show(dir), name), fixFor(dir)})
	}
	if exe, err := env.Executable(); err == nil {
		check("vesta", exe)
	}
	if h.ExecutorKind(runtime.GOOS) == config.ExecutorBerth {
		if bin := berth.BinPath(h.Berth); filepath.IsAbs(bin) {
			check("berth", bin)
		}
	}
	return out
}

// hostCards is the Catalog's card of each id of h.Cards the Catalog knows.
func hostCards(h config.Host, cat *cookbook.Catalog) []cookbook.Card {
	if cat == nil {
		return nil
	}
	var cards []cookbook.Card
	for _, id := range h.Cards {
		if c, ok := cat.Cards[id]; ok {
			c.ID = id
			cards = append(cards, c)
		}
	}
	return cards
}

// gpuChecks says whether this machine has a GPU Vesta can run on and whether it is the card host.json names. nvidia is
// true when an NVIDIA card was seen; never on a Mac, whose card appleCard checks.
func gpuChecks(ctx context.Context, h config.Host, cat *cookbook.Catalog, env Env) (out []Finding, nvidia bool) {
	if env.Sysctl != nil {
		return nil, false
	}
	if env.NvidiaGPUs == nil && env.AMDGPUs == nil {
		return nil, false
	}
	var nv []GPU
	var nvErr error
	if env.NvidiaGPUs != nil {
		nv, nvErr = env.NvidiaGPUs(ctx)
	}
	var amd []string
	if env.AMDGPUs != nil {
		amd = env.AMDGPUs()
	}
	kind := h.ExecutorKind(runtime.GOOS)
	switch {
	case len(nv) == 0 && len(amd) == 0:
		return noGPU(h, cat, env, kind, nvErr), false
	case len(nv) > 0:
		out = append(out, cardVsMachine(h, cat, nv)...)
	default:
		out = append(out, Finding{Level: OK, Check: "gpu", Message: fmt.Sprintf("%s found; Vesta does not support AMD yet (Berth runs RDNA3 and RDNA4 cards and the Phoenix APU only, and tells at start if this one is not)", plural(len(amd), "AMD GPU"))})
	}
	nvidia = len(nv) > 0
	if kind == config.ExecutorBerth && env.BerthLog != nil && env.DialSocket != nil && env.DialSocket(berth.SocketPath(h.Berth)) != nil {
		if f, ok := berthInventory(env.BerthLog(ctx)); ok {
			out = append(out, f)
		}
	}
	return out, nvidia
}

func plural(n int, noun string) string {
	if n == 1 {
		return "1 " + noun
	}
	return fmt.Sprintf("%d %ss", n, noun)
}

// noGPU is the finding of a machine with no NVIDIA and no AMD card: an error when the Host needs one (Berth does; so
// does any card of host.json that has memory of its own), else a note that only CPU recipes run.
func noGPU(h config.Host, cat *cookbook.Catalog, env Env, kind string, nvErr error) []Finding {
	expects := cat == nil || len(h.Cards) == 0
	for _, c := range hostCards(h, cat) {
		if c.VRAMGB > 0 {
			expects = true
		}
	}
	why := "nvidia-smi lists no card"
	if _, err := env.LookPath("nvidia-smi"); err != nil {
		why = "nvidia-smi is not installed"
	} else if nvErr != nil {
		why = "nvidia-smi fails: " + firstLine(nvErr.Error())
	}
	switch {
	case kind == config.ExecutorBerth:
		return []Finding{{Error, "gpu", fmt.Sprintf("this card is not supported by Berth: %s and no AMD GPU is present. Vesta supports NVIDIA cards on Linux and Apple Silicon on macOS (AMD RDNA3 and RDNA4 is not supported yet), "+
			"and cannot start a model here", why),
			"run Vesta on a machine with a supported card, or install its driver if it has one (nvidia-smi must work)"}}
	case expects:
		return []Finding{{Error, "gpu", fmt.Sprintf("no GPU can be read here (%s), so vesta up and vesta fit cannot judge the card's memory", why),
			"install the NVIDIA driver (nvidia-smi must work), or name the card of this machine in host.json"}}
	}
	return []Finding{{Level: OK, Check: "gpu", Message: "no GPU; only recipes that run on the CPU can start"}}
}

// berthInventory turns the last "gpu inventory:" line of berthd's log into a finding about its GPU backend.
func berthInventory(log string) (Finding, bool) {
	var line string
	for _, l := range strings.Split(log, "\n") {
		if strings.Contains(l, "gpu inventory:") {
			line = strings.TrimSpace(l)
		}
	}
	if line == "" {
		return Finding{}, false
	}
	if strings.Contains(line, "no supported GPU backend") {
		return Finding{Error, "berth gpu", "this card is not supported by Berth: its GPU inventory found no backend it can use (it runs NVIDIA cards, AMD RDNA3 and RDNA4, and the Phoenix APU)",
			"run Vesta on a machine with a supported card; Berth's own line: " + line}, true
	}
	return Finding{Error, "berth gpu", "Berth's GPU inventory failed: " + line, "fix what it reports, then `systemctl --user restart berthd`"}, true
}

// cardVsMachine compares host.json's cards with the NVIDIA cards in the machine. A card of the Catalog matches a GPU
// when its name (or one of match.names) is in the GPU's name and its memory is within 1 GiB.
func cardVsMachine(h config.Host, cat *cookbook.Catalog, nv []GPU) []Finding {
	var out []Finding
	for _, g := range nv {
		out = append(out, Finding{Level: OK, Check: "gpu", Message: g.String()})
	}
	if cat == nil || len(h.Cards) == 0 {
		return out
	}
	machine := map[string]bool{}
	for _, g := range nv {
		for _, id := range MatchCards(cat, g) {
			machine[id] = true
		}
	}
	var hit []string
	for _, id := range h.Cards {
		if machine[id] {
			hit = append(hit, id)
		}
	}
	if len(hit) > 0 {
		return append(out, Finding{Level: OK, Check: "card", Message: fmt.Sprintf("%s is the card in this machine (%s)", strings.Join(hit, ", "), nv[0])})
	}
	var guess []string
	for _, g := range nv {
		guess = append(guess, MatchCards(cat, g)...)
	}
	if len(guess) == 0 {
		return append(out, Finding{Warn, "card", fmt.Sprintf("no card of the Catalog matches %s; host.json cards is %s", nv[0], strings.Join(h.Cards, ", ")),
			"name the nearest card in host.json cards (the answers are then estimates), or add a card file for it to the Cookbook (cards/nvidia/ID.json)"})
	}
	return append(out, Finding{Error, "card", fmt.Sprintf("host.json cards is %s, but this machine has %s, which is %s: every fit and every model list answers for another card",
		strings.Join(h.Cards, ", "), nv[0], strings.Join(guess, " or ")),
		fmt.Sprintf("set cards in host.json to [%q]", guess[0])})
}

// MatchCards is the ids of the NVIDIA cards of cat that g is: the longest matching name wins, so "RTX 3060 Ti" is not
// taken for "RTX 3060".
func MatchCards(cat *cookbook.Catalog, g GPU) []string {
	smi := normName(g.Name)
	var ids []string
	best := 0
	for id, c := range cat.Cards {
		if c.Vendor != "nvidia" || abs(c.VRAMGB-g.GiB()) > 1 {
			continue
		}
		for _, name := range append([]string{c.Name}, c.Match.Names...) {
			n := normName(name)
			if n == "" || !strings.Contains(smi, n) || len(n) < best {
				continue
			}
			if len(n) > best {
				best, ids = len(n), nil
			}
			if !slices.Contains(ids, id) {
				ids = append(ids, id)
			}
		}
	}
	sort.Strings(ids)
	return ids
}

func abs(n int) int {
	if n < 0 {
		return -n
	}
	return n
}

// normName is name in lower case with only letters and digits, how card names and nvidia-smi's compare.
func normName(name string) string {
	var b strings.Builder
	for _, r := range strings.ToLower(name) {
		if r >= 'a' && r <= 'z' || r >= '0' && r <= '9' {
			b.WriteRune(r)
		}
	}
	return b.String()
}

func firstLine(s string) string {
	first, _, _ := strings.Cut(strings.TrimSpace(s), "\n")
	return first
}

// dockerRuntime checks that docker can give a container the NVIDIA card: the toolkit's runtime (or a CDI device) is
// registered, and with --deep a container run with --gpus all sees it. An error when containers are what the Host's
// recipes use, a warning otherwise. Nothing when docker does not answer (the docker finding says so) or no NVIDIA card is
// expected: on a Mac (its docker runs in a VM no GPU reaches), or on a machine with no NVIDIA card and a host.json that
// names none.
func dockerRuntime(ctx context.Context, h config.Host, cat *cookbook.Catalog, env Env, nvidiaFound bool) []Finding {
	if env.DockerGPU == nil || env.Sysctl != nil {
		return nil
	}
	nvidia := false
	for _, c := range hostCards(h, cat) {
		nvidia = nvidia || c.Vendor == "nvidia"
	}
	if cat == nil || len(h.Cards) == 0 {
		nvidia = nvidiaFound // no host.json: a machine with an NVIDIA card is on its way to one that names it
	}
	if !nvidia {
		return nil
	}
	if _, err := env.LookPath("docker"); err != nil || env.DockerInfo != nil && env.DockerInfo(ctx) != nil {
		return nil
	}
	level := Warn
	if cat == nil {
		level = Error
	} else if docker, _ := needs(h, cat); docker.own+docker.registry > 0 {
		level = Error
	}
	info, err := env.DockerGPU(ctx)
	if err != nil {
		return []Finding{{Warn, "docker gpu", "cannot read docker's runtimes: " + err.Error(), "run `docker info` and fix what it reports"}}
	}
	if !info.NVIDIA() {
		return []Finding{{level, "docker", "the NVIDIA container toolkit is missing (docker has no gpu runtime): models in containers cannot see the card", ToolkitFix}}
	}
	if env.DockerDeep == nil {
		return []Finding{{Level: OK, Check: "docker gpu", Message: "docker has an NVIDIA runtime (vesta doctor --deep runs a container to prove it)"}}
	}
	if err := env.DockerDeep(ctx); err != nil {
		return []Finding{{level, "docker gpu", "a container started with --gpus all cannot use the card: " + firstLine(err.Error()),
			"check `docker run --rm --gpus all " + DeepImage + " nvidia-smi`; sudo nvidia-ctk runtime configure --runtime=docker && sudo systemctl restart docker usually fixes it"}}
	}
	return []Finding{{Level: OK, Check: "docker gpu", Message: "a container started with --gpus all saw the card"}}
}

// userSession checks the systemd user session and linger, which the user units of vesta and Berth need. Real sets the
// probes on Linux only.
// Without a session it is an error for a Host that runs Berth (the socket lives in XDG_RUNTIME_DIR and berthd is a user
// unit), a warning otherwise: vesta serve can run by hand.
func userSession(ctx context.Context, h config.Host, env Env) []Finding {
	if env.UserSession == nil {
		return nil
	}
	if p := env.UserSession(ctx); p != (usersession.Problem{}) {
		level := Warn
		if h.ExecutorKind(runtime.GOOS) == config.ExecutorBerth {
			level = Error
		}
		return []Finding{{level, "user session", p.Reason, p.Fix}}
	}
	out := []Finding{{Level: OK, Check: "user session", Message: "systemd user session answers"}}
	if env.Linger == nil {
		return out
	}
	if on, err := env.Linger(ctx); err == nil {
		if on {
			return append(out, Finding{Level: OK, Check: "linger", Message: "enabled: user services keep running after logout"})
		}
		return append(out, Finding{Warn, "linger", "off: vesta and berthd stop when you log out, and start again only at your next login",
			"run once: sudo loginctl enable-linger $USER"})
	}
	return out
}

// port checks that each address of host.json's listen can be bound, or is bound by this Host's own vesta serve.
func port(h config.Host, env Env) []Finding {
	if env.PortFree == nil {
		return nil
	}
	addrs := h.Listen
	if len(addrs) == 0 {
		addrs = []string{DefaultListen}
	}
	var out []Finding
	var free []string
	for _, addr := range addrs {
		err := env.PortFree(addr)
		switch {
		case err == nil:
			free = append(free, addr)
		case errors.Is(err, syscall.EADDRINUSE) && env.DialSocket != nil && env.DialSocket(filepath.Join(config.StateDir(), "control.sock")) == nil:
			out = append(out, Finding{Level: OK, Check: "port", Message: addr + " is served by this Host's vesta serve"})
		case errors.Is(err, syscall.EADDRINUSE):
			out = append(out, Finding{Error, "port", addr + " is already in use by another program, so vesta serve cannot listen there",
				"stop that program (`ss -ltnp 'sport = :" + portOf(addr) + "'` names it), or change listen in host.json"})
		default:
			out = append(out, Finding{Error, "port", fmt.Sprintf("vesta serve cannot listen on %s: %v", addr, err),
				"listen takes addresses of this machine, with a port this user may bind (above 1023)"})
		}
	}
	if len(free) > 0 {
		out = append([]Finding{{Level: OK, Check: "port", Message: strings.Join(free, ", ") + " free"}}, out...)
	}
	return out
}

func portOf(addr string) string {
	_, p, err := net.SplitHostPort(addr)
	if err != nil {
		return addr
	}
	return p
}

// evaluation says so first on a CPU evaluation Host: every card of host.json is the machine's CPU.
func evaluation(h config.Host, cat *cookbook.Catalog) []Finding {
	if cat == nil || !cookbook.Evaluation(h.Cards, cat.Cards) {
		return nil
	}
	return []Finding{{Level: OK, Check: "evaluation", Message: fmt.Sprintf("this is a CPU evaluation Host (%s): models run on the CPU, "+
		"small ones and slowly, to try Vesta; for daily use run it on a machine with an NVIDIA card or an Apple Silicon Mac", strings.Join(h.Cards, ", "))}}
}

// executorRecipes warns when the Host's executor cannot start the container recipes of its cards: the local executor
// starts them on Linux only.
func executorRecipes(h config.Host, cat *cookbook.Catalog) []Finding {
	if cat == nil || h.ExecutorKind(runtime.GOOS) != config.ExecutorLocal {
		return nil
	}
	docker, _ := needs(h, cat)
	n := docker.own + docker.registry
	switch {
	case n == 0:
		return []Finding{{Level: OK, Check: "executor", Message: "local: no recipe of this Host's cards runs in a container"}}
	case local.RunsContainers(runtime.GOOS):
		return []Finding{{Level: OK, Check: "executor", Message: fmt.Sprintf("local: %s of this Host's cards run in a container, which docker starts with no card arbiter", plural(n, "recipe"))}}
	}
	why := "the local executor runs containers on Linux only"
	if runtime.GOOS == "darwin" {
		why = "Docker on a Mac has no Metal, so a container cannot use the GPU"
	}
	return []Finding{{docker.level(), "executor", fmt.Sprintf("%d recipes of this Host's cards run in a container, and the local executor starts host launches only (%s)", n, why),
		"pick a recipe with a host launch (vesta models --here lists what can start)"}}
}

// needs counts the recipes of h's cards that run in a container and from a Nix package.
func needs(h config.Host, cat *cookbook.Catalog) (docker, nix need) {
	for _, r := range cat.Recipes {
		if !slices.Contains(h.Cards, r.Card) {
			continue
		}
		id := r.LaunchID()
		container, isNix := false, false
		if p, ok := cat.Profiles[id]; ok {
			container = p.Kind != "host"
		} else if l, ok := cat.Launches[id]; ok {
			container, isNix = l.Kind != "host", l.Nix != nil
		}
		for _, c := range []struct {
			on bool
			n  *need
		}{{container, &docker}, {isNix, &nix}} {
			switch {
			case !c.on:
			case h.Foreign(r.Source):
				c.n.registry++
			default:
				c.n.own++
			}
		}
	}
	return docker, nix
}

// The commands behind Real's new Env parts.

// nvidiaGPUs lists the cards nvidia-smi sees, "name, MiB" per line. An empty list with an error is a machine whose
// nvidia-smi is missing or fails; the driver check says which.
func nvidiaGPUs(ctx context.Context) ([]GPU, error) {
	ctx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	out, err := exec.CommandContext(ctx, "nvidia-smi", "--query-gpu=name,memory.total", "--format=csv,noheader,nounits").CombinedOutput()
	if err != nil {
		return nil, fmt.Errorf("%s (%w)", firstLine(string(out)), err)
	}
	var gpus []GPU
	for _, line := range strings.Split(strings.TrimSpace(string(out)), "\n") {
		name, mem, ok := strings.Cut(line, ",")
		if !ok {
			continue
		}
		var mib uint64
		if _, err := fmt.Sscan(strings.TrimSpace(mem), &mib); err != nil {
			continue
		}
		gpus = append(gpus, GPU{Name: strings.TrimSpace(name), MemMiB: mib})
	}
	return gpus, nil
}

// amdGPUs lists the AMD cards of the machine by PCI id, from /sys/class/drm.
func amdGPUs() []string {
	cards, _ := filepath.Glob("/sys/class/drm/card[0-9]*")
	var out []string
	for _, c := range cards {
		if strings.Contains(filepath.Base(c), "-") {
			continue
		}
		vendor, err := os.ReadFile(filepath.Join(c, "device", "vendor"))
		if err != nil || strings.TrimSpace(string(vendor)) != "0x1002" {
			continue
		}
		dev, _ := os.ReadFile(filepath.Join(c, "device", "device"))
		out = append(out, "1002:"+strings.TrimPrefix(strings.TrimSpace(string(dev)), "0x"))
	}
	return out
}

// dockerGPU reads the runtimes and CDI devices out of `docker info`.
func dockerGPU(ctx context.Context) (DockerGPU, error) {
	ctx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	out, err := exec.CommandContext(ctx, "docker", "info", "--format", "{{json .}}").Output()
	if err != nil {
		return DockerGPU{}, err
	}
	var info struct {
		Runtimes          map[string]json.RawMessage `json:"Runtimes"`
		DiscoveredDevices []struct {
			ID string `json:"ID"`
		} `json:"DiscoveredDevices"`
	}
	if err := json.Unmarshal(out, &info); err != nil {
		return DockerGPU{}, fmt.Errorf("docker info: %w", err)
	}
	var d DockerGPU
	for name := range info.Runtimes {
		d.Runtimes = append(d.Runtimes, name)
	}
	sort.Strings(d.Runtimes)
	for _, dev := range info.DiscoveredDevices {
		d.Devices = append(d.Devices, dev.ID)
	}
	return d, nil
}

// DeepDocker runs a tiny container with --gpus all that asks nvidia-smi for the card: the proof that docker, the
// toolkit and the driver work together. The image is pulled on the first run.
func DeepDocker(ctx context.Context) error {
	ctx, cancel := context.WithTimeout(ctx, 5*time.Minute)
	defer cancel()
	out, err := exec.CommandContext(ctx, "docker", "run", "--rm", "--gpus", "all", DeepImage, "nvidia-smi", "-L").CombinedOutput()
	if err != nil {
		text := strings.TrimSpace(string(out))
		if i := strings.LastIndex(text, "\n"); i >= 0 {
			text = strings.TrimSpace(text[i+1:])
		}
		if text == "" {
			text = err.Error()
		}
		return errors.New(text)
	}
	return nil
}

// portFree binds addr and lets it go.
func portFree(addr string) error {
	l, err := net.Listen("tcp", addr)
	if err != nil {
		return err
	}
	return l.Close()
}

// berthLog is the end of berthd's journal, where its GPU inventory error is.
func berthLog(ctx context.Context) string {
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	out, _ := exec.CommandContext(ctx, "journalctl", "--user", "-u", "berthd", "-n", "60", "--no-pager", "-o", "cat").CombinedOutput()
	return string(out)
}
