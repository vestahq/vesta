package fit_test

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/vestahq/vesta/internal/config"
	"github.com/vestahq/vesta/internal/cookbook"
	"github.com/vestahq/vesta/internal/fit"
	"github.com/vestahq/vesta/internal/fit/fittest"
	"github.com/vestahq/vesta/internal/telemetry"
)

const (
	gib       = 1 << 30
	rev       = "ed40e7da625f594fc9c4990f5f66be24873c22d7"
	recipeID  = "rtx-5090-32gb/m.basalt.64k"
	regRecipe = "rtx-5090-32gb/m.reg.64k"
)

// roomy is a machine with room to spare and no Nix store path.
var roomy = fittest.Machine{RAM: 1 << 40, DiskFree: 1 << 40}

// launchWeights is the weights list of both launches: one file, m.basalt, in the store.
const launchWeights = `[{"repo":"org/m","revision":"` + rev + `","at":"/models/m","layout":"dir","files":"m.basalt"}]`

// regLaunch describes the Registry launch of the proven recipe. Command and Weights are JSON.
type regLaunch struct {
	ID        string
	Engine    string
	Command   string
	Weights   string
	Ctx       int
	Withdrawn bool // the recipe's one proof is withdrawn
}

// sameReg is a Registry launch with the requested launch's engine, weights and ctx: its proof applies.
var sameReg = regLaunch{ID: "reg-basalt", Engine: "basalt", Command: `["basalt"]`, Weights: launchWeights, Ctx: 65536}

// writeFile creates path with body, making parent directories.
func writeFile(t *testing.T, path, body string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
}

// catalog loads a cookbook with one card of cardGB, a host launch and a cookbook recipe for model m. When registry is
// true it also loads the Registry's proven recipe (sameReg), and merges the two.
func catalog(t *testing.T, cardGB int, registry bool) *cookbook.Catalog {
	t.Helper()
	var reg *regLaunch
	if registry {
		reg = &sameReg
	}
	return catalogWith(t, cardGB, reg)
}

// catalogWith is catalog with the Registry's proven launch given by reg. A nil reg loads no Registry.
func catalogWith(t *testing.T, cardGB int, reg *regLaunch) *cookbook.Catalog {
	t.Helper()
	return catalogFor(t, cardGB, launchWeights, reg)
}

// catalogFor is catalogWith with the cookbook's host launch loading hostWeights, a JSON weights list.
func catalogFor(t *testing.T, cardGB int, hostWeights string, reg *regLaunch) *cookbook.Catalog {
	t.Helper()
	root := t.TempDir()
	cb := filepath.Join(root, "cookbook")
	writeFile(t, filepath.Join(cb, "cards", "rtx-5090-32gb.json"),
		fmt.Sprintf(`{"id":"rtx-5090-32gb","name":"RTX 5090","vendor":"nvidia","backend":"cuda","vram_gb":%d}`, cardGB))
	writeFile(t, filepath.Join(cb, "launches", "basalt-x.json"),
		`{"id":"basalt-x","kind":"host","engine":"basalt","command":["basalt"],"port":8000,"weights":`+hostWeights+`,"ctx":65536}`)
	writeFile(t, filepath.Join(cb, "recipes", "rtx-5090-32gb", "m.basalt.64k.json"),
		`{"model":"m","weights":"org/m@`+rev+`","engine":"basalt-x@abcdef","set":{},"card":"rtx-5090-32gb","proof":[]}`)
	regDir := filepath.Join(root, "registry")
	if reg != nil {
		proof := `{"at":"2026-11-30","on":"alpaca","gpu":"rtx-5090","launch_sha256":"abcdef","gates":"pass","tps":40,"prefill":900,"served":"m","log":"log"`
		if reg.Withdrawn {
			proof += `,"withdrawn":true`
		}
		writeFile(t, filepath.Join(regDir, "launches", reg.ID+".json"),
			fmt.Sprintf(`{"id":%q,"kind":"host","engine":%q,"command":%s,"port":8001,"weights":%s,"ctx":%d,"needs":{"host_ram_gb":16,"disk_gb":25.9}}`,
				reg.ID, reg.Engine, reg.Command, reg.Weights, reg.Ctx))
		writeFile(t, filepath.Join(regDir, "recipes", "rtx-5090-32gb", "m.reg.64k.json"),
			`{"model":"m","weights":"org/m@`+rev+`","engine":"`+reg.ID+`@abcdef","set":{},"card":"rtx-5090-32gb","proof":[`+proof+`}]}`)
	}
	cbCat, err := cookbook.Load(cb, "cookbook")
	if err != nil {
		t.Fatal(err)
	}
	regCat, err := cookbook.Load(regDir, "registry")
	if err != nil {
		t.Fatal(err)
	}
	return cookbook.Merge(cbCat, regCat)
}

