package main

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"io/fs"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"sort"
	"strings"
	"time"

	"github.com/vestahq/vesta/internal/atomicfile"
	"github.com/vestahq/vesta/internal/config"
	"github.com/vestahq/vesta/internal/cookbook"
	"github.com/vestahq/vesta/internal/executor/berth"
	"github.com/vestahq/vesta/internal/preflight"
	"github.com/vestahq/vesta/internal/service"
)

func init() {
	commands["init"] = command{
		usage: "init [--yes] [--dry-run] [--card ID] [--name NAME] [--cookbook DIR] [--executor berth|local] [--cpu] [--no-service]",
		run:   runInit,
		flags: func(string) *flag.FlagSet { fs, _ := initFlags(); return fs },
	}
}

// cpuCard is the card of `vesta init --cpu`: a CPU evaluation Host.
const cpuCard = "x86-64-avx2-cpu"

// cpuStarter is the vesta/starter.json `vesta init --cpu` gives the Cookbook it creates: LFM3 1.7B first. It has the
// fastest CPU proof of the Registry (49.6 tok/s) and a 32K context, enough for a coding tool's prompt; the Registry has
// no Artificial Analysis index for it, so without the file `vesta try` would pick the rated LFM2.5 2.6B, whose 8K
// context is not.
var cpuStarter = cookbook.SeedFile{Path: starterFile, Body: "[\"lfm3-1.7b\"]\n"}

// initOpts are the flags of init.
type initOpts struct {
	yes, dryRun, cpu, noService bool
	card, name, cookbook, exec  string
}

func initFlags() (*flag.FlagSet, *initOpts) {
	o := &initOpts{}
	fs := newFlagSet("init")
	fs.BoolVar(&o.yes, "yes", false, "ask nothing: take every default")
	fs.BoolVar(&o.dryRun, "dry-run", false, "print every file it would write and command it would run, and change nothing")
	fs.StringVar(&o.card, "card", "", "the `ID` of this Host's card, instead of detecting it")
	fs.StringVar(&o.name, "name", "", "the Host's `NAME` (default: the first label of the machine's hostname)")
	fs.StringVar(&o.cookbook, "cookbook", "", "the `DIR` the Cookbook lives in (default ~/vesta-cookbook)")
	fs.StringVar(&o.exec, "executor", "", "what starts the engines, `KIND`: berth (Linux default) or local (macOS default)")
	fs.BoolVar(&o.cpu, "cpu", false, "a CPU evaluation Host: executor local and the x86-64-avx2-cpu card, for a machine without a supported GPU")
	fs.BoolVar(&o.noService, "no-service", false, "do not install or start the user service")
	return fs, o
}

// initEnv is what init asks of the machine; tests replace its parts.
type initEnv struct {
	goos, goarch string
	home         string
	in           *bufio.Reader
	pre          preflight.Env
	lookPath     func(string) (string, error)
	run          service.Runner
	hostname     func() (string, error)
	now          func() time.Time
	sleep        func(time.Duration)
	// getRegistry puts the Registry repo at its directory (git clone, or tarball without git).
	getRegistry  func(ctx context.Context, repo registryRepo, git bool) error
	installBerth func(ctx context.Context, out io.Writer) error
	service      func() (service.Spec, error)
	// ping is nil when vesta serve answers on its control socket.
	ping   func() error
	doctor func(out io.Writer) error
	pair   func(out io.Writer) error
}

func realInitEnv() (initEnv, error) {
	home, err := os.UserHomeDir()
	if err != nil {
		return initEnv{}, err
	}
	return initEnv{
		goos: runtime.GOOS, goarch: runtime.GOARCH, home: home,
		in:       bufio.NewReader(os.Stdin),
		pre:      hostCheckEnv(),
		lookPath: preflightLookPath,
		run:      service.ExecRunner,
		hostname: os.Hostname,
		now:      time.Now,
		sleep:    time.Sleep,
		getRegistry: func(ctx context.Context, repo registryRepo, git bool) error {
			if git {
				return cloneRegistry(ctx, repo)
			}
			return fetchRegistryTarball(ctx, repo)
		},
		installBerth: func(ctx context.Context, out io.Writer) error {
			svc, err := berth.ServiceConfigPath()
			if err != nil {
				return err
			}
			return installBerth(ctx, berth.InstallOptions{Bin: filepath.Join(home, ".local", "bin", "berth"), ConfigPath: svc, Service: true, Out: out})
		},
		service: serviceSpec,
		ping:    func() error { return call(http.MethodGet, "/ps", nil, nil) },
		doctor: func(out io.Writer) error {
			findings := checkHost(hostCheckEnv())
			printDoctor(out, findings)
			if blocking, _, _ := doctorGroups(findings); len(blocking) > 0 {
				return fmt.Errorf("vesta doctor reports %s", plural(len(blocking), "blocking problem"))
			}
			return nil
		},
		pair: func(out io.Writer) error { return uiPair([]string{"browser"}, out) },
	}, nil
}

