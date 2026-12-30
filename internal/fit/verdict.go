package fit

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/vestahq/vesta/internal/config"
	"github.com/vestahq/vesta/internal/cookbook"
	"github.com/vestahq/vesta/internal/gpumem"
	"github.com/vestahq/vesta/internal/install/mark"
	"github.com/vestahq/vesta/internal/telemetry"
	"github.com/vestahq/vesta/internal/units"
	"github.com/vestahq/vesta/internal/weights"
)

var (
	// ErrNotInstalled is wrapped by Verdict.Installed's error: weights of the Store, a Nix engine or a container image the Host lacks.
	ErrNotInstalled = errors.New("not installed")
	// ErrNoLaunch is wrapped by Of's error when the recipe's launch does not render; launch.Render refuses it too.
	ErrNoLaunch = errors.New("no launch")
)

// Room is what a Host offers a launch besides its cards, in bytes: its RAM, and the free disk of its weights store.
// 0 is unknown, and unknown never says no.
type Room struct {
	RAM      uint64
	DiskFree uint64
}

// Disk is the filesystem a path is on: the bytes free there for this user, and Dev, a number that is the same for
// paths on one filesystem. Free 0 is unknown, and unknown never says no.
type Disk struct {
	Free uint64
	Dev  uint64
}

// Machine is what a Host's Fit reads from the machine itself rather than from vesta's files: its room, the disk a path
// is on, whether a Nix store path is there and whether a container image is. Real reads this machine; fittest.Machine
// is a fixed one.
type Machine interface {
	Room(h config.Host) Room
	// Disk is the filesystem of path, or of its nearest existing parent when path is not made yet.
	Disk(path string) Disk
	HasStorePath(path string) bool
	// Memory is how h counts its memory: for a unified Host the GPU limit, the RAM and the reserve (gpumem.Of), else
	// only the RAM. The Host is unified when its card is (gpumem.Unified), which the caller says.
	Memory(h config.Host, unified bool) gpumem.Memory
	// HasImage is false only when docker says it has no such image; an image whose presence cannot be told counts.
	HasImage(ref string) bool
}

// Real is this machine: MemTotal, the free space of h's store (weights.Free), the disks as they are, the Nix store as
// it is and docker's images. What cannot be read stays 0, or counts as there.
var Real Machine = &realMachine{}

// imageTTL is how long the answer of docker about an image holds: Rooms asks once per recipe, and each ask is a
// process.
const imageTTL = 30 * time.Second

// imageWait bounds one docker image inspect.
const imageWait = 5 * time.Second

type realMachine struct {
	mu     sync.Mutex
	images map[string]imageSeen
	wired  wiredSeen
	ram    uint64
}

// wiredSeen is the last read of sysctl iogpu.wired_limit_mb.
type wiredSeen struct {
	mib uint64
	at  time.Time
}

type imageSeen struct {
	present bool
	at      time.Time
}

func (*realMachine) Room(h config.Host) Room {
	r := Room{DiskFree: weights.Free(h)}
	if _, total, err := telemetry.HostRAM(); err == nil {
		r.RAM = total
	}
	return r
}

func (r *realMachine) Memory(h config.Host, unified bool) gpumem.Memory {
	total := r.ramTotal()
	if !unified {
		return gpumem.Of(h, false, total, 0)
	}
	return gpumem.Of(h, true, total, r.wiredLimitMiB())
}

// ramTotal is the machine's RAM, read until it succeeds once: it does not change, and on a Mac reading it forks.
func (r *realMachine) ramTotal() uint64 {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.ram == 0 {
		if _, t, err := telemetry.HostRAM(); err == nil {
			r.ram = t
		}
	}
	return r.ram
}

