package cookbook

import (
	"slices"
	"strconv"
	"testing"
)

// A Mac whose card no file names is known by its id, named as its chip's card when there is one; it takes the
// recipes of its chip with less memory (the closest first), keeps its own recipes, and never takes another chip's or a
// larger Mac's.
func TestAdoptHostCards(t *testing.T) {
	c := &Catalog{
		Cards: map[string]Card{
			"apple-m6-8gb":  {ID: "apple-m6-8gb", Name: "Apple M6", Vendor: "apple", VRAMGB: 8, Match: CardMatch{Names: []string{"applem6"}}},
			"apple-m6-16gb": {ID: "apple-m6-16gb", Name: "Apple M6", Vendor: "apple", VRAMGB: 16},
			"apple-m6-32gb": {ID: "apple-m6-32gb", Name: "Apple M6", Vendor: "apple", VRAMGB: 32},
			"apple-m4-24gb": {ID: "apple-m4-24gb", Name: "Apple M4", Vendor: "apple", VRAMGB: 24},
		},
		Recipes: []Recipe{
			{ID: "apple-m6-8gb/a.llama.cpp.8k", Card: "apple-m6-8gb", Model: "a8"},
			{ID: "apple-m6-16gb/a.llama.cpp.8k", Card: "apple-m6-16gb", Model: "a16"},
			{ID: "apple-m6-16gb/d.llama.cpp.8k", Card: "apple-m6-16gb", Draft: true},
			{ID: "apple-m6-32gb/big.llama.cpp.8k", Card: "apple-m6-32gb"},
			{ID: "apple-m4-24gb/q.llama.cpp.200k", Card: "apple-m4-24gb"},
		},
	}
	c.AdoptHostCards([]string{"apple-m6-24gb", "apple-m7-pro-48gb", "rtx-5090-32gb"})

	m6 := c.Cards["apple-m6-24gb"]
	if m6.Name != "Apple M6" || m6.VRAMGB != 24 || m6.Vendor != "apple" || m6.Backend != "metal" || !m6.Match.UnifiedMemory ||
		!slices.Equal(m6.Match.Names, []string{"applem6"}) {
		t.Errorf("apple-m6-24gb = %+v", m6)
	}
	if m7 := c.Cards["apple-m7-pro-48gb"]; m7.Name != "Apple M7 Pro" || m7.VRAMGB != 48 {
		t.Errorf("a chip never seen: %+v", m7)
	}
	if _, ok := c.Cards["rtx-5090-32gb"]; ok {
		t.Error("an NVIDIA id became a card")
	}
	var got []string
	for _, r := range c.Recipes {
		if r.Card == "apple-m6-24gb" {
			got = append(got, r.ID+" from "+r.Kin+" "+r.Model)
		}
	}
	if want := []string{"apple-m6-24gb/a.llama.cpp.8k from apple-m6-16gb a16"}; !slices.Equal(got, want) {
		t.Errorf("recipes of apple-m6-24gb = %q, want %q", got, want)
	}
}

func TestAppleChip(t *testing.T) {
	for id, want := range map[string]string{"apple-m6-24gb": "apple-m6 24", "apple-m4-pro-48gb": "apple-m4-pro 48"} {
		chip, gb, ok := AppleChip(id)
		if !ok || chip+" "+strconv.Itoa(gb) != want {
			t.Errorf("AppleChip(%q) = %q %d %v, want %q", id, chip, gb, ok, want)
		}
	}
	for _, id := range []string{"rtx-4090-24gb", "apple-m6", "apple-m6-0gb", "x86-64-avx2-cpu"} {
		if _, _, ok := AppleChip(id); ok {
			t.Errorf("AppleChip(%q) is an Apple card", id)
		}
	}
}
