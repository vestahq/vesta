// Package preflight checks what a Host needs before its first Deployment: the cards host.json names, the Registry and
// store directories, the berth binary and socket, docker and Nix when the recipes of its cards use them, the paths it
// adopts, and the Registry's lab vesta prove runs. vesta doctor prints the findings and vesta serve logs them at start.
package preflight

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"sort"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/vestahq/vesta/internal/clients"
	"github.com/vestahq/vesta/internal/config"
	"github.com/vestahq/vesta/internal/cookbook"
	"github.com/vestahq/vesta/internal/executor/berth"
	"github.com/vestahq/vesta/internal/install"
	"github.com/vestahq/vesta/internal/nvml"
	"github.com/vestahq/vesta/internal/units"
	"github.com/vestahq/vesta/internal/usersession"
	"github.com/vestahq/vesta/internal/weights"
	"github.com/vestahq/vesta/internal/yield"
)

// Levels of a Finding, the same ones the Harness checks of internal/clients report.
const (
	OK    = clients.LevelOK
	Warn  = clients.LevelWarn
	Error = clients.LevelError
)

// Finding is the result of one check. Fix says what to do and is empty for an ok.
type Finding struct {
	Level   string `json:"level"`
	Check   string `json:"check"`
	Message string `json:"message"`
	Fix     string `json:"fix,omitempty"`
}

// String is the one line vesta doctor prints: "level check: message; fix: ...".
func (f Finding) String() string {
	s := fmt.Sprintf("%-5s %s: %s", f.Level, f.Check, f.Message)
	if f.Fix != "" {
		s += "; fix: " + f.Fix
	}
	return s
}

// Env is what the checks ask of the machine beyond reading files; tests replace its parts.
type Env struct {
	LookPath     func(file string) (string, error)
	DialSocket   func(path string) error         // nil when something accepts connections at path
	NixAvailable func(ctx context.Context) error // nil when Nix and its daemon answer
	DockerInfo   func(ctx context.Context) error // nil when docker reaches a daemon that answers docker info
	StoreFree    func(h config.Host) uint64      // free bytes at the store, or at its nearest existing parent
	Writable     func(dir string) error          // nil when dir can be written
	// NvidiaSMI runs nvidia-smi once and returns what it printed, stdout and stderr together, and its error; nil skips
	// the driver check.
	NvidiaSMI func(ctx context.Context) (string, error)
	// KeepAlive reports whether launchd restarts the job label when it exits; nil skips the check of the yield jobs
	// (Hosts that are not a Mac).
	KeepAlive func(ctx context.Context, label string) (bool, error)
	// Sysctl reads one sysctl key of a Mac (`sysctl -n KEY`); nil on any other machine, which skips the Apple card check.
	Sysctl func(ctx context.Context, key string) (string, error)
	// ProcVersion is the content of /proc/driver/nvidia/version, "" when the module is not loaded.
	ProcVersion func() string

	// The parts below belong to Machine, the checks of vesta doctor; a nil one skips its check.

	Getenv     func(string) string
	Executable func() (string, error) // the path of the running vesta binary
	// NvidiaGPUs lists the cards nvidia-smi sees; AMDGPUs the PCI ids of AMD cards in sysfs.
	NvidiaGPUs func(ctx context.Context) ([]GPU, error)
	AMDGPUs    func() []string
	// DockerGPU reads what docker can hand to a container; DockerDeep, set only by --deep, proves it by running one.
	DockerGPU  func(ctx context.Context) (DockerGPU, error)
	DockerDeep func(ctx context.Context) error
	// UserSession says why there is no systemd user session ("" Problem when there is one); Linger whether the user
	// manager outlives the last login.
	UserSession func(ctx context.Context) usersession.Problem
	Linger      func(ctx context.Context) (bool, error)
	// PortFree is nil when addr can be listened on, else the listen error.
	PortFree func(addr string) error
	// BerthLog is the end of berthd's journal.
	BerthLog func(ctx context.Context) string
}

