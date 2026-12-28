package exam

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"os"
	"path/filepath"

	"github.com/vestahq/vesta/internal/config"
)

// source is a repository on this Host that holds r's commit: r.Path when it is here and holds it, else this Host's clone
// of r.URL under the data directory's exam-repos/cache, fetched once (the commit, else every branch) and kept, so an
// Exam built on one Host runs on another and survives the repo moving.
func source(ctx context.Context, r Repo, commit string) (string, error) {
	if r.Path != "" && hasCommit(ctx, r.Path, commit) {
		return r.Path, nil
	}
	if r.URL == "" {
		return "", fmt.Errorf("repo %s: %s does not hold commit %.12s and the Exercise names no url to fetch it from",
			r.Name, r.Path, commit)
	}
	sum := sha256.Sum256([]byte(r.URL))
	dir := filepath.Join(config.DataDir(), "exam-repos", "cache", r.Name+"-"+hex.EncodeToString(sum[:])[:12]+".git")
	if hasCommit(ctx, dir, commit) {
		return dir, nil
	}
	if _, err := os.Stat(dir); err != nil {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			return "", err
		}
		if _, err := runGit(ctx, dir, "init", "-q", "--bare"); err != nil {
			return "", err
		}
	}
	// By its id under a ref of its own, so no gc drops it; a server that refuses a want by id gets a fetch of every branch.
	if _, err := runGit(ctx, dir, "fetch", "-q", "--no-tags", r.URL, commit+":refs/exam/"+commit); err != nil {
		if _, err := runGit(ctx, dir, "fetch", "-q", "--no-tags", r.URL, "+refs/heads/*:refs/heads/*"); err != nil {
			return "", fmt.Errorf("repo %s: fetch %s: %w", r.Name, r.URL, err)
		}
	}
	if !hasCommit(ctx, dir, commit) {
		return "", fmt.Errorf("repo %s: %s does not hold commit %.12s (was the history rewritten?)", r.Name, r.URL, commit)
	}
	return dir, nil
}

// hasCommit reports whether the repository at dir holds commit.
func hasCommit(ctx context.Context, dir, commit string) bool {
	if _, err := os.Stat(dir); err != nil {
		return false
	}
	_, err := runGit(ctx, dir, "cat-file", "-e", commit+"^{commit}")
	return err == nil
}
