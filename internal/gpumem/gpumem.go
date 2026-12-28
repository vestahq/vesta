// Package gpumem is how a Host counts the memory its GPU may use. On a machine whose GPU shares memory with the CPU (an
// Apple Silicon Mac) the "card" total is a policy, not a size: macOS lets the GPU wire two thirds of the RAM up to 32 GB
// and three quarters above, and the GPU and the rest of the machine draw on one budget.
package gpumem

import (
	"github.com/vestahq/vesta/internal/config"
	"github.com/vestahq/vesta/internal/cookbook"
	"github.com/vestahq/vesta/internal/units"
)

// Words each kind of Host calls its card memory by.
const (
	KindUnified   = "unified"
	KindDedicated = "dedicated"
	// KindNone is a Host with no GPU to count memory of: no card in host.json, or only CPU cards.
	KindNone     = "none"
	LabelUnified = "GPU memory"
	LabelVRAM    = "VRAM"
	LabelNone    = "memory"
)

// Memory is what a Host's memory comes to. Limit and Reserve are 0 on a Host that is not Unified.
type Memory struct {
	Unified bool
	// Limit is what the GPU may take of RAM: host.json gpu.memory_limit, else sysctl iogpu.wired_limit_mb when not 0,
	// else Rule of RAM.
	Limit uint64
	RAM   uint64
	// Reserve is what macOS and the user's apps keep of RAM: host.json gpu.reserve, else DefaultReserve.
	Reserve uint64
}

// Rule is the GPU memory limit macOS applies to a machine of ram bytes: two thirds up to 32 GiB, three quarters above.
func Rule(ram uint64) uint64 {
	if ram <= 32*units.GiB {
		return ram * 2 / 3
	}
	return ram * 3 / 4
}

// DefaultReserve is the rule of thumb for what the system needs: 4 GiB up to 24 GiB of RAM, 8 GiB above. A heuristic,
// not Apple's.
func DefaultReserve(ram uint64) uint64 {
	if ram <= 24*units.GiB {
		return 4 * units.GiB
	}
	return 8 * units.GiB
}

// Of is the Memory of a Host with ram bytes of RAM and sysctl iogpu.wired_limit_mb of wiredMiB (0 is the default), for
// a unified Host or not. host.json's values are validated when it loads, so one that does not parse counts as unset.
func Of(h config.Host, unified bool, ram, wiredMiB uint64) Memory {
	m := Memory{Unified: unified, RAM: ram}
	if !unified {
		return m
	}
	m.Limit, m.Reserve = Rule(ram), DefaultReserve(ram)
	if wiredMiB > 0 {
		m.Limit = wiredMiB * units.MiB
	}
	if n, err := units.ParseSize(h.GPU.MemoryLimit); err == nil && h.GPU.MemoryLimit != "" {
		m.Limit = n
	}
	if ram > 0 {
		m.Limit = min(m.Limit, ram) // the GPU cannot take more than the machine has
	}
	if n, err := units.ParseSize(h.GPU.Reserve); err == nil && h.GPU.Reserve != "" {
		m.Reserve = n
	}
	return m
}

// Kind is KindUnified or KindDedicated.
func (m Memory) Kind() string {
	if m.Unified {
		return KindUnified
	}
	return KindDedicated
}

// Label is the word the UI and the CLI use for the memory of the card.
func (m Memory) Label() string {
	if m.Unified {
		return LabelUnified
	}
	return LabelVRAM
}

// TotalName is what the total of the memory is called in a Fit's detail: "GPU memory limit" or "card".
func (m Memory) TotalName() string {
	if m.Unified {
		return LabelUnified + " limit"
	}
	return "card"
}

// Name is what the memory is called in a sentence about who holds it: "GPU memory" or "card".
func (m Memory) Name() string {
	if m.Unified {
		return LabelUnified
	}
	return "card"
}

// View is the "memory" object of /status.
type View struct {
	Kind  string `json:"kind"`
	Label string `json:"label"`
	// Limit and RAM are bytes; 0 (omitted) on a dedicated Host.
	Limit uint64 `json:"limit,omitempty"`
	RAM   uint64 `json:"ram,omitempty"`
}

// View is m as /status says it.
func (m Memory) View() View {
	if !m.Unified {
		return View{Kind: KindDedicated, Label: LabelVRAM}
	}
	return View{Kind: KindUnified, Label: LabelUnified, Limit: m.Limit, RAM: m.RAM}
}

// Unified reports whether h has an Apple Silicon card among cards (the Catalog's): one of vendor apple or on the metal
// backend, whose memory is always the RAM whether its file says unifiedMemory or not (the Registry's Apple cards do
// not). NVIDIA's GB10 shares memory too, but the rule above is macOS's.
func Unified(h config.Host, cards map[string]cookbook.Card) bool {
	for _, id := range h.Cards {
		c, ok := cards[id]
		if ok && (c.Backend == "metal" || c.Vendor == "apple") {
			return true
		}
	}
	return false
}

// NoGPU reports whether h has no GPU: host.json names no card, or every card it names that the Catalog knows has the
// cpu backend. A card the Catalog does not know counts as a GPU, so a typo is not read as a CPU Host.
func NoGPU(h config.Host, cards map[string]cookbook.Card) bool {
	for _, id := range h.Cards {
		if c, ok := cards[id]; !ok || (c.Backend != "cpu" && c.Vendor != "cpu") {
			return false
		}
	}
	return true
}

// ViewOf is the "memory" object of /status for h: kind "none" when h has no GPU, else m's.
func ViewOf(m Memory, noGPU bool) View {
	if noGPU {
		return View{Kind: KindNone, Label: LabelNone}
	}
	return m.View()
}