// Real is the Env of this machine.
func Real() Env {
	env := Env{
		LookPath:     exec.LookPath,
		DialSocket:   dialSocket,
		NixAvailable: install.NixRunner{}.Available,
		DockerInfo:   func(ctx context.Context) error { return install.DockerInfo(ctx, "docker") },
		StoreFree:    weights.Free,
		Writable:     writable,
		NvidiaSMI:    nvidiaSMI,
		ProcVersion:  nvml.ReadProcVersion,
		Getenv:       os.Getenv,
		Executable:   os.Executable,
		NvidiaGPUs:   nvidiaGPUs,
		AMDGPUs:      amdGPUs,
		DockerGPU:    dockerGPU,
		PortFree:     portFree,
		BerthLog:     berthLog,
	}
	if runtime.GOOS == "linux" {
		env.UserSession = usersession.Real().Check
		env.Linger = usersession.Real().Linger
	}
	if runtime.GOOS == "darwin" {
		env.Sysctl = sysctl
		env.KeepAlive = yield.NewLaunchd(os.Getuid()).KeepAlive
	}
	return env
}

func sysctl(ctx context.Context, key string) (string, error) {
	out, err := exec.CommandContext(ctx, "sysctl", "-n", key).Output()
	return strings.TrimSpace(string(out)), err
}

// nvidiaSMI asks nvidia-smi for each card's name and driver version.
func nvidiaSMI(ctx context.Context) (string, error) {
	out, err := exec.CommandContext(ctx, "nvidia-smi", "--query-gpu=name,driver_version", "--format=csv,noheader").CombinedOutput()
	return string(out), err
}

func dialSocket(path string) error {
	c, err := net.DialTimeout("unix", path, 2*time.Second)
	if err != nil {
		return err
	}
	return c.Close()
}

func writable(dir string) error { return syscall.Access(dir, 2) }

// lowSpace is the free space under which the store gets a warning: one 35B model at 4 bits is about 20 GB, a big one
// over 100.
const lowSpace = 50 * units.GiB

// nixWait bounds the whole run: `nix store info` and `docker info` are the checks that can hang, on a daemon that does
// not answer.
const nixWait = 30 * time.Second

// Run checks h against its merged Catalog and returns the Findings, ok ones included, in a fixed order: one per check, but one per Registry, per unknown card and per missing adopted path. cat
// may be nil when the Catalog did not load: the checks that need it are then left out and the caller reports why.
func Run(ctx context.Context, h config.Host, cat *cookbook.Catalog, env Env) []Finding {
	ctx, cancel := context.WithTimeout(ctx, nixWait)
	defer cancel()
	var out []Finding
	if cat != nil {
		out = append(out, cards(h, cat)...)
	}
	out = append(out, driver(ctx, h, cat, env)...)
	out = append(out, appleCard(ctx, h, env)...)
	out = append(out, registries(h)...)
	out = append(out, lab(h, env))
	out = append(out, yieldJobs(ctx, h, env)...)
	if h.ExecutorKind(runtime.GOOS) == config.ExecutorBerth {
		out = append(out, berthBin(h, env), berthSocket(h, env))
	}
	if cat != nil {
		out = append(out, tools(ctx, h, cat, env)...)
		out = append(out, images(h, cat))
	}
	out = append(out, store(h, env))
	out = append(out, sources(h, env)...)
	out = append(out, adopted(h)...)
	return out
}

