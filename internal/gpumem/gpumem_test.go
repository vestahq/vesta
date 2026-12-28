package gpumem

import (
	"testing"

	"github.com/vestahq/vesta/internal/config"
	"github.com/vestahq/vesta/internal/cookbook"
	"github.com/vestahq/vesta/internal/units"
)

func TestRuleAndReserve(t *testing.T) {
	for _, c := range []struct{ ramGiB, limitMiB, reserveGiB uint64 }{
		{16, 10922, 4}, {32, 21845, 8}, {64, 49152, 8}, {128, 98304, 8}, {24, 16384, 4},
	} {
		ram := c.ramGiB * units.GiB
		if got := Rule(ram) / units.MiB; got != c.limitMiB {
			t.Errorf("Rule(%d GiB) = %d MiB, want %d", c.ramGiB, got, c.limitMiB)
		}
		if got := DefaultReserve(ram) / units.GiB; got != c.reserveGiB {
			t.Errorf("DefaultReserve(%d GiB) = %d GiB, want %d", c.ramGiB, got, c.reserveGiB)
		}
	}
}

// host.json, then the sysctl, then the rule.
func TestLimitOrder(t *testing.T) {
	ram := 64 * uint64(units.GiB)
	var h config.Host
	if got := Of(h, true, ram, 0).Limit; got != 48*units.GiB {
		t.Errorf("rule: %d", got)
	}
	if got := Of(h, true, ram, 40*1024).Limit; got != 40*units.GiB {
		t.Errorf("sysctl: %d", got)
	}
	h.GPU = config.GPU{MemoryLimit: "56GiB", Reserve: "6GiB"}
	m := Of(h, true, ram, 40*1024)
	if m.Limit != 56*units.GiB || m.Reserve != 6*units.GiB {
		t.Errorf("host.json: %+v", m)
	}
	if d := Of(h, false, ram, 0); d.Limit != 0 || d.Unified || d.RAM != ram || d.View().Kind != KindDedicated || d.Label() != "VRAM" {
		t.Errorf("dedicated: %+v", d)
	}
}

// Every Apple card is unified, also the Registry's, whose files do not say unifiedMemory (apple-m4-24gb): a Mac
// read as a 24 GiB card kept no reserve for macOS and swapped.
func TestUnifiedNeedsAnAppleCard(t *testing.T) {
	cards := map[string]cookbook.Card{
		"mac":      {Vendor: "apple", Backend: "metal", Match: cookbook.CardMatch{UnifiedMemory: true}},
		"registry": {Vendor: "apple", Backend: "metal", VRAMGB: 24},
		"gb10":     {Vendor: "nvidia", Backend: "cuda", Match: cookbook.CardMatch{UnifiedMemory: true}},
		"rtx":      {Vendor: "nvidia", Backend: "cuda"},
	}
	for id, want := range map[string]bool{"mac": true, "registry": true, "gb10": false, "rtx": false, "none": false} {
		if got := Unified(config.Host{Cards: []string{id}}, cards); got != want {
			t.Errorf("Unified(%s) = %v, want %v", id, got, want)
		}
	}
}

// No source takes the GPU past the RAM.
func TestLimitIsClampedToRAM(t *testing.T) {
	h := config.Host{GPU: config.GPU{MemoryLimit: "64GiB"}}
	if got := Of(h, true, 32*units.GiB, 0).Limit; got != 32*units.GiB {
		t.Errorf("host.json: %d", got)
	}
	if got := Of(config.Host{}, true, 32*units.GiB, 40*1024).Limit; got != 32*units.GiB {
		t.Errorf("sysctl: %d", got)
	}
}

// A Host has no GPU when it names no card or only CPU cards; a card the Catalog does not know counts as a GPU, so a
// misspelt card is not read as a CPU Host. The view says kind "none" then, else the memory's own.
func TestNoGPU(t *testing.T) {
	cards := map[string]cookbook.Card{
		"cpu":     {Backend: "cpu"},
		"cpu2":    {Vendor: "cpu"},
		"rtx":     {Backend: "nvidia", VRAMGB: 24},
		"m3-24gb": {Backend: "metal", Match: cookbook.CardMatch{UnifiedMemory: true}},
	}
	for _, c := range []struct {
		cards []string
		want  bool
	}{
		{nil, true}, {[]string{"cpu"}, true}, {[]string{"cpu", "cpu2"}, true},
		{[]string{"rtx"}, false}, {[]string{"cpu", "rtx"}, false}, {[]string{"m3-24gb"}, false}, {[]string{"typo"}, false},
	} {
		if got := NoGPU(config.Host{Cards: c.cards}, cards); got != c.want {
			t.Errorf("NoGPU(%v) = %v, want %v", c.cards, got, c.want)
		}
	}
	mem := Of(config.Host{}, false, 0, 0)
	if v := ViewOf(mem, true); v.Kind != KindNone || v.Label != LabelNone {
		t.Errorf("view of a Host with no GPU = %+v", v)
	}
	if v := ViewOf(mem, false); v.Kind != KindDedicated || v.Label != LabelVRAM {
		t.Errorf("view of a Host with a card = %+v", v)
	}
}
