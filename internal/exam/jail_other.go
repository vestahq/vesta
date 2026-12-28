//go:build !linux

package exam

import (
	"context"
	"os/exec"
)

// jailReady is nil: outside Linux an Attempt runs without a jail.
func jailReady() error { return nil }

// command is name with args run in dir with env as its whole environment; ctx kills it. There is no jail outside Linux
// yet: on a Mac the Attempt's processes can read whatever the owner can (ADR 0024).
func (j jail) command(ctx context.Context, dir string, env []string, name string, args ...string) (*exec.Cmd, error) {
	cmd := exec.CommandContext(ctx, name, args...)
	cmd.Dir, cmd.Env = dir, env
	return cmd, nil
}
