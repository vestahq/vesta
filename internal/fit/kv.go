package fit

import (
	"context"
	"io"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/vestahq/vesta/internal/config"
	"github.com/vestahq/vesta/internal/cookbook"
	"github.com/vestahq/vesta/internal/gguf"
	"github.com/vestahq/vesta/internal/weights"
)

// KV is the KV cache a launch allocates: Bytes for a context of Tokens.
type KV struct {
	Bytes  uint64
	Tokens uint64
}

// KVCache sizes l's KV cache from the header of the GGUF model its command loads (-m or --model, a path under one of
// its weights' at): the context its command gives (-c or --ctx-size), else the launch's ctx for each of its seqs,
// else the context the model was trained for, with the cache types it names (-ctk and -ctv, f16 when it names none).
// The header is read from the store when the weights are on this Host, else from the hub. ok is false for a launch
// that loads no GGUF model, or whose header cannot be read.
func KVCache(ctx context.Context, h config.Host, l cookbook.Launch) (KV, bool) {
	return kvCache(l, func(w cookbook.Weights, rel string) (io.ReadCloser, error) { return weights.OpenHeader(ctx, h, w, rel) })
}

// localKV is KVCache from the weights on this Host only: it never asks the hub.
func localKV(h config.Host, l cookbook.Launch) (KV, bool) {
	return kvCache(l, func(w cookbook.Weights, rel string) (io.ReadCloser, error) {
		dir, err := weights.Dir(h, w)
		if err != nil {
			return nil, err
		}
		return os.Open(filepath.Join(dir, rel))
	})
}

func kvCache(l cookbook.Launch, open func(w cookbook.Weights, rel string) (io.ReadCloser, error)) (KV, bool) {
	argv := l.Command
	if l.Kind != "host" {
		argv = l.Args
	}
	flags := llamaFlags(argv)
	model := flags["model"]
	if !strings.HasSuffix(strings.ToLower(model), ".gguf") {
		return KV{}, false
	}
	var w cookbook.Weights
	var rel string
	for _, x := range l.Weights {
		if r, err := filepath.Rel(filepath.Clean(x.At), filepath.Clean(model)); err == nil && filepath.IsLocal(r) {
			w, rel = x, r
			break
		}
	}
	if rel == "" {
		return KV{}, false
	}
	f, err := open(w, rel)
	if err != nil {
		return KV{}, false
	}
	meta, err := gguf.Read(f)
	f.Close()
	if err != nil {
		return KV{}, false
	}
	seqs := uint64(max(l.Seqs, 1))
	if n, err := strconv.ParseUint(flags["parallel"], 10, 64); err == nil && n > 0 {
		seqs = n
	}
	tokens := uint64(max(l.Ctx, 0)) * seqs
	if n, err := strconv.ParseUint(flags["ctx"], 10, 64); err == nil && n > 0 {
		tokens = n
	}
	if tokens == 0 {
		tokens = meta.ContextLen
	}
	b, ok := meta.KVBytes(tokens, seqs, flags["ctk"], flags["ctv"])
	if !ok {
		return KV{}, false
	}
	return KV{Bytes: b, Tokens: tokens}, true
}

// llamaNames are llama-server's flags KVCache reads, by every name they go by.
var llamaNames = map[string]string{
	"-m": "model", "--model": "model",
	"-c": "ctx", "--ctx-size": "ctx",
	"-np": "parallel", "--parallel": "parallel",
	"-ctk": "ctk", "--cache-type-k": "ctk",
	"-ctv": "ctv", "--cache-type-v": "ctv",
}

// llamaFlags reads llamaNames out of argv, "-c 4096" or "--ctx-size=4096"; the last one given wins, as in llama-server.
func llamaFlags(argv []string) map[string]string {
	out := map[string]string{}
	for i := 0; i < len(argv); i++ {
		a := argv[i]
		if name, value, ok := strings.Cut(a, "="); ok && strings.HasPrefix(a, "-") {
			if key, known := llamaNames[name]; known {
				out[key] = value
			}
			continue
		}
		if key, known := llamaNames[a]; known && i+1 < len(argv) {
			out[key] = argv[i+1]
			i++
		}
	}
	return out
}

// tokensText is a context in tokens the way recipes name it: "200K" for 204,800, the number itself when it is not a
// whole number of K.
func tokensText(n uint64) string {
	if n >= 1024 && n%1024 == 0 {
		return strconv.FormatUint(n/1024, 10) + "K"
	}
	return strconv.FormatUint(n, 10)
}
