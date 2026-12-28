package weights

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"

	"github.com/vestahq/vesta/internal/config"
	"github.com/vestahq/vesta/internal/cookbook"
)

// headerBytes bounds what OpenHeader asks of the hub: a GGUF header with a large vocabulary is a few MiB.
const headerBytes = 32 << 20

// OpenHeader opens file rel of w (a path inside w's files, as a launch names it under w.At) for reading its header:
// the file itself when w is on this Host, else its first headerBytes from the hub.
func OpenHeader(ctx context.Context, h config.Host, w cookbook.Weights, rel string) (io.ReadCloser, error) {
	if !filepath.IsLocal(rel) {
		return nil, fmt.Errorf("weights file %q leaves the weights directory", rel)
	}
	if dir, err := Dir(h, w); err == nil {
		return os.Open(filepath.Join(dir, rel))
	}
	if err := check(w); err != nil {
		return nil, err
	}
	resp, err := get(ctx, resolveURL(w.Repo, w.Revision, filepath.ToSlash(rel)), http.Header{"Range": {fmt.Sprintf("bytes=0-%d", headerBytes-1)}})
	if err != nil {
		return nil, err
	}
	if resp.StatusCode != http.StatusOK && resp.StatusCode != http.StatusPartialContent {
		resp.Body.Close()
		return nil, statusError(resp, rel+" of "+key(w))
	}
	return resp.Body, nil
}