func preflightLookPath(name string) (string, error) { return preflight.Real().LookPath(name) }

// runInit is `vesta init`: everything README's "Set up a Host" does, for this machine, in one run. It is safe to run
// again: a second run repairs what is missing and changes nothing else.
func runInit(args []string, out io.Writer) error {
	fs, o := initFlags()
	if err := fs.Parse(args); err != nil {
		return usageWhy("init", "", err.Error())
	}
	if fs.NArg() != 0 {
		return usageWhy("init", "", fmt.Sprintf("unexpected %q", fs.Arg(0)))
	}
	env, err := realInitEnv()
	if err != nil {
		return err
	}
	return runInitWith(context.Background(), *o, env, out)
}

// hardware is what the machine has, as detection saw it.
type hardware struct {
	nvidia []preflight.GPU
	amd    []string
	apple  string // card id of this Mac, or ""
}

// summary is the detected hardware in a few words, "" when there is none.
func (hw hardware) summary() string {
	switch {
	case len(hw.nvidia) > 0:
		return hw.nvidia[0].String()
	case hw.apple != "":
		return hw.apple
	case len(hw.amd) > 0:
		return "an AMD GPU (" + hw.amd[0] + ")"
	}
	return ""
}

func detect(ctx context.Context, env initEnv) hardware {
	var hw hardware
	if env.pre.NvidiaGPUs != nil {
		hw.nvidia, _ = env.pre.NvidiaGPUs(ctx)
	}
	if env.pre.AMDGPUs != nil {
		hw.amd = env.pre.AMDGPUs()
	}
	if env.pre.Sysctl != nil {
		brand, err := env.pre.Sysctl(ctx, "machdep.cpu.brand_string")
		mem, merr := env.pre.Sysctl(ctx, "hw.memsize")
		var n uint64
		if _, serr := fmt.Sscan(strings.TrimSpace(mem), &n); err == nil && merr == nil && serr == nil && n > 0 {
			hw.apple = preflight.AppleCardID(brand, n)
		}
	}
	return hw
}

// chooseCard names the Catalog's card for hw: the one that matches it, else the nearest smaller one (an estimate). ok is
// false when there is none to offer; why then says what to do.
func chooseCard(cat *cookbook.Catalog, hw hardware) (id string, estimate bool, why string) {
	nearest := func(vendor string, gib int) string {
		best, bestGB := "", -1
		var ids []string
		for id := range cat.Cards {
			ids = append(ids, id)
		}
		sort.Strings(ids)
		for _, id := range ids {
			c := cat.Cards[id]
			if c.Vendor == vendor && c.VRAMGB <= gib && c.VRAMGB > bestGB {
				best, bestGB = id, c.VRAMGB
			}
		}
		return best
	}
	switch {
	case len(hw.nvidia) > 0:
		if ids := preflight.MatchCards(cat, hw.nvidia[0]); len(ids) > 0 {
			return ids[0], false, ""
		}
		if id := nearest("nvidia", hw.nvidia[0].GiB()); id != "" {
			return id, true, ""
		}
		return "", false, fmt.Sprintf("no card of the Registry is as small as %s; name one with --card ID", hw.nvidia[0])
	case hw.apple != "":
		// Every Mac is its own card, whether a card file names it or not (cookbook.AppleCard), and it takes the
		// recipes of its chip with less memory (Catalog.AdoptHostCards): no nearest card stands in for it.
		return hw.apple, false, ""
	case len(hw.amd) > 0:
		var amd []string
		for id, c := range cat.Cards {
			if c.Vendor == "amd" {
				amd = append(amd, id)
			}
		}
		sort.Strings(amd)
		return "", false, fmt.Sprintf("an AMD GPU is here (%s) but its name is not read yet: name your card with --card ID (the Registry has %s)", hw.amd[0], strings.Join(amd, ", "))
	}
	return "", false, "no GPU found"
}