// yieldJobs warns about each launchd job of host.json's yield that has KeepAlive: launchd starts it again as soon as
// Vesta has stopped it, so the card is not free for the Deployment, and Vesta never stops it a second time.
func yieldJobs(ctx context.Context, h config.Host, env Env) []Finding {
	if env.KeepAlive == nil || len(h.Yield) == 0 {
		return nil
	}
	var out []Finding
	for _, label := range h.Yield {
		keep, err := env.KeepAlive(ctx, label)
		switch {
		case err != nil:
			out = append(out, Finding{Warn, "yield", fmt.Sprintf("cannot read the launchd job %s: %v", label, err),
				"check that launchctl runs for this user, from the login session of the Host"})
		case keep:
			out = append(out, Finding{Warn, "yield", fmt.Sprintf("%s has KeepAlive, so launchd starts it again after vesta stops it and it holds the card again", label),
				fmt.Sprintf("remove KeepAlive from its plist and `launchctl bootout gui/$(id -u)/%s && launchctl bootstrap gui/$(id -u) PLIST`, or take it out of yield", label)})
		}
	}
	if len(out) == 0 {
		out = append(out, Finding{Level: OK, Check: "yield", Message: fmt.Sprintf("%d launchd jobs, none has KeepAlive", len(h.Yield))})
	}
	return out
}

func cards(h config.Host, cat *cookbook.Catalog) []Finding {
	var out []Finding
	for _, id := range h.Cards {
		if _, ok := cat.Cards[id]; !ok {
			out = append(out, Finding{Error, "cards", fmt.Sprintf("card %q is not in the Catalog", id),
				fmt.Sprintf("name a card of %s or %s in host.json (the id of a file under their cards/)", strings.Join(h.Registry.Dirs(), ", "), h.Cookbook)})
		}
	}
	if len(out) == 0 {
		out = append(out, Finding{Level: OK, Check: "cards", Message: strings.Join(h.Cards, ", ") + " known to the Catalog"})
	}
	return out
}

// driver runs nvidia-smi once. A Host that cannot start NVML (the loaded kernel module and the libraries are two
// versions, the driver is not loaded) is an error that names both versions: its Deployments would wait for a card
// nothing can grant. No nvidia-smi on the PATH is a warning, as the Sampler and the card checks need it. No finding when
// the Host has no cards, when it is a Mac, when the Catalog knows its cards and none is NVIDIA's, or when env cannot
// run it.
func driver(ctx context.Context, h config.Host, cat *cookbook.Catalog, env Env) []Finding {
	if env.NvidiaSMI == nil || env.Sysctl != nil || len(h.Cards) == 0 {
		return nil
	}
	if known := hostCards(h, cat); len(known) > 0 && !slices.ContainsFunc(known, func(c cookbook.Card) bool { return c.Vendor == "nvidia" || c.Vendor == "" }) {
		return nil
	}
	if _, err := env.LookPath("nvidia-smi"); err != nil {
		return []Finding{{Warn, "nvidia driver", "nvidia-smi is not on PATH, so vesta cannot read the cards",
			"install the NVIDIA driver, or put its directory on the PATH vesta serve runs with"}}
	}
	module := ""
	if env.ProcVersion != nil {
		module = env.ProcVersion()
	}
	out, err := env.NvidiaSMI(ctx)
	if err == nil {
		driver := "unknown"
		if line, _, _ := strings.Cut(strings.TrimSpace(out), "\n"); line != "" {
			if _, v, ok := strings.Cut(line, ","); ok {
				driver = strings.TrimSpace(v)
			}
		}
		msg := "nvidia-smi answers: driver " + driver
		if m := nvml.ModuleVersion(module); m != "" {
			msg += ", kernel module " + m
		}
		return []Finding{{Level: OK, Check: "nvidia driver", Message: msg}}
	}
	text := out + " " + err.Error()
	if p, ok := nvml.Classify(text, module); ok {
		return []Finding{{Error, "nvidia driver", "nvidia-smi cannot use the driver: " + p.Detail(), nvml.Fix}}
	}
	first, _, _ := strings.Cut(strings.TrimSpace(out), "\n")
	return []Finding{{Error, "nvidia driver", "nvidia-smi failed: " + first + " (" + err.Error() + ")",
		"run nvidia-smi and fix what it reports; vesta cannot start a Deployment until it works"}}
}