// wiredLimitMiB is sysctl iogpu.wired_limit_mb on macOS, 0 (the default) when it is not set or cannot be read. It is
// asked at most once per imageTTL.
func (r *realMachine) wiredLimitMiB() uint64 {
	if runtime.GOOS != "darwin" {
		return 0
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if !r.wired.at.IsZero() && time.Since(r.wired.at) < imageTTL {
		return r.wired.mib
	}
	ctx, cancel := context.WithTimeout(context.Background(), imageWait)
	defer cancel()
	var mib uint64
	if out, err := exec.CommandContext(ctx, "sysctl", "-n", "iogpu.wired_limit_mb").Output(); err == nil {
		mib, _ = strconv.ParseUint(strings.TrimSpace(string(out)), 10, 64)
	}
	r.wired = wiredSeen{mib, time.Now()}
	return mib
}

func (*realMachine) Disk(path string) Disk {
	for dir := filepath.Clean(path); path != ""; dir = filepath.Dir(dir) {
		var st syscall.Statfs_t
		err := syscall.Statfs(dir, &st)
		if err == nil {
			d := Disk{Free: uint64(st.Bavail) * uint64(st.Bsize)}
			if fi, err := os.Stat(dir); err == nil {
				if sys, ok := fi.Sys().(*syscall.Stat_t); ok {
					d.Dev = uint64(sys.Dev)
				}
			}
			return d
		}
		if !errors.Is(err, fs.ErrNotExist) || dir == filepath.Dir(dir) {
			break
		}
	}
	return Disk{}
}

func (*realMachine) HasStorePath(path string) bool {
	_, err := os.Stat(path)
	return err == nil
}

func (r *realMachine) HasImage(ref string) bool {
	r.mu.Lock()
	seen, ok := r.images[ref]
	r.mu.Unlock()
	if ok && time.Since(seen.at) < imageTTL {
		return seen.present
	}
	present := dockerHasImage(ref)
	r.mu.Lock()
	if r.images == nil {
		r.images = map[string]imageSeen{}
	}
	r.images[ref] = imageSeen{present, time.Now()}
	r.mu.Unlock()
	return present
}

// dockerHasImage is false only when docker answers that it has no image ref. No docker, a daemon that does not
// answer or a slow one tell nothing about the image, and vesta doctor is where they are reported.
func dockerHasImage(ref string) bool {
	ctx, cancel := context.WithTimeout(context.Background(), imageWait)
	defer cancel()
	var stderr bytes.Buffer
	cmd := exec.CommandContext(ctx, "docker", "image", "inspect", "--format", "{{.Id}}", ref)
	cmd.Stderr = &stderr
	err := cmd.Run()
	var ee *exec.ExitError
	return err == nil || !errors.As(err, &ee) || !strings.Contains(stderr.String(), "No such image")
}

// Verdict is a recipe's Fit on a Host: what of it is not installed there, why the Host lacks the RAM or disk it
// needs, and why the card cannot host it. A Verdict is read once; its methods read nothing more.
type Verdict struct {
	Recipe  cookbook.Recipe
	Launch  cookbook.Launch
	Missing []cookbook.Weights // weights of the Store that are not installed; adopted weights never are
	Engine  error              // nil, or why the launch's Nix engine is not installed as pinned, or its image not pulled (wraps ErrNotInstalled)
	Room    string             // "", or why the Host lacks the RAM or disk (on a unified Host, the pool of GPU memory and RAM); the RAM and disk are "" once the recipe reached Ready here
	// Card is "", or why the card cannot host the recipe at its best estimate: the free VRAM after the processes
	// without a lease hold it is below what the recipe needs. The cause names who holds it, like the CLI's Fit.
	Card string
	// CardUnread is true when the Host has no card memory to judge against: no sample of the card within the window
	// and a card file without memory, or a sample that says 0. Card then is NoGPUSample, and Fit says "unknown".
	CardUnread bool
	// CardFree is the card memory a start may take on h now: the card's total less what other processes hold, which is
	// what Card is judged against (cardVRAM); the Deployments of a Group that stay loaded are not others. 0 when
	// CardFreeKnown is false: a CPU card, no store, or a card whose memory cannot be read.
	CardFree      uint64
	CardFreeKnown bool
	// KV is the KV cache the launch allocates for its context (KVCache), read from its weights on this Host; zero when
	// they are not here or it cannot be counted.
	KV KV

	host  string
	room  Room            // the Host's room as measured
	mem   gpumem.Memory   // how the Host counts its memory
	disks installDisks    // where an install of a Nix launch writes; zero for any other launch
	needs cookbook.Launch // the launch whose "needs" apply (needsOf)
	disk  uint64          // bytes of the weights on this Host; 0 unless here
	here  bool            // every weights entry is on this Host
	peak  telemetry.Peak  // the recipe's runs on this Host
	ran   bool            // it reached Ready here
}

// Installed is nil when the recipe is installed on the Host, else an error wrapping ErrNotInstalled that names what
// is missing: its weights first, then its engine.
func (v Verdict) Installed() error {
	if len(v.Missing) > 0 {
		keys := make([]string, len(v.Missing))
		for i, w := range v.Missing {
			keys[i] = w.Repo + "@" + w.Revision
		}
		return fmt.Errorf("weights %s not in the store: %w", strings.Join(keys, ", "), ErrNotInstalled)
	}
	return v.Engine
}

// installDisks is what of reads, for a Nix launch, of the disks its install writes to: the store (weights), the run
// directory (preparation) and the Nix store (build, when the pinned path is not there yet).
type installDisks struct {
	store, run, nix Disk
	runDir, nixDir  string
	build           bool // the pinned store path is not in the Nix store yet
}

// nixMinimum is the free space asked of the Nix store to build a package that has none: a CUDA stack takes several
// GiB. A launch that knows better says needs.nix_gb.
const nixMinimum = 8 * units.GiB

// InstallRoom is the room check of vesta install: why the Host lacks the RAM or disk, with the disk counted as if the
// install had downloaded nothing yet, since its preparation is what downloads. A run here does not pass it. fetch is
// the bytes of weights still to download when the caller knows them (weights.Remaining), else 0, and then
// needs.disk_gb is what the weights take. Each use of disk is checked against the filesystem it lands on: the
// weights in the store, a preparation (needs.disk_gb of a launch with nix.prepare) in the run directory and a
// Nix build in the Nix store; uses on one filesystem are added.
func (v Verdict) InstallRoom(fetch uint64) string {
	if why := ramShortfall(v.host, v.needs, v.room); why != "" {
		return why
	}
	l := v.Launch
	disk := needGiB(v.needs, "disk_gb") * units.GiB
	prepare := len(l.PrepareArgs()) > 0
	type use struct {
		what string
		need uint64
	}
	type spot struct {
		disk Disk
		uses []use
	}
	var groups []*spot
	add := func(d Disk, u use) {
		if u.need == 0 || d.Free == 0 {
			return
		}
		for _, g := range groups {
			if d.Dev != 0 && g.disk.Dev == d.Dev {
				g.disk.Free = min(g.disk.Free, d.Free)
				g.uses = append(g.uses, u)
				return
			}
		}
		groups = append(groups, &spot{d, []use{u}})
	}
	switch {
	case fetch > 0:
		add(v.disks.store, use{"its weights", fetch})
	case !prepare:
		add(v.disks.store, use{"its weights", uint64(disk)})
	}
	if prepare {
		add(v.disks.run, use{"its preparation in " + v.disks.runDir, uint64(disk)})
	}
	if v.disks.build {
		need := uint64(needGiB(v.needs, "nix_gb") * units.GiB)
		if need == 0 {
			need = nixMinimum
		}
		add(v.disks.nix, use{"its Nix build in " + v.disks.nixDir, need})
	}
	for _, g := range groups {
		var total uint64
		parts := make([]string, len(g.uses))
		for i, u := range g.uses {
			total += u.need
			parts[i] = u.what + " " + units.TrimBytes(u.need)
		}
		if total <= g.disk.Free {
			continue
		}
		free := units.TrimBytes(g.disk.Free) + " GiB free"
		if len(g.uses) == 1 {
			return "needs " + units.TrimBytes(total) + " GiB disk for " + g.uses[0].what + "; " + v.host + " has " + free
		}
		return "needs " + units.TrimBytes(total) + " GiB disk (" + strings.Join(parts, " + ") + "); " + v.host + " has " + free
	}
	return ""
}

// WantsFetchSize reports whether InstallRoom is better for the size of the weights still to fetch: some are missing
// and needs.disk_gb does not say what they take, because it is absent or counts a preparation (nix.prepare).
func (v Verdict) WantsFetchSize() bool {
	prepare := len(v.Launch.PrepareArgs()) > 0
	return len(v.Missing) > 0 && (prepare || needGiB(v.needs, "disk_gb") == 0)
}

// Why is the one reason the recipe cannot start on the Host, or "": its room first, since installing does not make
// RAM, then its install.
func (v Verdict) Why() string {
	if v.Room != "" {
		return v.Room
	}
	if v.Installed() != nil {
		return v.notInstalled()
	}
	return ""
}

// notInstalled says how to install the recipe.
func (v Verdict) notInstalled() string {
	return "not installed on " + v.host + ": run vesta install " + v.Recipe.Short()
}

// Of reads r's Verdict on h: its launch, its weights in the Store, its Nix engine's mark and store path, its runs on h
// (st; nil knows of none) and h's room (m). A launch that does not render is an error wrapping ErrNoLaunch; a weights
// directory or mark that cannot be read is an error of its own.
func Of(h config.Host, m Machine, cat *cookbook.Catalog, st *telemetry.Store, r cookbook.Recipe) (Verdict, error) {
	return of(h, m, m.Room(h), m.Memory(h, gpumem.Unified(h, cat.Cards)), cat, st, r)
}

// of is Of with h's room already measured.
func of(h config.Host, m Machine, room Room, mem gpumem.Memory, cat *cookbook.Catalog, st *telemetry.Store, r cookbook.Recipe) (Verdict, error) {
	l, err := cat.Launch(r)
	if err != nil {
		return Verdict{}, fmt.Errorf("%s: %w", r.ID, noLaunch{err})
	}
	v := Verdict{Recipe: r, Launch: l, host: h.Name, room: room, mem: mem, here: true}
	for _, w := range l.Weights {
		n, err := weights.Size(h, w)
		switch {
		case err == nil:
			v.disk += n
		case errors.Is(err, fs.ErrNotExist):
			v.here = false
			if !weights.IsAdopted(h, w) {
				v.Missing = append(v.Missing, w)
			}
		default:
			return Verdict{}, err
		}
	}
	if !v.here {
		v.disk = 0
	} else {
		v.KV, _ = localKV(h, l)
	}
	if v.Engine, err = engine(m, l); err != nil {
		return Verdict{}, err
	}
	v.disks = installDisksOf(h, m, room, l)
	if st != nil {
		p, ok, err := st.PeakFor(r.ID)
		if err != nil {
			return Verdict{}, err
		}
		v.peak, v.ran = p, ok && p.Runs > 0
	}
	v.needs = needsOf(cat, r, l)
	if !v.ran {
		v.Room = shortfall(h.Name, v.needs, room, v.here)
	}
	if card, ok := cat.Cards[r.Card]; ok {
		v.CardUnread = cardUnread(st, h, mem, card)
	}
	v.Card = cardBlocked(st, h, cat, v)
	if card, ok := cat.Cards[r.Card]; ok && st != nil && !card.CPU() && !v.CardUnread {
		if free, _, _, err := cardVRAM(st, h, mem, card); err == nil {
			v.CardFree, v.CardFreeKnown = free, true
		}
	}
	if v.Room == "" {
		// On a unified Host the GPU memory the recipe takes and its RAM are one pool, whether it ran here or not.
		if need, measured := v.estimate(); need > 0 {
			v.Room = v.unifiedShortfall(need, measured)
		}
	}
	return v, nil
}

// cardBlocked is why the card cannot host the recipe at its best estimate: the measured peak when the recipe ran on
// this Host, else the weights' and KV cache's size x 1.10 when the weights are on this Host; "" when no estimate exists. The free
// memory is cardVRAM's, and the comparison is Fit's (fitsIn). A CPU card holds nothing to contest: "".
func cardBlocked(st *telemetry.Store, h config.Host, cat *cookbook.Catalog, v Verdict) string {
	card, ok := cat.Cards[v.Recipe.Card]
	if !ok || card.CPU() {
		return ""
	}
	need, measured := v.estimate()
	if need == 0 || st == nil {
		return ""
	}
	if v.CardUnread {
		return NoGPUSample
	}
	free, other, _, err := cardVRAM(st, h, v.mem, card)
	if err != nil {
		return ""
	}
	if fitsIn(need, free, measured) {
		return ""
	}
	return fmt.Sprintf("%s contested: other processes hold %s; %s needs %s free",
		v.mem.Name(), units.Bytes(other), v.Recipe.Short(), units.Bytes(need))
}

// Unsteady is why the card v found room on has none on a steady reading, or "". Card judges by the least other processes
// held in otherWindow, which forgives a Deployment's lease that trails the card's usage while it loads; while it frees
// memory the lease trails the other way, and for a few seconds the others read as holding less than they do. This one
// goes by the median of the window, for a start that would stop a Deployment that works.
func Unsteady(h config.Host, cat *cookbook.Catalog, st *telemetry.Store, v Verdict) string {
	card, ok := cat.Cards[v.Recipe.Card]
	need, measured := v.estimate()
	if !ok || card.CPU() || st == nil || need == 0 || v.CardUnread {
		return ""
	}
	oldest := now().Add(-sampleWindow)
	x, ok, err := st.LatestSample(h.Name, oldest)
	if err != nil || !ok {
		return ""
	}
	other, err := st.MedianOther(h.Name, x.At.Add(-otherWindow), oldest, steadySamples)
	if err != nil || fitsIn(need, x.VRAMTotal-min(other, x.VRAMTotal), measured) {
		return ""
	}
	return fmt.Sprintf("the %s has room for it only on some of the last readings: other processes held %s in most, and it needs %s free",
		v.mem.Name(), units.Bytes(other), units.Bytes(need))
}

// estimate is the card memory the recipe needs at its best estimate: the measured peak when the recipe ran on this
// Host, else the weights' size and the KV cache for the launch's context x 1.10 (the engine's buffers, which grow with
// both) when they are on this Host; 0 when neither exists.
func (v Verdict) estimate() (need uint64, measured bool) {
	switch {
	case v.ran && v.peak.VRAM > 0:
		return v.peak.VRAM, true
	case v.here && v.disk > 0:
		return (v.disk + v.KV.Bytes) * 11 / 10, false
	}
	return 0, false
}

// noLaunch is a launch that does not render: its own error, which also is ErrNoLaunch.
type noLaunch struct{ err error }

func (e noLaunch) Error() string   { return e.err.Error() }
func (e noLaunch) Unwrap() []error { return []error{e.err, ErrNoLaunch} }

// installDisksOf reads the disks l's install writes to, when l is a Nix, archive or Python launch.
func installDisksOf(h config.Host, m Machine, room Room, l cookbook.Launch) installDisks {
	if l.Nix == nil && l.Archive == nil && l.Python == nil {
		return installDisks{store: Disk{Free: room.DiskFree}}
	}
	d := installDisks{store: m.Disk(h.Store), runDir: mark.RunDir(l.ID)}
	if len(l.PrepareArgs()) > 0 {
		d.run = m.Disk(d.runDir)
	}
	if out, ok := l.NixOut(); ok && !m.HasStorePath(out) {
		d.build, d.nixDir = true, filepath.Dir(out)
		d.nix = m.Disk(d.nixDir)
	}
	return d
}

// engine is nil for a launch that needs no more than its weights, which Verdict.Missing says. A Nix launch is
// installed as it pins: a mark naming its store path and its preparation, and that path in the Nix store. A container
// launch is installed when its image is pulled: a mark of vesta install naming the image, or docker having it.
// Otherwise engine says why not, wrapping ErrNotInstalled. A mark that cannot be read is the returned error.
func engine(m Machine, l cookbook.Launch) (why, err error) {
	if l.Archive != nil {
		return archive(l)
	}
	if l.Python != nil {
		return python(l)
	}
	if l.Nix == nil {
		return image(m, l)
	}
	out, ok := l.NixOut()
	if !ok {
		return fmt.Errorf("launch %s pins no store path (install %q): %w", l.ID, l.Install, ErrNotInstalled), nil
	}
	mk, ok, err := mark.Read(l.ID)
	switch {
	case err != nil:
		return nil, err
	case !ok:
		return ErrNotInstalled, nil
	case mk.Out != out:
		return fmt.Errorf("installed %s, the launch pins %s: %w", mk.Out, out, ErrNotInstalled), nil
	case !slices.Equal(mk.Prepare, l.Nix.Prepare):
		return fmt.Errorf("installed with another preparation: %w", ErrNotInstalled), nil
	case !m.HasStorePath(out):
		return fmt.Errorf("the engine %s is not in the Nix store: %w", out, ErrNotInstalled), nil
	}
	return nil, nil
}

// archive is nil for an archive launch installed as it pins: a mark naming the sha256 and the preparation, and the
// unpacked directory still there.
func archive(l cookbook.Launch) (why, err error) {
	_, sha, ok := l.ArchivePin()
	if !ok {
		return fmt.Errorf("launch %s pins no archive (install %q): %w", l.ID, l.Install, ErrNotInstalled), nil
	}
	mk, ok, err := mark.Read(l.ID)
	switch {
	case err != nil:
		return nil, err
	case !ok:
		return ErrNotInstalled, nil
	case mk.Archive != sha:
		return fmt.Errorf("installed archive %s, the launch pins %s: %w", mk.Archive, sha, ErrNotInstalled), nil
	case !slices.Equal(mk.Prepare, l.Archive.Prepare):
		return fmt.Errorf("installed with another preparation: %w", ErrNotInstalled), nil
	}
	if fi, err := os.Stat(mark.EngineDir(l.ID, sha)); err != nil || !fi.IsDir() {
		return fmt.Errorf("the engine %s is gone: %w", mark.EngineDir(l.ID, sha), ErrNotInstalled), nil
	}
	return nil, nil
}

// python is nil for a Python launch installed as it pins: a mark naming the sha256 of its lock and the preparation,
// and the environment's directory still there.
func python(l cookbook.Launch) (why, err error) {
	sha, ok := l.PythonLock()
	if !ok {
		return fmt.Errorf("launch %s has no valid python lock: %w", l.ID, ErrNotInstalled), nil
	}
	mk, ok, err := mark.Read(l.ID)
	switch {
	case err != nil:
		return nil, err
	case !ok:
		return ErrNotInstalled, nil
	case mk.Python != sha:
		return fmt.Errorf("installed environment of lock %.12s, the launch pins %.12s: %w", mk.Python, sha, ErrNotInstalled), nil
	case !slices.Equal(mk.Prepare, l.Python.Prepare):
		return fmt.Errorf("installed with another preparation: %w", ErrNotInstalled), nil
	}
	if fi, err := os.Stat(mark.EngineDir(l.ID, sha)); err != nil || !fi.IsDir() {
		return fmt.Errorf("the environment %s is gone: %w", mark.EngineDir(l.ID, sha), ErrNotInstalled), nil
	}
	return nil, nil
}

// image is nil for a launch that runs no container image or whose image is pulled (see engine).
func image(m Machine, l cookbook.Launch) (why, err error) {
	if l.Kind == "host" || l.Image == "" {
		return nil, nil
	}
	ref := l.ImageRef()
	mk, ok, err := mark.Read(l.ID)
	switch {
	case err != nil:
		return nil, err
	case ok && mk.Image == ref, m.HasImage(ref):
		return nil, nil
	}
	return fmt.Errorf("image %s is not pulled: %w", ref, ErrNotInstalled), nil
}

// Report is what a Host says of its recipes: Why is Verdict.Why of each ("" when it can start), Installed whether
// Verdict.Installed finds the weights and engine in place. A recipe whose Verdict cannot be read is absent from
// Installed, its error is its Why.
type Report struct {
	Why       map[string]string
	Installed map[string]bool
}

// Rooms is the Report of every recipe of cat on h's cards whose launch renders. A recipe whose Verdict cannot be
// read cannot start, and the error is its reason. Peers send it in /v1/vesta/measured; the Models view reads it.
func Rooms(h config.Host, m Machine, cat *cookbook.Catalog, st *telemetry.Store) Report {
	room := m.Room(h)
	mem := m.Memory(h, gpumem.Unified(h, cat.Cards))
	out := Report{Why: map[string]string{}, Installed: map[string]bool{}}
	for _, r := range cat.Recipes {
		if !slices.Contains(h.Cards, r.Card) {
			continue
		}
		v, err := of(h, m, room, mem, cat, st, r)
		switch {
		case errors.Is(err, ErrNoLaunch):
		case err != nil:
			out.Why[r.ID] = err.Error()
		default:
			out.Why[r.ID] = v.Why()
			out.Installed[r.ID] = v.Installed() == nil
		}
	}
	return out
}

// needsOf is the launch whose "needs" apply to r: its own launch when it says, else the Registry launch that proved
// it on its card (the one Fit answers from), else its own.
func needsOf(cat *cookbook.Catalog, r cookbook.Recipe, launch cookbook.Launch) cookbook.Launch {
	if _, ok := launch.Raw["needs"]; ok {
		return launch
	}
	if _, pl, ok := provenOnCard(cat, r, launch); ok {
		return pl
	}
	return launch
}

// shortfall says why the host named name, with room, cannot run a launch with l's needs, or "": the RAM it needs is
// above the Host's, or its weights are not on the Host (weightsHere false) and the disk they need is above the free
// disk.
func shortfall(name string, l cookbook.Launch, room Room, weightsHere bool) string {
	if why := ramShortfall(name, l, room); why != "" {
		return why
	}
	if disk := needGiB(l, "disk_gb"); !weightsHere && room.DiskFree > 0 && disk*units.GiB > float64(room.DiskFree) {
		return "needs " + units.Trim(disk) + " GiB disk for its weights; " + name + " has " +
			units.TrimBytes(room.DiskFree) + " GiB free"
	}
	return ""
}

// ramShortfall says why the host named name, with room, lacks the RAM l's needs ask, or "".
func ramShortfall(name string, l cookbook.Launch, room Room) string {
	if ram := needGiB(l, "host_ram_gb"); room.RAM > 0 && ram*units.GiB > float64(room.RAM) {
		return "needs " + units.Trim(ram) + " GiB RAM; " + name + " has " + units.TrimBytes(room.RAM) + " GiB"
	}
	return ""
}

// peakRAM is the host RAM peak measured while the recipe ran here; 0 when it did not.
func (v Verdict) peakRAM() uint64 {
	if v.ran {
		return v.peak.RAM
	}
	return 0
}

// unifiedShortfall says why a unified Host cannot hold a recipe that takes gpu bytes of GPU memory (measured, or an
// estimate): an estimate above the GPU memory limit (fitsIn), unless a proof run on this very card shows it loads; or
// that and the RAM its launch needs adding up (they are one pool) to more than the RAM less the reserve. Either way
// macOS would swap. "" for any other Host, and when the need is not known to be too much.
func (v Verdict) unifiedShortfall(gpu uint64, measured bool) string {
	if !v.mem.Unified || v.mem.RAM == 0 || gpu == 0 {
		return ""
	}
	what := units.Bytes(gpu) + " GPU memory"
	if !measured && v.KV.Bytes > 0 {
		what += fmt.Sprintf(" (weights and a %s KV cache for %s tokens, x 1.10)", units.Bytes(v.KV.Bytes), tokensText(v.KV.Tokens))
	}
	if !measured && !v.provenHere() && v.mem.Limit > 0 && !fitsIn(gpu, v.mem.Limit, false) {
		return fmt.Sprintf("needs %s; the GPU memory limit of %s is %s, so macOS would swap: pick a recipe with a shorter context or smaller weights",
			what, v.host, units.Bytes(v.mem.Limit))
	}
	budget := uint64(0)
	if v.mem.RAM > v.mem.Reserve {
		budget = v.mem.RAM - v.mem.Reserve
	}
	// The launch's RAM need, or the host RAM peak measured while it ran (host-wide, so only ever a larger need).
	ram := max(uint64(needGiB(v.needs, "host_ram_gb")*units.GiB), v.peakRAM())
	if gpu+ram <= budget {
		return ""
	}
	return fmt.Sprintf("needs %s + %s RAM = %s, one pool; %s has %s RAM less a %s reserve (gpu.reserve) = %s, so macOS would swap",
		what, units.Bytes(ram), units.Bytes(gpu+ram), v.host, units.Bytes(v.mem.RAM), units.Bytes(v.mem.Reserve), units.Bytes(budget))
}

// provenHere reports whether a proof run on the recipe's own card (not a smaller Mac's, not only reported by its
// author) shows it loads there, which outweighs an estimate.
func (v Verdict) provenHere() bool {
	if v.Recipe.Kin != "" || v.Recipe.Draft {
		return false
	}
	return slices.ContainsFunc(v.Recipe.Proof, func(p cookbook.Proof) bool { return !p.Withdrawn && !p.Reported })
}

// NeedGiB is the number the recipe's "needs" give under key ("host_ram_gb", "disk_gb"), in GiB; 0 when it says none.
// The needs are the launch's own, else those of the Registry launch that proved the recipe on its card.
func (v Verdict) NeedGiB(key string) float64 { return needGiB(v.needs, key) }

// OnDisk is the bytes of the recipe's weights in this Host's store; 0 unless all of them are there.
func (v Verdict) OnDisk() uint64 { return v.disk }