// ask prints question and reads an answer line; an empty line, EOF or --yes is def.
func (e initEnv) ask(o initOpts, out io.Writer, question, def string) string {
	if o.yes {
		return def
	}
	fmt.Fprint(out, question+" ")
	line, _ := e.in.ReadString('\n')
	if line = strings.TrimSpace(line); line != "" {
		return line
	}
	return def
}

// askYN asks a yes/no question; def is the answer of an empty line.
func (e initEnv) askYN(o initOpts, out io.Writer, question string, def bool) bool {
	hint := "[y/N]"
	if def {
		hint = "[Y/n]"
	}
	if o.yes {
		return def
	}
	a := strings.ToLower(e.ask(o, out, question+" "+hint, ""))
	switch {
	case strings.HasPrefix(a, "y"):
		return true
	case strings.HasPrefix(a, "n"):
		return false
	}
	return def
}

// pkgHint is the command that installs pkg with this machine's package manager.
func (e initEnv) pkgHint(pkg string) string {
	for _, m := range []struct{ bin, cmd string }{{"apt-get", "sudo apt install "}, {"dnf", "sudo dnf install "}, {"pacman", "sudo pacman -S "}, {"brew", "brew install "}} {
		if _, err := e.lookPath(m.bin); err == nil {
			return m.cmd + pkg
		}
	}
	return "install " + pkg + " with your package manager"
}

var nonNameChar = regexp.MustCompile(`[^a-z0-9-]+`)

// hostNameFrom turns a hostname into a Host name: its first label, lower case, letters, digits and hyphens.
func hostNameFrom(hostname string) string {
	label, _, _ := strings.Cut(strings.ToLower(strings.TrimSpace(hostname)), ".")
	label = strings.Trim(nonNameChar.ReplaceAllString(label, "-"), "-")
	if label == "" {
		return "vesta"
	}
	return label
}

// hostFile is host.json as members, so what init does not set survives byte for byte in meaning.
type hostFile struct {
	members map[string]json.RawMessage
	exists  bool
	raw     []byte
	changed bool
}

func (hf *hostFile) has(key string) bool {
	raw, ok := hf.members[key]
	if !ok {
		return false
	}
	s := strings.TrimSpace(string(raw))
	return s != "" && s != "null" && s != `""` && s != "[]" && s != "{}"
}

// set puts value under key unless the member already says something and force is false; it reports whether it changed.
func (hf *hostFile) set(key string, value any, force bool) {
	if hf.has(key) && !force {
		return
	}
	b, _ := json.Marshal(value)
	if cur, ok := hf.members[key]; ok && compactJSON(cur) == compactJSON(b) {
		return
	}
	hf.members[key] = b
	hf.changed = true
}

func compactJSON(b []byte) string {
	var buf bytes.Buffer
	if json.Compact(&buf, b) != nil {
		return string(b)
	}
	return buf.String()
}

func (hf *hostFile) marshal() ([]byte, error) {
	b, err := json.MarshalIndent(hf.members, "", "  ")
	return append(b, '\n'), err
}

// readHostFile reads host.json; a missing file is an empty one. A file that does not parse comes back as an error.
func readHostFile(path string) (*hostFile, error) {
	hf := &hostFile{members: map[string]json.RawMessage{}}
	b, err := os.ReadFile(path)
	if errors.Is(err, fs.ErrNotExist) {
		return hf, nil
	}
	if err != nil {
		return nil, err
	}
	hf.exists, hf.raw = true, b
	if err := json.Unmarshal(b, &hf.members); err != nil {
		return nil, err
	}
	if hf.members == nil {
		hf.members = map[string]json.RawMessage{}
	}
	return hf, nil
}