// registries checks each Registry has a cards/ directory: one finding per Registry, named when the Host has several.
func registries(h config.Host) []Finding {
	var out []Finding
	for _, r := range h.Registry {
		label := r.Path
		if len(h.Registry) > 1 {
			label = r.Name + " (" + r.Path + ")"
		}
		if fi, err := os.Stat(filepath.Join(r.Path, "cards")); err != nil || !fi.IsDir() {
			out = append(out, Finding{Error, "registry", label + " has no cards/ directory",
				"set registry in host.json to the registry/ subdirectory of the local-ai-registry clone, the one holding cards/, engines/ and recipes/"})
			continue
		}
		out = append(out, Finding{Level: OK, Check: "registry", Message: label})
	}
	return out
}

// lab reports what vesta prove needs beyond the Registry's files: the whole local-ai-registry clone, whose lab/lab.py
// sits beside the registry/ directory, and python3 on the PATH of the daemon, which runs it. Only a warning: a Host
// serves without proving.
func lab(h config.Host, env Env) Finding {
	dirOf := h.LabDir()
	dir, err := filepath.EvalSymlinks(dirOf)
	if err != nil {
		dir = dirOf
	}
	labPy := filepath.Join(filepath.Dir(dir), "lab", "lab.py")
	if _, err := os.Stat(labPy); err != nil {
		return Finding{Warn, "lab", fmt.Sprintf("%s has no lab/lab.py beside it, so vesta prove cannot run (optional: only prove needs it)", filepath.Dir(dir)),
			"clone the whole local-ai-registry repository and set registry in host.json to its registry/ subdirectory"}
	}
	if _, err := env.LookPath("python3"); err != nil {
		return Finding{Warn, "lab", "python3 is not on PATH, so vesta prove cannot run " + labPy + " (optional: only prove needs it)",
			"install Python 3, or put its directory on the PATH vesta serve runs with"}
	}
	return Finding{Level: OK, Check: "lab", Message: labPy}
}

func berthBin(h config.Host, env Env) Finding {
	bin := berth.BinPath(h.Berth)
	path, err := env.LookPath(bin)
	if err != nil {
		return Finding{Error, "berth binary", fmt.Sprintf("cannot run %q: %v", bin, err), berth.BinFix}
	}
	return Finding{Level: OK, Check: "berth binary", Message: path}
}

func berthSocket(h config.Host, env Env) Finding {
	sock := berth.SocketPath(h.Berth)
	if err := env.DialSocket(sock); err != nil {
		fix := "start the Berth service with `systemctl --user start berthd`, or `vesta berth install` if it is not installed"
		if errors.Is(err, fs.ErrNotExist) && h.Berth.Socket == "" && os.Getenv("BERTH_SOCKET") == "" && os.Getenv("XDG_RUNTIME_DIR") == "" {
			fix = "set berth.socket in host.json: $XDG_RUNTIME_DIR is empty here, so the default path is " + sock
		}
		return Finding{Error, "berth socket", fmt.Sprintf("nothing answers at %s: %v", sock, err), fix}
	}
	return Finding{Level: OK, Check: "berth socket", Message: sock + " answers"}
}

// need counts the recipes that need a tool, split by where the recipe comes from.
type need struct{ own, registry int }

// level is how bad a missing tool is: an error when one of the Cookbook's own recipes needs it, else a warning.
func (n need) level() string {
	if n.own > 0 {
		return Error
	}
	return Warn
}

