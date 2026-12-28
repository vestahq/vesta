package gguf

import (
	"bytes"
	"strings"
	"testing"

	"github.com/vestahq/vesta/internal/gguf/gguftest"
)

const gib = 1 << 30

// The headers of the models whose fit on a Mac this counts, reduced to what sizes their KV cache; the sizes are what
// llama.cpp reports for them.
func TestKVBytes(t *testing.T) {
	for _, c := range []struct {
		name       string
		hdr        []byte
		ctx, seqs  uint64
		ctk, ctv   string
		wantGiB    float64
		toleranceG float64
	}{
		{
			// Qwen3.8 27B: one layer in four has attention (the others are linear), 4 KV heads of 256.
			name: "full attention interval",
			hdr: gguftest.Header("general.architecture", "qwen35", "qwen35.block_count", uint32(64), "qwen35.embedding_length", uint32(5120),
				"qwen35.attention.head_count", uint32(24), "qwen35.attention.head_count_kv", uint32(4),
				"qwen35.attention.key_length", uint32(256), "qwen35.attention.value_length", uint32(256),
				"qwen35.full_attention_interval", uint32(4), "tokenizer.ggml.tokens", []string{"a", "b"}),
			ctx: 204800, seqs: 1, ctk: "q4_0", ctv: "q4_0", wantGiB: 3.52, toleranceG: 0.01,
		},
		{
			// Inkling 2 Mini: sliding-window layers but one in six, layers 6-17 looped three times; llama.cpp reports
			// 3,442 MiB at 2 x 64K with q8_0 keys and f16 values.
			name: "sliding window and loop",
			hdr: gguftest.Header("general.architecture", "inkling2_loop", "inkling2_loop.block_count", uint32(24),
				"inkling2_loop.embedding_length", uint32(2304),
				"inkling2_loop.attention.head_count", repeat(24, 24), "inkling2_loop.attention.head_count_kv", repeat(8, 24),
				"inkling2_loop.attention.key_length", uint32(128), "inkling2_loop.attention.value_length", uint32(128),
				"inkling2_loop.attention.sliding_window", uint32(1024),
				"inkling2_loop.attention.sliding_window_pattern", pattern(24, 6),
				"inkling2_loop.loop.start", uint32(6), "inkling2_loop.loop.end", uint32(18), "inkling2_loop.loop.count", uint32(3)),
			ctx: 131072, seqs: 2, ctk: "q8_0", ctv: "f16", wantGiB: 3442.0 / 1024, toleranceG: 0.02,
		},
		{
			// LFM3: attention in the layers whose head_count_kv is not 0, the others convolutions.
			name: "per-layer kv heads",
			hdr: gguftest.Header("general.architecture", "lfm3", "lfm3.block_count", uint32(4), "lfm3.embedding_length", uint32(2048),
				"lfm3.attention.head_count", uint32(16), "lfm3.attention.head_count_kv", []uint32{0, 0, 4, 4}),
			ctx: 32768, seqs: 1, wantGiB: 2 * 4 * 2 * 128 * 2 * 32768.0 / gib, toleranceG: 0.001,
		},
	} {
		m, err := Read(bytes.NewReader(c.hdr))
		if err != nil {
			t.Fatalf("%s: %v", c.name, err)
		}
		got, ok := m.KVBytes(c.ctx, c.seqs, c.ctk, c.ctv)
		if g := float64(got) / gib; !ok || g < c.wantGiB-c.toleranceG || g > c.wantGiB+c.toleranceG {
			t.Errorf("%s: KVBytes = %.3f GiB (ok %v), want %.3f", c.name, g, ok, c.wantGiB)
		}
	}
}

// Read stops at the tokenizer, so a header read from the first bytes of a download is enough; a file that is not GGUF,
// or a cache type llama.cpp does not have, says so.
func TestReadStopsAtTheTokenizer(t *testing.T) {
	hdr := gguftest.Header("general.architecture", "llama", "llama.block_count", uint32(2), "llama.embedding_length", uint32(256),
		"llama.attention.head_count", uint32(4), "tokenizer.ggml.tokens", []string{strings.Repeat("x", 1000)})
	m, err := Read(bytes.NewReader(hdr[:len(hdr)-900])) // cut inside the vocabulary
	if err != nil || m.Layers != 2 {
		t.Fatalf("Read = %+v, %v", m, err)
	}
	if _, ok := m.KVBytes(1024, 1, "q3_k", ""); ok {
		t.Error("an unknown cache type was counted")
	}
	if _, err := Read(strings.NewReader("PK\x03\x04")); err != ErrNotGGUF {
		t.Errorf("a zip: %v", err)
	}
}

func repeat(v uint32, n int) []uint32 {
	out := make([]uint32, n)
	for i := range out {
		out[i] = v
	}
	return out
}

// pattern is a sliding_window_pattern of n layers where every every-th layer has full attention.
func pattern(n, every int) []bool {
	out := make([]bool, n)
	for i := range out {
		out[i] = (i+1)%every != 0
	}
	return out
}