// runInitWith is runInit with its environment.
func runInitWith(ctx context.Context, o initOpts, env initEnv, out io.Writer) error {
	start := env.now()
	if o.exec != "" && o.exec != config.ExecutorBerth && o.exec != config.ExecutorLocal {
		return usageWhy("init", "", fmt.Sprintf("--executor is berth or local, not %q", o.exec))
	}
	if o.cpu && o.exec == config.ExecutorBerth {
		return usageWhy("init", "", "--cpu runs on the local executor; it cannot go with --executor berth")
	}
	if o.cpu && o.card != "" && o.card != cpuCard {
		return usageWhy("init", "", "--cpu sets the card to "+cpuCard+"; drop --card")
	}
	if o.cpu && env.goarch != "amd64" {
		return fmt.Errorf("--cpu needs an x86-64 machine (the %s card); this one is %s", cpuCard, env.goarch)
	}
	act := stepper{out: out, dry: o.dryRun}
	if o.dryRun {
		fmt.Fprintln(out, "vesta init --dry-run: nothing is written or run")
	}
	hostPath := config.DefaultPath()
	hf, err := readHostFile(hostPath)
	if err != nil {
		fmt.Fprintf(out, "%s does not parse: %v\n", hostPath, err)
		if !env.askYN(o, out, "Move it to host.json.bak and start a new one?", o.yes) {
			return fmt.Errorf("fix %s, or answer y to replace it; nothing was changed", hostPath)
		}
		raw, _ := os.ReadFile(hostPath)
		hf = &hostFile{members: map[string]json.RawMessage{}, exists: true, raw: raw}
	}

	// 1. The machine.
	hw := detect(ctx, env)
	executor := o.exec
	switch {
	case executor != "":
	case o.cpu || env.goos != "linux":
		executor = config.ExecutorLocal
	}
	if executor == "" && !hf.has("executor") {
		executor = config.ExecutorBerth
	} else if executor == "" {
		_ = json.Unmarshal(hf.members["executor"], &executor)
	}
	if executor == "" {
		executor = config.ExecutorBerth
	}
	fmt.Fprintf(out, "machine: %s/%s", env.goos, env.goarch)
	if s := hw.summary(); s != "" {
		fmt.Fprintf(out, ", %s", s)
	}
	fmt.Fprintf(out, "; executor %s\n", executor)

	// 2. Prerequisites. A blocking one stops before anything is written.
	probe := config.Host{Executor: executor}
	var blocking []preflight.Finding
	for _, f := range preflight.Machine(ctx, probe, nil, env.pre) {
		// The service needs the user session even where the executor does not; without it, stop before writing anything,
		// unless the owner runs vesta serve by hand.
		if f.Check == "user session" && f.Level == preflight.Warn && !o.noService {
			f.Level = preflight.Error
			if f.Fix != "" {
				f.Fix += "; or "
			}
			f.Fix += "pass --no-service and run vesta serve yourself"
		}
		if f.Level != preflight.Error {
			continue
		}
		if o.cpu && (f.Check == "gpu" || f.Check == "card" || f.Check == "berth gpu" || f.Check == "docker") {
			continue
		}
		blocking = append(blocking, f)
	}
	if len(blocking) > 0 {
		printDoctor(out, blocking)
		fmt.Fprintln(out, "vesta init stops here and has written nothing; fix the above (nothing is run for you), then run vesta init again")
		if hw.summary() == "" && !o.cpu {
			fmt.Fprintln(out, "no supported GPU: `vesta init --cpu` sets up a CPU evaluation Host")
		}
		return fmt.Errorf("%s: see above", plural(len(blocking), "blocking problem"))
	}
	if _, err := env.lookPath("git"); err != nil {
		fmt.Fprintf(out, "note: git is not installed, so the Registry comes as a tarball and `vesta registry update` replaces it whole; for a clone: %s\n", env.pkgHint("git"))
	}

	// 3. The Registries: the Vesta Registry, then Sybil's (ADR 0025).
	_, gitErr := env.lookPath("git")
	fetchMissing := func() error {
		for _, repo := range managedRepos() {
			if _, err := os.Stat(filepath.Join(repo.registryPath(), "cards")); err == nil {
				act.say("the " + repo.name + " Registry is already at " + repo.registryPath())
				continue
			}
			how := "clone " + repo.url + " (depth 1)"
			if gitErr != nil {
				how = "download the tarball of " + repo.url
			}
			if err := act.do(how+" into "+repo.dir(), func() error {
				if err := os.RemoveAll(repo.dir()); err != nil {
					return err
				}
				return env.getRegistry(ctx, repo, gitErr == nil)
			}); err != nil {
				return err
			}
		}
		return nil
	}
	var newRegs config.Registries // what to write as host.json's registry, if anything
	upgrade := false
	regs := managedRegistries()
	switch {
	case !hf.has("registry"):
		if err := fetchMissing(); err != nil {
			return err
		}
		newRegs = regs
	case isInitsOwnRegistry(hf.members["registry"]):
		q := "host.json's registry is the one directory init wrote (Sybil's). Add the Vesta Registry before it? Sybil's recipes then read `sybil` as their Source, not `registry`."
		if env.askYN(o, out, q, true) {
			if err := fetchMissing(); err != nil {
				return err
			}
			newRegs, upgrade = regs, true
		} else {
			regs = config.Registries{{Name: config.DefaultRegistryName, Path: sybilRepo.registryPath(), Role: config.RoleUpstream}}
		}
	default:
		regs = nil
		_ = json.Unmarshal(hf.members["registry"], &regs)
	}

	// 4. The card.
	var cat *cookbook.Catalog
	if c, err := loadRegistries(regs); err == nil && len(c.Cards) > 0 {
		cat = c
	}
	card := o.card
	switch {
	case o.cpu:
		card = cpuCard
	case card != "":
	case hf.has("cards"):
		var cards []string
		_ = json.Unmarshal(hf.members["cards"], &cards)
		if len(cards) > 0 {
			card = cards[0]
		}
	case cat == nil:
		fmt.Fprintf(out, "card: it is chosen from the Registry's cards (%s) once the Registry is cloned; --card ID names one now\n", hw.summary())
		card = "<card>"
	default:
		id, est, why := chooseCard(cat, hw)
		if id == "" {
			return fmt.Errorf("%s", why)
		}
		q := fmt.Sprintf("I found %s: %s. Right? [Y/n]", hw.summary(), id)
		if est {
			q = fmt.Sprintf("I found %s; the Registry has no proofs for your card, so Vesta will estimate with %s. Right? [Y/n]", hw.summary(), id)
		}
		card = id
		if !o.yes {
			ans := strings.ToLower(env.ask(o, out, q, "y"))
			if strings.HasPrefix(ans, "n") {
				card = strings.TrimSpace(env.ask(o, out, "Card id (vesta models lists them):", ""))
				if card == "" {
					return errors.New("no card chosen; run vesta init --card ID")
				}
			}
		} else if est {
			fmt.Fprintf(out, "card: %s (the Registry has no proofs for %s; Vesta will estimate)\n", id, hw.summary())
		}
	}
	if cat != nil && card != "<card>" {
		cat.AdoptHostCards([]string{card})
		if _, ok := cat.Cards[card]; !ok {
			return fmt.Errorf("the Registry has no card %q; vesta models lists the cards it knows", card)
		}
	}
	fmt.Fprintf(out, "card: %s\n", card)

	// 5. The Cookbook.
	cookDir := o.cookbook
	if cookDir == "" && hf.has("cookbook") {
		_ = json.Unmarshal(hf.members["cookbook"], &cookDir)
	}
	if cookDir == "" {
		def := filepath.Join(env.home, "vesta-cookbook")
		cookDir = env.ask(o, out, "Where should your Cookbook live? [~/vesta-cookbook]", def)
	}
	cookDir = expandHome(cookDir, env.home)
	// A Mac's Cookbook holds the Apple starter for its card: a first model for any Mac, which vesta try picks when no
	// proven recipe qualifies.
	var appleStarter []cookbook.SeedFile
	if _, _, apple := cookbook.AppleChip(card); apple && env.goos == "darwin" {
		if appleStarter, err = cookbook.AppleStarter(card); err != nil {
			return err
		}
	}
	if entries, err := os.ReadDir(cookDir); err == nil && len(entries) > 0 {
		act.say("the Cookbook is already at " + cookDir)
		if missing := missingSeeds(cookDir, appleStarter); len(missing) > 0 {
			if err := act.do("add the Apple starter for "+card+" to the Cookbook", func() error {
				return addSeeds(cookDir, missing, "Add the Apple starter for "+card)
			}, seedPaths(missing)...); err != nil {
				return err
			}
		}
	} else if err := act.do("create the Cookbook (a git repo) in "+cookDir, func() error {
		var extra []cookbook.SeedFile
		if o.cpu {
			extra = append(extra, cpuStarter)
		}
		extra = append(extra, appleStarter...)
		res, err := createCookbook(cookDir, extra...)
		if res.Note != "" {
			fmt.Fprintln(out, "note: "+res.Note)
		}
		return err
	}, cookbookDetails(o)...); err != nil {
		return err
	}

	// 6. The executor's own part, and host.json.
	if executor == config.ExecutorBerth && !o.cpu {
		if err := act.do("install Berth (~/.local/bin/berth) and its user service (what `vesta berth install` does)", func() error {
			return env.installBerth(ctx, io.Discard)
		}); err != nil {
			return err
		}
	}
	name := o.name
	if name == "" {
		h, _ := env.hostname()
		name = hostNameFrom(h)
	}
	listen := []string{preflight.DefaultListen}
	if !hf.has("listen") {
		if ip := env.tailnetAddr(ctx); ip != "" && env.askYN(o, out, fmt.Sprintf("Also listen on your tailnet address %s (to reach the Web UI from your phone, and to join a Fleet later)?", ip), false) {
			listen = append(listen, ip+":7700")
		}
	}
	hf.set("name", name, o.name != "")
	hf.set("cards", []string{card}, o.card != "" || o.cpu)
	hf.set("cookbook", cookDir, o.cookbook != "")
	if newRegs != nil {
		hf.set("registry", newRegs, upgrade)
	}
	hf.set("listen", listen, false)
	if executor == config.ExecutorLocal && (o.exec != "" || o.cpu || env.goos != "darwin") {
		hf.set("executor", config.ExecutorLocal, o.exec != "" || o.cpu)
	}
	if executor == config.ExecutorBerth && env.goos == "linux" {
		if !hf.has("berth") {
			hf.set("berth", map[string]string{"bin": filepath.Join(env.home, ".local", "bin", "berth")}, false)
		}
	}
	hostChanged := hf.changed || !hf.exists
	if hostChanged {
		body, err := hf.marshal()
		if err != nil {
			return err
		}
		desc := "write " + hostPath
		if hf.exists {
			desc = "back up " + hostPath + " to host.json.bak, then write the new one"
		}
		if err := act.do(desc, func() error {
			if hf.exists {
				if err := atomicfile.Write(hostPath+".bak", hf.raw, 0o644); err != nil {
					return err
				}
			}
			if err := os.MkdirAll(filepath.Dir(hostPath), 0o755); err != nil {
				return err
			}
			return atomicfile.Write(hostPath, body, 0o644)
		}); err != nil {
			return err
		}
		if o.dryRun {
			fmt.Fprintf(out, "%s would hold:\n%s", hostPath, indent(string(body), "  "))
		} else if _, err := config.Load(hostPath); err != nil {
			return fmt.Errorf("the host.json init wrote does not load: %w", err)
		}
	} else {
		act.say(hostPath + " already says all of this")
	}

	// 7. The service.
	if o.noService {
		fmt.Fprintln(out, "service: skipped (--no-service); run vesta serve yourself, or vesta service install")
	} else if err := env.installService(ctx, o, out, &act, hostChanged && hf.exists); err != nil {
		return err
	}

	// 8. Finish.
	if o.dryRun {
		fmt.Fprintln(out, "then it waits for vesta serve, runs vesta doctor, and prints the pairing URL and QR code")
		return nil
	}
	var finishErr error
	if !o.noService {
		if err := env.waitServe(); err != nil {
			fmt.Fprintf(out, "vesta serve does not answer yet: %v\n", err)
			finishErr = err
		}
	}
	if err := env.doctor(out); err != nil && finishErr == nil {
		finishErr = err
	}
	if env.pingOK() {
		if err := env.pair(out); err != nil {
			fmt.Fprintf(out, "pairing: %v\n", err)
		}
	}
	fmt.Fprintf(out, "next: vesta try   (took %s)\n", env.now().Sub(start).Round(time.Second))
	return finishErr
}