// tools reports docker and Nix, which a Host needs when the recipes of its cards run in a container or from a Nix
// package. One of the Cookbook's own recipes is an error; recipes the Registry brings alone only a warning, as a Host
// need not serve them.
func tools(ctx context.Context, h config.Host, cat *cookbook.Catalog, env Env) []Finding {
	docker, nix := needs(h, cat)
	var out []Finding

	switch n := docker; {
	case n.own+n.registry == 0:
		out = append(out, Finding{Level: OK, Check: "docker", Message: "no container recipes for this Host's cards"})
	default:
		if path, err := env.LookPath("docker"); err != nil {
			out = append(out, Finding{n.level(), "docker", fmt.Sprintf("%d recipes run in a container and docker is not on PATH", n.own+n.registry),
				"install Docker, or put its directory on the PATH vesta serve runs with"})
		} else if err := env.DockerInfo(ctx); err != nil {
			fix := install.DockerFix
			if strings.Contains(err.Error(), "permission denied") {
				fix = "this user cannot use docker's socket: sudo usermod -aG docker $USER, then log out and in (or run `newgrp docker`)"
			}
			out = append(out, Finding{n.level(), "docker", fmt.Sprintf("%d recipes run in a container and docker is at %s but does not answer: %v",
				n.own+n.registry, path, err), fix})
		} else {
			out = append(out, Finding{Level: OK, Check: "docker", Message: path + " answers"})
		}
	}

	switch n := nix; {
	case n.own+n.registry == 0:
		out = append(out, Finding{Level: OK, Check: "nix", Message: "no Nix launches for this Host's cards"})
	default:
		if err := env.NixAvailable(ctx); err != nil {
			out = append(out, Finding{n.level(), "nix", fmt.Sprintf("%d recipes run Nix launches and Nix does not answer: %v", n.own+n.registry, err), install.NixFix})
		} else {
			out = append(out, Finding{Level: OK, Check: "nix", Message: fmt.Sprintf("answers (%d recipes run Nix launches)", n.own+n.registry)})
		}
	}
	return out
}

// images lists host.json's image allowlist (the default one when it sets none) and warns of the Registry recipes of this
// Host's cards whose container image it refuses: a start of one is refused until the image is allowed.
func images(h config.Host, cat *cookbook.Catalog) Finding {
	allow := h.ImageAllow()
	msg := "Registry recipes may run images from " + strings.Join(allow, ", ")
	if len(allow) == 0 {
		msg = "no image is allowed for Registry recipes"
	}
	if h.Images.Allow == nil {
		msg += " (the default list)"
	}
	refused := map[string]bool{}
	for _, r := range cat.Recipes {
		if !h.Foreign(r.Source) || !slices.Contains(h.Cards, r.Card) {
			continue
		}
		if l, err := cat.Launch(r); err == nil && l.Kind != "host" && l.Image != "" && !config.ImageAllowed(l.Image, allow) {
			repo, _, _ := strings.Cut(l.ImageRef(), "@")
			refused[repo] = true
		}
	}
	if len(refused) == 0 {
		return Finding{Level: OK, Check: "images", Message: msg}
	}
	repos := make([]string, 0, len(refused))
	for r := range refused {
		repos = append(repos, r)
	}
	sort.Strings(repos)
	return Finding{Warn, "images", fmt.Sprintf("%s; Registry recipes of this Host's cards run images it does not list: %s", msg, strings.Join(repos, ", ")),
		"add the repositories you trust to images.allow in host.json, or start one recipe with vesta up --allow-image"}
}

// sources reports the weights sources host.json lists beyond the default: the torrent source needs aria2c, a peers source
// is of no use without peers sharing. Nothing for a Host that fetches from Hugging Face alone.
func sources(h config.Host, env Env) []Finding {
	var out []Finding
	for _, name := range h.Sources {
		switch name {
		case config.SourceTorrent:
			if path, err := env.LookPath(h.Torrent.Aria2()); err != nil {
				out = append(out, Finding{Warn, "weights source torrent", h.Torrent.Aria2() + " is not installed, so the torrent source cannot download",
					"install aria2, or set torrent.aria2c in host.json"})
			} else {
				out = append(out, Finding{Level: OK, Check: "weights source torrent", Message: path + ", download only, upload limited to " + h.Torrent.Upload() + "/s"})
			}
		case config.SourcePeers:
			msg := "asks the peers of hosts.json that set serve_weights"
			if h.ServeWeights {
				msg += "; this Host serves its own weights to them"
			}
			out = append(out, Finding{Level: OK, Check: "weights source peers", Message: msg})
		}
	}
	return out
}

