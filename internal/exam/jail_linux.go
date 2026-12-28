package exam

import (
	"context"
	"errors"
	"fmt"
	"os/exec"
	"slices"
	"strings"
	"sync"
)

// ErrNoJail is the refusal to run an Attempt or a check that this Host cannot jail.
var ErrNoJail = errors.New("cannot isolate the Attempt")

// checkJail says whether bubblewrap runs here, once per process: an Attempt is never run outside a jail.
var checkJail = sync.OnceValue(func() error {
	bwrap, err := exec.LookPath("bwrap")
	if err != nil {
		return fmt.Errorf("%w: an Exam runs its Attempts and checks in a bubblewrap sandbox, so a candidate cannot read the "+
			"fix in your files, and bwrap is not on PATH\nnext: install bubblewrap (apt install bubblewrap, dnf install "+
			"bubblewrap, pacman -S bubblewrap)", ErrNoJail)
	}
	out, err := exec.Command(bwrap, "--ro-bind", "/", "/", "--dev", "/dev", "--proc", "/proc", "--unshare-pid", "true").CombinedOutput()
	if err != nil {
		msg := strings.TrimSpace(string(out))
		if msg == "" {
			msg = err.Error()
		}
		hint := "next: see https://getvesta.app/docs/guides/exams/#isolation"
		if strings.Contains(msg, "uid map") || strings.Contains(msg, "Permission denied") || strings.Contains(msg, "Operation not permitted") {
			hint = "this Host does not let bwrap make a user namespace (on Ubuntu 23.10 and later, AppArmor restricts them)\n" + hint
		}
		return fmt.Errorf("%w: bwrap fails here: %s\n%s", ErrNoJail, msg, hint)
	}
	return nil
})

// jailReady is nil when this Host can jail an Attempt, else why not and what to do.
func jailReady() error { return checkJail() }

// command is name with args run in the jail, in dir, with env as its whole environment; ctx kills it.
func (j jail) command(ctx context.Context, dir string, env []string, name string, args ...string) (*exec.Cmd, error) {
	if err := checkJail(); err != nil {
		return nil, err
	}
	a := []string{"--die-with-parent", "--unshare-pid", "--unshare-ipc", "--ro-bind", "/", "/", "--dev", "/dev", "--proc", "/proc"}
	for _, h := range j.hide {
		a = append(a, "--tmpfs", h)
	}
	// Outer mounts before the ones inside them, whichever list they come from.
	type bind struct {
		path string
		rw   bool
	}
	var binds []bind
	for _, p := range j.ro {
		binds = append(binds, bind{p, false})
	}
	for _, p := range j.rw {
		binds = append(binds, bind{p, true})
	}
	slices.SortFunc(binds, func(x, y bind) int { return strings.Compare(x.path, y.path) })
	for _, b := range binds {
		flag := "--ro-bind"
		if b.rw {
			flag = "--bind"
		}
		a = append(a, flag, b.path, b.path)
	}
	a = append(a, "--chdir", dir, "--", name)
	cmd := exec.CommandContext(ctx, "bwrap", append(a, args...)...)
	cmd.Dir, cmd.Env = dir, env
	return cmd, nil
}