// cookbookDetails are the lines a dry run lists under the Cookbook's creation.
func cookbookDetails(o initOpts) []string {
	if !o.cpu {
		return nil
	}
	return []string{starterFile + ": " + strings.TrimSpace(cpuStarter.Body) + " (vesta try picks LFM3 1.7B on the CPU)"}
}

// installService installs and starts the service; restart is set when host.json changed under a service that may already
// run.
func (e initEnv) installService(ctx context.Context, o initOpts, out io.Writer, act *stepper, restart bool) error {
	spec, err := e.service()
	if err != nil {
		return err
	}
	plan, err := spec.Install(true)
	if err != nil {
		return err
	}
	if restart && e.pingOK() {
		plan = append(plan, spec.Restart())
	}
	return act.do("install and start the user service ("+spec.Path()+")", func() error {
		return service.Apply(ctx, plan, e.run, func(msg string) { fmt.Fprintln(out, "note: "+msg) })
	}, plan.Descs()...)
}

func (e initEnv) pingOK() bool { return e.ping != nil && e.ping() == nil }

// waitServe waits up to 30 s for vesta serve to answer.
func (e initEnv) waitServe() error {
	var err error
	for i := 0; i < 60; i++ {
		if err = e.ping(); err == nil {
			return nil
		}
		e.sleep(500 * time.Millisecond)
	}
	return fmt.Errorf("%w (vesta serve logs: journalctl --user -u vesta, or ~/.local/state/vesta/serve.log on a Mac)", err)
}