func store(h config.Host, env Env) Finding {
	dir := h.Store
	// vesta creates the store, so a missing one counts through its nearest existing parent.
	for {
		_, err := os.Stat(dir)
		if err == nil {
			break
		}
		if !errors.Is(err, fs.ErrNotExist) || dir == filepath.Dir(dir) {
			return Finding{Error, "store", fmt.Sprintf("%s: %v", h.Store, err), "set store in host.json to a directory vesta can write"}
		}
		dir = filepath.Dir(dir)
	}
	if err := env.Writable(dir); err != nil {
		return Finding{Error, "store", fmt.Sprintf("%s is not writable: %v", dir, err),
			fmt.Sprintf("make %s writable for this user, or set store in host.json to another directory", dir)}
	}
	free := env.StoreFree(h)
	if free < lowSpace {
		return Finding{Warn, "store", fmt.Sprintf("%s has %s free", h.Store, units.Bytes(free)),
			"free disk space or set store in host.json to a bigger disk: models take 20 to 140 GiB each"}
	}
	return Finding{Level: OK, Check: "store", Message: fmt.Sprintf("%s writable, %s free", h.Store, units.Bytes(free))}
}

func adopted(h config.Host) []Finding {
	var out []Finding
	keys := make([]string, 0, len(h.Adopted))
	for k := range h.Adopted {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	for _, k := range keys {
		if fi, err := os.Stat(h.Adopted[k]); err != nil || !fi.IsDir() {
			out = append(out, Finding{Error, "adopted", fmt.Sprintf("%s: %s is not a directory", k, h.Adopted[k]),
				"mount or restore the directory, or remove the entry from adopted in host.json"})
		}
	}
	if len(out) == 0 {
		out = append(out, Finding{Level: OK, Check: "adopted", Message: fmt.Sprintf("%d adopted paths exist", len(h.Adopted))})
	}
	return out
}

// appleCard names the card id of this Mac: its chip (machdep.cpu.brand_string, "Apple M2 Pro") and its memory
// (hw.memsize) make "apple-m2-pro-16gb", since the same chip ships with several memory sizes. It is a warning when the
// Host's cards do not list it, as a Mac's recipes target that card. No finding off a Mac.
func appleCard(ctx context.Context, h config.Host, env Env) []Finding {
	if env.Sysctl == nil {
		return nil
	}
	brand, err := env.Sysctl(ctx, "machdep.cpu.brand_string")
	if err != nil {
		return []Finding{{Warn, "apple card", "sysctl machdep.cpu.brand_string failed: " + err.Error(), "run it by hand and fix what it reports"}}
	}
	mem, err := env.Sysctl(ctx, "hw.memsize")
	bytes, perr := strconv.ParseUint(strings.TrimSpace(mem), 10, 64)
	if err != nil || perr != nil || bytes == 0 {
		return []Finding{{Warn, "apple card", fmt.Sprintf("sysctl hw.memsize answered %q", mem), "run it by hand and fix what it reports"}}
	}
	id := AppleCardID(brand, bytes)
	if slices.Contains(h.Cards, id) {
		return []Finding{{Level: OK, Check: "apple card", Message: fmt.Sprintf("%s (%s, %s of memory)", id, strings.TrimSpace(brand), units.Bytes(bytes))}}
	}
	return []Finding{{Warn, "apple card", fmt.Sprintf("this Mac is %s (%s, %s of memory); host.json cards is %s",
		id, strings.TrimSpace(brand), units.Bytes(bytes), strings.Join(h.Cards, ", ")),
		fmt.Sprintf("put %q in cards (Vesta knows every Mac by its chip and memory, with no card file), or run vesta init again", id)}}
}

// AppleCardID is the id of the card of a Mac with chip brand (machdep.cpu.brand_string) and memsize bytes of memory:
// "apple-m2-pro-16gb".
func AppleCardID(brand string, memsize uint64) string {
	chip := strings.ToLower(strings.Join(strings.Fields(strings.TrimSpace(brand)), "-"))
	if !strings.HasPrefix(chip, "apple-") {
		chip = "apple-" + chip
	}
	return fmt.Sprintf("%s-%dgb", chip, (memsize+units.GiB/2)/units.GiB)
}