// host returns a Host with its own store directory and the one card of catalog().
func host(t *testing.T) config.Host {
	return config.Host{Name: "alpaca", Cards: []string{"rtx-5090-32gb"}, Store: t.TempDir()}
}

// putWeights installs the weights of catalog() in h's store: m.basalt, size bytes long.
func putWeights(t *testing.T, h config.Host, size int64) {
	t.Helper()
	fittest.PutWeights(t, h, cookbook.Weights{Repo: "org/m", Revision: rev}, map[string]int64{"m.basalt": size})
}

// store opens a telemetry store in a temp dir.
func store(t *testing.T) *telemetry.Store {
	t.Helper()
	st, err := telemetry.Open(filepath.Join(t.TempDir(), "telemetry.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	return st
}

// ready records a Ready Event of the m.basalt.64k recipe.
func ready(t *testing.T, st *telemetry.Store, at time.Time, loadMS int64, vram uint64) {
	t.Helper()
	err := st.AddEvent(telemetry.Event{At: at, Host: "alpaca", Deployment: "m.basalt.64k", Recipe: recipeID,
		Kind: telemetry.KindReady, Cause: "cli", LoadMS: loadMS, VRAM: vram})
	if err != nil {
		t.Fatal(err)
	}
}

func TestFitMeasuredFits(t *testing.T) {
	cat := catalog(t, 32, false)
	h := host(t)
	putWeights(t, h, 100)
	st := store(t)
	at := time.Date(2026, 12, 2, 12, 0, 0, 0, time.Local)
	fit.PinNow(t, at.Add(40*time.Second))
	ready(t, st, time.Date(2026, 11, 30, 10, 0, 0, 0, time.Local), 40000, 30*gib)
	ready(t, st, time.Date(2026, 12, 1, 10, 0, 0, 0, time.Local), 41000, 30*gib)
	ready(t, st, at, 42000, 30*gib)
	if err := st.AddSample(telemetry.Sample{At: at, Host: "alpaca", Deployment: "m.basalt.64k",
		VRAMUsed: 30 * gib, VRAMTotal: 32 * gib, DeploymentVRAM: 30 * gib, RAMUsed: 2 * gib}); err != nil {
		t.Fatal(err)
	}

	got, err := fit.Fit(h, roomy, cat, st, "m.basalt.64k")
	if err != nil {
		t.Fatal(err)
	}
	want := fit.Answer{Recipe: recipeID, Card: "rtx-5090-32gb", Fits: "yes", VRAM: 30 * gib, RAM: 2 * gib, Disk: 100,
		Source: "measured", Detail: "3 runs, last 2026-12-02, median load 41s; deployment VRAM peak 30.0 GiB; " +
			"host RAM peak 2.0 GiB while running (host-wide); against 32.0 GiB free (card 32.0, other processes 0.0, sample 40s old)"}
	if got != want {
		t.Fatalf("Fit = %+v, want %+v", got, want)
	}
}

// A measured peak takes the whole room but no more: 31.9 GiB does not fit beside 1 GiB of other processes on a 32 GiB
// card.
func TestFitMeasuredDoesNotFit(t *testing.T) {
	cat := catalog(t, 32, false)
	h := host(t)
	st := store(t)
	at := time.Date(2026, 12, 2, 12, 0, 0, 0, time.Local)
	fit.PinNow(t, at.Add(time.Second))
	ready(t, st, at, 41000, 31*gib+900<<20)
	sampleOfHost(t, st, h, at, 1, 32, 0)

	got, err := fit.Fit(h, roomy, cat, st, "m.basalt.64k")
	if err != nil {
		t.Fatal(err)
	}
	if got.Fits != "no" || got.Source != "measured" {
		t.Fatalf("Fit = %+v, want Fits no from measured", got)
	}
}

// The 98% margin is for estimates: a peak measured on this card already holds all the engine took, so 23.49 GiB fits a
// 24 GiB card beside 0.1 GiB of other processes (qwen4 on vicuna's 3090, refused as contested on 2026-12-07).
func TestFitMeasuredTakesTheWholeRoom(t *testing.T) {
	cat := catalog(t, 24, false)
	h := host(t)
	putWeights(t, h, 100)
	st := store(t)
	at := time.Date(2026, 12, 7, 13, 35, 44, 0, time.Local)
	fit.PinNow(t, at.Add(time.Second))
	ready(t, st, at.Add(-time.Hour), 30000, 25224544256)
	sampleOfHost(t, st, h, at, 0.1, 24, 0)

	got, err := fit.Fit(h, roomy, cat, st, "m.basalt.64k")
	if err != nil {
		t.Fatal(err)
	}
	if got.Fits != "yes" {
		t.Fatalf("Fit = %+v, want Fits yes", got)
	}
	v, err := fit.Of(h, roomy, cat, st, resolve(t, cat, h, "m.basalt.64k"))
	if err != nil {
		t.Fatal(err)
	}
	if v.Card != "" {
		t.Fatalf("Card = %q, want empty", v.Card)
	}
}

func TestFitMeasuredWinsOverRegistry(t *testing.T) {
	cat := catalog(t, 32, true)
	h := host(t)
	st := store(t)
	ready(t, st, time.Date(2026, 12, 2, 12, 0, 0, 0, time.Local), 41000, 30*gib)

	got, err := fit.Fit(h, roomy, cat, st, "m.basalt.64k")
	if err != nil {
		t.Fatal(err)
	}
	if got.Source != "measured" {
		t.Fatalf("Source = %q, want measured", got.Source)
	}
}

func TestFitRequestedWithoutReadyFallsThrough(t *testing.T) {
	cat := catalog(t, 32, false)
	h := host(t)
	putWeights(t, h, 100)
	st := store(t)
	err := st.AddEvent(telemetry.Event{At: time.Date(2026, 12, 2, 12, 0, 0, 0, time.Local), Host: "alpaca",
		Deployment: "m.basalt.64k", Recipe: recipeID, Kind: telemetry.KindRequested, Cause: "cli"})
	if err != nil {
		t.Fatal(err)
	}

	got, err := fit.Fit(h, roomy, cat, st, "m.basalt.64k")
	if err != nil {
		t.Fatal(err)
	}
	if got.Source != "estimate" {
		t.Fatalf("Source = %q, want estimate", got.Source)
	}
}

func TestFitRegistryProvenOnCard(t *testing.T) {
	cat := catalog(t, 32, true)
	h := host(t)
	st := store(t)
	putWeights(t, h, 100)

	got, err := fit.Fit(h, roomy, cat, st, "m.basalt.64k")
	if err != nil {
		t.Fatal(err)
	}
	want := fit.Answer{Recipe: recipeID, Card: "rtx-5090-32gb", Fits: "yes", VRAM: 0, RAM: 16 * gib, Disk: 100,
		Source: "registry", Registry: "registry", Detail: "proven on this card by " + regRecipe + "; launch needs 16.0 GiB RAM, 25.9 GiB disk"}
	if got != want {
		t.Fatalf("Fit = %+v, want %+v", got, want)
	}
}

// A proven Registry recipe applies only when its launch has the requested launch's engine, weights and a ctx at
// least as long. Otherwise the estimate answers.
func TestFitRegistryNotApplicable(t *testing.T) {
	q4 := `[{"repo":"org/m","revision":"` + rev + `","at":"/models/m","layout":"dir","files":"m.q4"}]`
	cases := map[string]regLaunch{
		"other engine":  {ID: "reg-vllm", Engine: "vllm", Command: `["vllm"]`, Weights: launchWeights, Ctx: 65536},
		"other weights": {ID: "reg-basalt", Engine: "basalt", Command: `["basalt"]`, Weights: q4, Ctx: 65536},
		"smaller ctx":   {ID: "reg-basalt", Engine: "basalt", Command: `["basalt"]`, Weights: launchWeights, Ctx: 32768},
	}
	for name, reg := range cases {
		t.Run(name, func(t *testing.T) {
			cat := catalogWith(t, 32, &reg)
			h := host(t)
			putWeights(t, h, 100)

			got, err := fit.Fit(h, roomy, cat, store(t), "m.basalt.64k")
			if err != nil {
				t.Fatal(err)
			}
			if got.Source != "estimate" {
				t.Fatalf("Source = %q, want estimate (Fit = %+v)", got.Source, got)
			}
		})
	}
}

func TestFitEstimateFits(t *testing.T) {
	cat := catalog(t, 32, false)
	h := host(t)
	putWeights(t, h, 100)
	st := store(t)

	got, err := fit.Fit(h, roomy, cat, st, "m.basalt.64k")
	if err != nil {
		t.Fatal(err)
	}
	want := fit.Answer{Recipe: recipeID, Card: "rtx-5090-32gb", Fits: "yes", VRAM: 110, RAM: 0, Disk: 100,
		Source: "estimate", Detail: "weights files only x 1.10 (no KV cache: Vesta sizes it from a GGUF model only); against 32.0 GiB (no recent sample; card total)"}
	if got != want {
		t.Fatalf("Fit = %+v, want %+v", got, want)
	}
}

func TestFitEstimateDoesNotFit(t *testing.T) {
	cat := catalog(t, 1, false)
	h := host(t)
	putWeights(t, h, 2*gib)
	st := store(t)

	got, err := fit.Fit(h, roomy, cat, st, "m.basalt.64k")
	if err != nil {
		t.Fatal(err)
	}
	if got.Fits != "no" || got.Source != "estimate" || got.Disk != 2*gib {
		t.Fatalf("Fit = %+v, want Fits no from estimate with Disk 2 GiB", got)
	}
}

// Weights the store does not have yet: not installed, so no, whatever the estimate cannot say.
func TestFitEstimateUnknownWithoutWeights(t *testing.T) {
	cat := catalog(t, 32, false)
	h := host(t)
	st := store(t)

	got, err := fit.Fit(h, roomy, cat, st, "m.basalt.64k")
	if err != nil {
		t.Fatal(err)
	}
	want := fit.Answer{Recipe: recipeID, Card: "rtx-5090-32gb", Fits: "no", Source: "estimate",
		Detail: "not installed on alpaca: run vesta install m.basalt.64k; weights not on this Host"}
	if got != want {
		t.Fatalf("Fit = %+v, want %+v", got, want)
	}
}

func TestFitUnknownModel(t *testing.T) {
	cat := catalog(t, 32, false)
	if _, err := fit.Fit(host(t), roomy, cat, store(t), "no-such-model"); err == nil {
		t.Fatal("unknown model: want error")
	}
}

// A launch that lists no weights is not measured by its weights: the estimate is unknown, not a yes from zero bytes.
// A weights entry that lists no files is its whole revision, which the store's manifest measures.
func TestFitEstimateWithoutWeightsListed(t *testing.T) {
	h := host(t)
	putWeights(t, h, 100)
	got, err := fit.Fit(h, roomy, catalogFor(t, 32, `[]`, nil), store(t), "m.basalt.64k")
	want := fit.Answer{Recipe: recipeID, Card: "rtx-5090-32gb", Fits: "unknown", Source: "estimate", Detail: "no weights listed"}
	if err != nil || got != want {
		t.Fatalf("no weights: Fit = %+v, %v; want %+v", got, err, want)
	}
	whole := `[{"repo":"org/m","revision":"` + rev + `","at":"/models/m","layout":"dir","files":""}]`
	got, err = fit.Fit(h, roomy, catalogFor(t, 32, whole, nil), store(t), "m.basalt.64k")
	if err != nil || got.Disk != 100 || got.Fits != "yes" || got.Source != "estimate" {
		t.Fatalf("no files: Fit = %+v, %v; want the whole revision's 100 bytes", got, err)
	}
}

// A Ready event with no VRAM peak (the usage read failed) is no measurement: the answer falls through.
func TestFitMeasuredZeroVRAMIsUnmeasured(t *testing.T) {
	cases := map[string]struct {
		registry bool
		source   string
	}{
		"estimate": {registry: false, source: "estimate"},
		"registry": {registry: true, source: "registry"},
	}
	for name, c := range cases {
		t.Run(name, func(t *testing.T) {
			cat := catalog(t, 32, c.registry)
			h := host(t)
			putWeights(t, h, 100)
			st := store(t)
			ready(t, st, time.Date(2026, 12, 2, 12, 0, 0, 0, time.Local), 41000, 0)

			got, err := fit.Fit(h, roomy, cat, st, "m.basalt.64k")
			if err != nil {
				t.Fatal(err)
			}
			if got.Source != c.source {
				t.Fatalf("Source = %q, want %s (Fit = %+v)", got.Source, c.source, got)
			}
		})
	}
}

// A withdrawn Registry proof is no proof: the estimate answers.
func TestFitRegistryWithdrawnDoesNotApply(t *testing.T) {
	reg := sameReg
	reg.Withdrawn = true
	cat := catalogWith(t, 32, &reg)
	h := host(t)
	putWeights(t, h, 100)

	got, err := fit.Fit(h, roomy, cat, store(t), "m.basalt.64k")
	if err != nil {
		t.Fatal(err)
	}
	if got.Source != "estimate" {
		t.Fatalf("Source = %q, want estimate (Fit = %+v)", got.Source, got)
	}
}

// sampleOfHost records one 1 s sample of h at at: the card's usage and total, and the deployment's share of the usage,
// all in GiB.
func sampleOfHost(t *testing.T, st *telemetry.Store, h config.Host, at time.Time, usedGiB, totalGiB, deploymentGiB float64) {
	t.Helper()
	if err := st.AddSample(telemetry.Sample{At: at, Host: h.Name, Deployment: "m.basalt.64k",
		VRAMUsed: uint64(usedGiB * gib), VRAMTotal: uint64(totalGiB * gib), DeploymentVRAM: uint64(deploymentGiB * gib)}); err != nil {
		t.Fatal(err)
	}
}

// Other processes on the card (the sample's usage less its deployment's) come off the card's total while the sample is
// recent: 6.9 GiB of another process leaves 24.9 GiB, and a 28.5 GiB peak does not fit in it.
func TestFitMeasuredSubtractsOtherProcesses(t *testing.T) {
	cat := catalog(t, 32, false)
	h := host(t)
	st := store(t)
	putWeights(t, h, 100)
	at := time.Date(2026, 12, 2, 12, 0, 0, 0, time.Local)
	fit.PinNow(t, at.Add(40*time.Second))
	ready(t, st, at, 41000, uint64(28.5*gib))
	sampleOfHost(t, st, h, at, 26.9, 31.8, 20)

	got, err := fit.Fit(h, roomy, cat, st, "m.basalt.64k")
	if err != nil {
		t.Fatal(err)
	}
	want := fit.Answer{Recipe: recipeID, Card: "rtx-5090-32gb", Fits: "no", VRAM: uint64(28.5 * gib), Disk: 100,
		Source: "measured", Detail: "1 run, last 2026-12-02, median load 41s; deployment VRAM peak 28.5 GiB; " +
			"against 24.9 GiB free (card 31.8, other processes 6.9, sample 40s old)"}
	if got != want {
		t.Fatalf("Fit = %+v, want %+v", got, want)
	}
}

// Without a sample of this Host within five minutes, the card's total stands: 28.5 GiB fits 32 GiB.
func TestFitMeasuredRoomIsCardTotalWithoutRecentSample(t *testing.T) {
	at := time.Date(2026, 12, 2, 12, 0, 0, 0, time.Local)
	cases := map[string]bool{"no sample": false, "sample 6 min old": true}
	for name, sampled := range cases {
		t.Run(name, func(t *testing.T) {
			cat := catalog(t, 32, false)
			h := host(t)
			st := store(t)
			putWeights(t, h, 100)
			fit.PinNow(t, at.Add(6*time.Minute))
			ready(t, st, at, 41000, uint64(28.5*gib))
			if sampled {
				sampleOfHost(t, st, h, at, 26.9, 31.8, 20)
			}

			got, err := fit.Fit(h, roomy, cat, st, "m.basalt.64k")
			if err != nil {
				t.Fatal(err)
			}
			want := fit.Answer{Recipe: recipeID, Card: "rtx-5090-32gb", Fits: "yes", VRAM: uint64(28.5 * gib), Disk: 100,
				Source: "measured", Detail: "1 run, last 2026-12-02, median load 41s; deployment VRAM peak 28.5 GiB; " +
					"against 32.0 GiB (no recent sample; card total)"}
			if got != want {
				t.Fatalf("Fit = %+v, want %+v", got, want)
			}
		})
	}
}

// The estimate uses the same room: 26 GiB of weights make 28.6 GiB, which 24.9 GiB does not hold.
func TestFitEstimateSubtractsOtherProcesses(t *testing.T) {
	cat := catalog(t, 32, false)
	h := host(t)
	putWeights(t, h, int64(26*gib))
	st := store(t)
	at := time.Date(2026, 12, 2, 12, 0, 0, 0, time.Local)
	fit.PinNow(t, at.Add(40*time.Second))
	sampleOfHost(t, st, h, at, 26.9, 31.8, 20)

	got, err := fit.Fit(h, roomy, cat, st, "m.basalt.64k")
	if err != nil {
		t.Fatal(err)
	}
	want := fit.Answer{Recipe: recipeID, Card: "rtx-5090-32gb", Fits: "no", VRAM: uint64(26*gib) * 11 / 10, Disk: uint64(26 * gib),
		Source: "estimate", Detail: "weights files only x 1.10 (no KV cache: Vesta sizes it from a GGUF model only); against 24.9 GiB free (card 31.8, other processes 6.9, sample 40s old)"}
	if got != want {
		t.Fatalf("Fit = %+v, want %+v", got, want)
	}
}

// Any Registry's proven recipe answers, and the answer names the Registry that proved it.
func TestFitNamesTheRegistryThatProvedIt(t *testing.T) {
	cat := catalog(t, 32, true)
	for i := range cat.Recipes {
		if cat.Recipes[i].Source == "registry" {
			cat.Recipes[i].Source = "sybil"
		}
	}
	h := host(t)
	putWeights(t, h, 100)
	got, err := fit.Fit(h, roomy, cat, store(t), "m.basalt.64k")
	if err != nil || got.Source != "registry" || got.Registry != "sybil" {
		t.Fatalf("Fit = %+v, %v; want a registry answer from sybil", got, err)
	}
}

// A card whose memory cannot be read (no sample, and a card file without memory: a machine with no GPU) is not "yes":
// even a recipe the Registry proved on the card says unknown, and what a start is told is that vesta doctor has the cause.
func TestFitIsUnknownWhenTheCardCannotBeRead(t *testing.T) {
	cat := catalog(t, 0, true)
	h := host(t)
	st := store(t)
	putWeights(t, h, 100)

	got, err := fit.Fit(h, roomy, cat, st, "m.basalt.64k")
	if err != nil {
		t.Fatal(err)
	}
	if got.Fits != "unknown" || !strings.HasSuffix(got.Detail, "; "+fit.NoGPUSample) {
		t.Fatalf("Fit = %+v; want unknown, ending with %q", got, fit.NoGPUSample)
	}
	r, err := cat.Resolve("m.basalt.64k", h.Cards)
	if err != nil {
		t.Fatal(err)
	}
	v, err := fit.Of(h, roomy, cat, st, r)
	if err != nil {
		t.Fatal(err)
	}
	if !v.CardUnread || v.Card != fit.NoGPUSample {
		t.Errorf("Verdict card = %q, unread %v; want %q, not 'card contested ... 0.0 GiB'", v.Card, v.CardUnread, fit.NoGPUSample)
	}

	// A sample that says the card has memory makes it readable again, and a "no" stays a "no".
	at := time.Date(2026, 12, 2, 12, 0, 0, 0, time.Local)
	fit.PinNow(t, at.Add(time.Second))
	if err := st.AddSample(telemetry.Sample{At: at, Host: "alpaca", VRAMTotal: 32 * gib}); err != nil {
		t.Fatal(err)
	}
	if got, err := fit.Fit(h, roomy, cat, st, "m.basalt.64k"); err != nil || got.Fits != "yes" {
		t.Errorf("with a sample: Fit = %+v, %v; want yes", got, err)
	}
	if err := st.AddSample(telemetry.Sample{At: at.Add(time.Second), Host: "alpaca", VRAMTotal: 0}); err != nil {
		t.Fatal(err)
	}
	fit.PinNow(t, at.Add(2*time.Second))
	if got, err := fit.Fit(h, roomy, cat, st, "m.basalt.64k"); err != nil || got.Fits != "unknown" {
		t.Errorf("with a sample of no memory: Fit = %+v, %v; want unknown", got, err)
	}
}

// A CPU card has no memory of its own to read or to contest: with no GPU sample, or a sample of no memory, a recipe the
// Registry proved on it fits, and a start is not told that vesta doctor has the cause.
func TestFitOnACPUCardNeedsNoGPUSample(t *testing.T) {
	cat := catalog(t, 0, true)
	card := cat.Cards["rtx-5090-32gb"]
	card.Backend = cookbook.BackendCPU
	cat.Cards["rtx-5090-32gb"] = card
	h := host(t)
	st := store(t)
	putWeights(t, h, 100)
	at := time.Date(2026, 12, 2, 12, 0, 0, 0, time.Local)
	for _, sample := range []bool{false, true} {
		if sample {
			fit.PinNow(t, at.Add(time.Second))
			if err := st.AddSample(telemetry.Sample{At: at, Host: "alpaca", VRAMTotal: 0}); err != nil {
				t.Fatal(err)
			}
		}
		if got, err := fit.Fit(h, roomy, cat, st, "m.basalt.64k"); err != nil || got.Fits != "yes" {
			t.Errorf("sample %v: Fit = %+v, %v; want yes", sample, got, err)
		}
		r, err := cat.Resolve("m.basalt.64k", h.Cards)
		if err != nil {
			t.Fatal(err)
		}
		if v, err := fit.Of(h, roomy, cat, st, r); err != nil || v.CardUnread || v.Card != "" {
			t.Errorf("sample %v: Verdict card = %q, unread %v, %v; want neither", sample, v.Card, v.CardUnread, err)
		}
	}
}

// The readings of 30 December, 02:27:08 to :19, while qwen4 freed memory: the card's usage fell a second before qwen4's
// own did, so what other processes held read as 1.06 GiB, where it was 2.88. The Fit goes by the least and said yes to an
// engine that needs 29.0 GiB; the steady reading does not.
func TestUnsteadySeesThroughAMisreadOfOtherProcesses(t *testing.T) {
	cat := catalog(t, 32, false)
	h := host(t)
	putWeights(t, h, 100)
	const total = 34190917632
	at := time.Date(2026, 12, 30, 2, 27, 8, 0, time.Local)
	g := func(x float64) uint64 { return uint64(x * gib) }
	type reading struct{ used, own float64 }
	misread := []reading{{28.25, 25.37}, {28.25, 25.37}, {28.25, 25.37}, {28.24, 25.37}, {28.24, 25.37}, {28.24, 25.37}, {28.24, 25.37},
		{28.24, 25.37}, {29.29, 25.37}, {27.47, 25.37}, {27.47, 26.41}, {27.51, 26.41}}
	for _, c := range []struct {
		name     string
		readings []reading
		fits     bool
		steady   bool
	}{
		{"others misread while the engine frees memory", misread, true, false},
		{"only two samples, one of them misread", misread[8:10], true, false},
		{"room on every reading", []reading{{27.8, 25.2}, {27.8, 25.2}, {27.9, 25.2}, {27.8, 25.2}}, true, true},
		{"one reading too high", []reading{{27.8, 25.2}, {27.8, 25.2}, {29.3, 25.2}, {27.8, 25.2}, {27.8, 25.2}}, true, true},
	} {
		t.Run(c.name, func(t *testing.T) {
			st := store(t)
			ready(t, st, at.Add(-time.Hour), 40000, g(29.0))
			for i, r := range c.readings {
				if err := st.AddSample(telemetry.Sample{At: at.Add(time.Duration(i) * time.Second), Host: "alpaca", Deployment: "qwen4",
					VRAMUsed: g(r.used), VRAMTotal: total, DeploymentVRAM: g(r.own)}); err != nil {
					t.Fatal(err)
				}
			}
			fit.PinNow(t, at.Add(time.Duration(len(c.readings))*time.Second))
			r, err := cat.Resolve("m.basalt.64k", h.Cards)
			if err != nil {
				t.Fatal(err)
			}
			v, err := fit.Of(h, roomy, cat, st, r)
			if err != nil {
				t.Fatal(err)
			}
			if why := fit.Unsteady(h, cat, st, v); (v.Card == "") != c.fits || (why == "") != c.steady {
				t.Fatalf("Card %q, Unsteady %q; want fits %v, steady %v", v.Card, why, c.fits, c.steady)
			}
		})
	}
}