// tailnetAddr is this machine's Tailscale IPv4 address, "" without Tailscale.
func (e initEnv) tailnetAddr(ctx context.Context) string {
	if _, err := e.lookPath("tailscale"); err != nil {
		return ""
	}
	out, err := e.run(ctx, "tailscale", "ip", "-4")
	if err != nil {
		return ""
	}
	first, _, _ := strings.Cut(strings.TrimSpace(out), "\n")
	return strings.TrimSpace(first)
}

func expandHome(p, home string) string {
	switch {
	case p == "~":
		return home
	case strings.HasPrefix(p, "~/"):
		return filepath.Join(home, p[2:])
	}
	return p
}

func indent(s, prefix string) string {
	lines := strings.SplitAfter(s, "\n")
	for i, l := range lines {
		if l != "" {
			lines[i] = prefix + l
		}
	}
	return strings.Join(lines, "")
}

// stepper prints each thing init does and, unless dry, does it.
type stepper struct {
	out io.Writer
	dry bool
}

func (s *stepper) say(msg string) { fmt.Fprintln(s.out, "  already: "+msg) }

// do runs fn and says what it did; under --dry-run it says "would" and does not run fn. details are lines listed under it
// in a dry run.
func (s *stepper) do(desc string, fn func() error, details ...string) error {
	if s.dry {
		fmt.Fprintln(s.out, "  would "+desc)
		for _, d := range details {
			fmt.Fprintln(s.out, "    "+d)
		}
		return nil
	}
	fmt.Fprintln(s.out, "  "+desc+" ...")
	if err := fn(); err != nil {
		return fmt.Errorf("%s: %w", desc, err)
	}
	return nil
}

