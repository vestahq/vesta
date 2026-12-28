package cookbook

import (
	"cmp"
	"maps"
	"regexp"
	"slices"
	"strconv"
	"strings"
)

// appleIDRE is the id AppleCardID gives a Mac: "apple-<chip>-<memory>gb", the chip in lower case with hyphens
// ("m6", "m4-pro").
var appleIDRE = regexp.MustCompile(`^(apple-m[0-9]+(?:-[a-z]+)?)-([0-9]+)gb$`)

// AppleChip splits the id of an Apple Silicon card into its chip ("apple-m6", "apple-m4-pro") and its memory in GB;
// ok is false for any other id.
func AppleChip(id string) (chip string, gb int, ok bool) {
	m := appleIDRE.FindStringSubmatch(id)
	if m == nil {
		return "", 0, false
	}
	gb, err := strconv.Atoi(m[2])
	if err != nil || gb <= 0 {
		return "", 0, false
	}
	return m[1], gb, true
}

// AppleCard is the card of the Apple Silicon Mac whose id is id, for a Mac no card file describes: its chip and
// memory come from the id ("apple-m6-24gb" is an Apple M6 with 24 GB), and its memory is the RAM (unified). ok is false
// for an id that is not an Apple card's.
func AppleCard(id string) (Card, bool) {
	chip, gb, ok := AppleChip(id)
	if !ok {
		return Card{}, false
	}
	words := strings.Split(strings.TrimPrefix(chip, "apple-"), "-")
	for i, w := range words {
		words[i] = strings.ToUpper(w[:1]) + w[1:]
	}
	name := "Apple " + strings.Join(words, " ")
	return Card{ID: id, Name: name, Vendor: "apple", Backend: "metal", VRAMGB: gb,
		Match: CardMatch{UnifiedMemory: true}}, true
}

// AdoptHostCards makes the Catalog know the Host's cards ids and offer them the recipes of their kin. Every Apple
// Silicon Mac is a card, whatever its chip and memory: an Apple id the Catalog has no card for gets one (AppleCard,
// named as the same chip's card when the Catalog has one). And a Mac takes the recipes of its own chip with less
// memory: a recipe proven on an M6 with 16 GB is offered on an M6 with 24 GB, as a recipe of that card (same short
// name, Kin set to the card it was proven on), unless the card already has a recipe of that name. Whether it fits the
// larger Mac is Fit's to say. The closest memory wins when two smaller cards have a recipe of one name.
func (c *Catalog) AdoptHostCards(ids []string) {
	for _, id := range ids {
		chip, gb, ok := AppleChip(id)
		if !ok {
			continue
		}
		kin := map[string]int{} // card id -> its memory, for the same chip with less
		var sibling Card        // a card of the same chip, which names it
		for _, kid := range slices.Sorted(maps.Keys(c.Cards)) {
			if kchip, kgb, ok := AppleChip(kid); ok && kchip == chip && kid != id {
				sibling = c.Cards[kid]
				if kgb < gb {
					kin[kid] = kgb
				}
			}
		}
		if _, known := c.Cards[id]; !known {
			card, _ := AppleCard(id)
			if sibling.Name != "" {
				card.Name, card.Match.Names = sibling.Name, sibling.Match.Names
			}
			c.Cards[id] = card
		}
		if len(kin) == 0 {
			continue
		}
		have := map[string]bool{}
		var borrowed []Recipe
		for _, r := range c.Recipes {
			switch {
			case r.Card == id:
				have[r.Short()] = true
			case kin[r.Card] > 0 && !r.Draft:
				borrowed = append(borrowed, r)
			}
		}
		slices.SortStableFunc(borrowed, func(a, b Recipe) int { return -cmp.Compare(kin[a.Card], kin[b.Card]) })
		for _, r := range borrowed {
			if have[r.Short()] {
				continue
			}
			have[r.Short()] = true
			r.Kin, r.Card, r.ID = r.Card, id, id+"/"+r.Short()
			c.Recipes = append(c.Recipes, r)
		}
	}
}
