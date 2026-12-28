package cookbook

import (
	"embed"
	"encoding/json"
	"fmt"
	"io/fs"
)

// SeedFile is one file a new Cookbook holds, by path under its directory.
type SeedFile struct{ Path, Body string }

//go:embed testdata/apple/cards testdata/apple/engines testdata/apple/launches
var appleFS embed.FS

// AppleSeeds are the Apple cards, the llama.cpp Metal engine profile and the Apple starter's launch (testdata/apple),
// which `cookbook init` writes on a Mac so no copy from the source tree is needed.
func AppleSeeds() []SeedFile {
	var out []SeedFile
	_ = fs.WalkDir(appleFS, "testdata/apple", func(p string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		b, err := appleFS.ReadFile(p)
		if err == nil {
			out = append(out, SeedFile{Path: p[len("testdata/apple/"):], Body: string(b)})
		}
		return err
	})
	return out
}

// AppleStarterModel is the model of the Apple starter: LFM3-1.7B, which calls tools, at a 32K context that leaves macOS
// its memory on any Mac.
const AppleStarterModel = "lfm3-1.7b"

// appleStarterLaunch is the Apple starter's launch, one of AppleSeeds.
const appleStarterLaunch = "testdata/apple/launches/llama.cpp-metal-lfm3-1.7b-qad-q4-0-32k.json"

// AppleStarter is the Apple starter's launch and its recipe for card, the files `vesta init` writes into a Mac's
// Cookbook: a first model for a Mac whose chip no recipe of the Registry is proven on. Its recipe has no proof (none
// ran on card); `vesta try` offers it only when no proven recipe qualifies.
func AppleStarter(card string) ([]SeedFile, error) {
	b, err := appleFS.ReadFile(appleStarterLaunch)
	if err != nil {
		return nil, err
	}
	c := &Catalog{Launches: map[string]Launch{}, Profiles: map[string]Profile{}}
	if err := c.addLaunchFile(b); err != nil {
		return nil, err
	}
	var l Launch
	for _, x := range c.Launches {
		l = x
	}
	pin, err := Pin(l)
	if err != nil {
		return nil, err
	}
	w := l.Weights[0]
	r, err := json.MarshalIndent(map[string]any{
		"model": AppleStarterModel, "weights": w.Repo + "@" + w.Revision, "engine": l.ID + "@" + pin[:12],
		"set": map[string]any{}, "card": card, "proof": []any{},
	}, "", "  ")
	if err != nil {
		return nil, err
	}
	return []SeedFile{
		{Path: appleStarterLaunch[len("testdata/apple/"):], Body: string(b)},
		{Path: fmt.Sprintf("recipes/apple/%s/%s.llama.cpp.%dk.json", card, AppleStarterModel, l.Ctx/1024), Body: string(r) + "\n"},
	}, nil
}
