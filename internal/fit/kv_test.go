package fit_test

import (
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"github.com/vestahq/vesta/internal/config"
	"github.com/vestahq/vesta/internal/cookbook"
	"github.com/vestahq/vesta/internal/fit"
	"github.com/vestahq/vesta/internal/fit/fittest"
	"github.com/vestahq/vesta/internal/gguf/gguftest"
	"github.com/vestahq/vesta/internal/weights"
)

// qwenHeader is Qwen3.8 27B's GGUF header as far as its KV cache goes: 64 layers, one in four with attention, 4 KV
// heads of 256.
var qwenHeader = gguftest.Header("general.architecture", "qwen35", "qwen35.block_count", uint32(64),
	"qwen35.embedding_length", uint32(5120), "qwen35.attention.head_count", uint32(24),
	"qwen35.attention.head_count_kv", uint32(4), "qwen35.attention.key_length", uint32(256),
	"qwen35.attention.value_length", uint32(256), "qwen35.full_attention_interval", uint32(4))

// m4Mac is a 24 GiB Mac on the Registry's apple-m4-24gb card (its file does not say unifiedMemory) with the
// Registry's Qwen3.8 27B launch at ctx tokens, a reported proof, and its 11.1 GiB of weights installed.
func m4Mac(t *testing.T, ctx int) (config.Host, *cookbook.Catalog, cookbook.Recipe) {
	t.Helper()
	w := cookbook.Weights{Repo: "unsloth/Qwen3.8-27B-GGUF", Revision: rev, At: "models/q", Layout: "dir", Files: cookbook.OneOrMany{"q.gguf"}}
	l := cookbook.Launch{ID: "llama.cpp-metal-q", Kind: "host", Engine: "llama.cpp", Backend: "metal", Ctx: ctx, Seqs: 1,
		Command: []string{"llama-b11182/llama-server", "-m", "models/q/q.gguf", "-c", strconv.Itoa(ctx), "-np", "1",
			"-ctk", "q4_0", "-ctv", "q4_0", "--port", "8080"}, Weights: []cookbook.Weights{w}}
	r := cookbook.Recipe{ID: "apple-m4-24gb/qwen3.8-27b.llama.cpp", Model: "qwen3.8-27b", Engine: l.ID + "@0", Card: "apple-m4-24gb",
		Weights: w.Repo + "@" + w.Revision, Source: "registry", Proof: []cookbook.Proof{{At: "2026-09-25", TPS: 7.1, Reported: true}}}
	cat := &cookbook.Catalog{
		Cards:    map[string]cookbook.Card{"apple-m4-24gb": {ID: "apple-m4-24gb", Name: "Apple M4", Vendor: "apple", Backend: "metal", VRAMGB: 24}},
		Launches: map[string]cookbook.Launch{l.ID: l},
		Recipes:  []cookbook.Recipe{r},
	}
	h := config.Host{Name: "mac", Cards: []string{"apple-m4-24gb"}, Store: t.TempDir()}
	fittest.PutWeights(t, h, w, map[string]int64{"q.gguf": 11865007136})
	f, err := os.OpenFile(filepath.Join(weights.StoreDir(h, w), "q.gguf"), os.O_WRONLY, 0)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.WriteAt(qwenHeader, 0); err != nil {
		t.Fatal(err)
	}
	f.Close()
	return h, cat, r
}

// The 200K launch a tester's 24 GB Mac swapped with: its weights fit the GPU memory limit alone, but not with the 3.5
// GiB KV cache of its context, so the Verdict refuses a start and says why; at 32K it fits.
func TestVerdictCountsTheKVCacheOnAMac(t *testing.T) {
	m := fittest.Machine{RAM: 24 * gib, DiskFree: 1 << 40}
	h, cat, r := m4Mac(t, 204800)
	v, err := fit.Of(h, m, cat, nil, r)
	if err != nil {
		t.Fatal(err)
	}
	if v.KV.Tokens != 204800 || v.KV.Bytes < 3500*(1<<20) || v.KV.Bytes > 3700*(1<<20) {
		t.Fatalf("KV = %+v; want about 3.5 GiB for 200K tokens", v.KV)
	}
	for _, want := range []string{"3.5 GiB KV cache for 200K tokens", "GPU memory limit of mac is 16.0 GiB", "macOS would swap"} {
		if !strings.Contains(v.Room, want) {
			t.Fatalf("Room = %q; want it to say %q", v.Room, want)
		}
	}
	h, cat, r = m4Mac(t, 32768)
	if v, err = fit.Of(h, m, cat, nil, r); err != nil || v.Room != "" || v.KV.Tokens != 32768 {
		t.Fatalf("at 32K: Room %q, KV %+v, err %v; want it to fit", v.Room, v.KV, err)
	}
}