// managedRegistries is the list `vesta init` writes: the Vesta Registry before Sybil's, both upstream, since the user
// wrote neither and the image allowlist applies to both.
func managedRegistries() config.Registries {
	var rs config.Registries
	for _, r := range managedRepos() {
		rs = append(rs, config.Registry{Name: r.name, Path: r.registryPath(), Role: config.RoleUpstream})
	}
	return rs
}

// isInitsOwnRegistry reports whether raw, host.json's registry, is the string form that points at the directory of init's
// own Sybil clone: what init wrote before it listed the Vesta Registry. A list, or any other directory, is the user's.
func isInitsOwnRegistry(raw json.RawMessage) bool {
	var dir string
	return json.Unmarshal(raw, &dir) == nil && filepath.Clean(dir) == sybilRepo.registryPath()
}

// loadRegistries merges the Registries' catalogues in order, as the Host reads them, without a Cookbook.
func loadRegistries(regs config.Registries) (*cookbook.Catalog, error) {
	loaded := make([]*cookbook.Catalog, len(regs))
	for i, r := range regs {
		c, err := cookbook.Load(r.Path, r.Name)
		if err != nil {
			return nil, err
		}
		loaded[i] = c
	}
	return cookbook.Merge(&cookbook.Catalog{}, loaded...), nil
}
