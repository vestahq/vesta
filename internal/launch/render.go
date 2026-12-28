// Package launch turns a recipe into a runnable executor.Spec.
package launch

import (
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"github.com/vestahq/vesta/internal/atomicfile"
	"github.com/vestahq/vesta/internal/config"
	"github.com/vestahq/vesta/internal/cookbook"
	"github.com/vestahq/vesta/internal/executor"
	"github.com/vestahq/vesta/internal/install/mark"
	"github.com/vestahq/vesta/internal/weights"
)

// Render turns a recipe into a runnable Spec and the base URL its engine answers at, with no trailing slash.
//
//	host launch:      Dir = StateDir()/run/<launch id>, with a symlink per weights entry at <Dir>/<w.At> -> weights.Dir;
//	                  Argv = Command (a relative Command[0] is joined to Dir, an archive launch's to the directory its
//	                  archive is unpacked in); Env = launch Env; url = http://127.0.0.1:<Port>;
//	                  for "file://" installs the file's sha256 must equal the #sha256 fragment, else an error that says the
//	                  engine binary changed since the launch was pinned.
//	container launch: Container = "vesta-" + recipe.Short() with every char outside [a-z0-9_.-] replaced by "-";
//	                  Argv = docker run --rm --name <Container> --label vesta.deployment=<Short()> [--gpus all]
//	                         [--shm-size <Shm>] -p 127.0.0.1:<hostPort>:<Port>
//	                         -v <weights dir>:<w.At>:ro ... [-v <config file>:<Config.At>:ro] [-v <cache dir>:<Cache>]
//	                         [-e K=V ...] [--entrypoint <Entrypoint>] <image ref> <Args...>,
//	                         image ref = Image with any ":tag" removed before "@sha256:";
//	                  config file = StateDir()/run/<Container>/<base of Config.At>, rewritten with Config.Text at every start;
//	                  cache dir = StateDir()/cache/<launch id>, created when missing and kept across starts;
//	                  url = http://127.0.0.1:<hostPort>;
//	                  hostPort = h.HostPort(): host.json's container_port, 18200 when unset.
//	                  --gpus all is left out when the recipe's card is a CPU (backend cpu): it has no GPU to give.
//	Name = recipe.Short().
//
// A launch with an api_key (see cookbook.APIKey) gets a new random key at every Render: Spec.APIKey is it, and the
// engine is told to require it as the launch says. ${key_file} in the api_key args is a 0600 file in the run
// directory (host launch) or in StateDir()/run/<Container> mounted read-only at api_key.file_at (container launch);
// api_key env names are variables of Spec.Env (host launch) or of a 0600 env file given to docker run --env-file.
func Render(h config.Host, c *cookbook.Catalog, r cookbook.Recipe) (spec executor.Spec, url string, err error) {
	l, err := c.Launch(r)
	if err != nil {
		return executor.Spec{}, "", fmt.Errorf("%s: %w", r.ID, err)
	}
	if err := l.APIKey.Check(l.Kind); err != nil {
		return executor.Spec{}, "", fmt.Errorf("%s: %w", l.ID, err)
	}
	port := h.HostPort()
	if l.Kind == "host" {
		if l.Config != nil {
			return executor.Spec{}, "", fmt.Errorf("%s: launch %s writes a config file, which a host launch does not take", r.ID, l.ID)
		}
		spec, err = renderHost(h, l, r)
		port = l.Port
	} else {
		spec, err = renderContainer(h, l, r, c.Cards[r.Card].CPU())
	}
	if err != nil {
		return executor.Spec{}, "", err
	}
	return spec, fmt.Sprintf("http://127.0.0.1:%d", port), nil
}

func renderHost(h config.Host, l cookbook.Launch, r cookbook.Recipe) (executor.Spec, error) {
	if len(l.Command) == 0 {
		return executor.Spec{}, fmt.Errorf("%s: host launch has no command", l.ID)
	}
	if err := verifyInstall(l.Install); err != nil {
		return executor.Spec{}, fmt.Errorf("%s: %w", l.ID, err)
	}
	if err := weights.CheckAt(l); err != nil {
		return executor.Spec{}, err
	}
	nixOut, err := nixPath(l)
	if err != nil {
		return executor.Spec{}, err
	}
	dir := mark.RunDir(l.ID)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return executor.Spec{}, err
	}
	if err := weights.Link(h, l, dir); err != nil {
		return executor.Spec{}, err
	}
	engineDir, err := engineDirOf(l)
	if err != nil {
		return executor.Spec{}, err
	}
	expand := func(a string) string {
		if nixOut != "" {
			a = strings.ReplaceAll(a, "${nix}", nixOut)
		}
		if engineDir != "" {
			a = strings.ReplaceAll(a, "${engine}", engineDir)
		}
		return a
	}
	argv := append([]string(nil), l.Command...)
	for i, a := range argv {
		argv[i] = expand(a)
	}
	// A bare Command[0] is resolved under Dir, not PATH, by design; an archive launch's under the directory its archive
	// is unpacked in, as the Registry's Metal launches name it ("llama-b11182/llama-server").
	if !filepath.IsAbs(argv[0]) {
		base := dir
		if l.Archive != nil {
			base = engineDir
		}
		argv[0] = filepath.Join(base, argv[0])
	}
	env := make(map[string]string, len(l.Env))
	for k, v := range l.Env {
		env[k] = expand(v)
	}
	spec := executor.Spec{
		Name: r.Short(),
		Argv: argv,
		Dir:  dir,
		Env:  envList(env),
	}
	if l.Ready != nil {
		spec.Ready = &executor.Ready{Health: l.Ready.Health, Model: l.Ready.Model, Warm: l.Ready.Warm}
	}
	if l.APIKey != nil {
		if spec.APIKey, err = newKey(); err != nil {
			return executor.Spec{}, err
		}
		file := filepath.Join(dir, keyFile)
		if l.APIKey.UsesFile() {
			if err := atomicfile.Write(file, []byte(spec.APIKey+"\n"), 0o600); err != nil {
				return executor.Spec{}, fmt.Errorf("%s: write key file: %w", l.ID, err)
			}
		}
		spec.Argv = append(spec.Argv, keyArgs(l.APIKey, file)...)
		for _, name := range l.APIKey.Env {
			if _, set := l.Env[name]; set {
				return executor.Spec{}, fmt.Errorf("%s: api_key env %s is also set in env", l.ID, name)
			}
			spec.Env = append(spec.Env, name+"="+spec.APIKey)
		}
	}
	return spec, nil
}

// keyFile and keyEnvFile are the names, in a run directory, of the files that hold an engine's key.
const (
	keyFile    = "api.key"
	keyEnvFile = "api.env"
)

// newKey returns a random key: 256 bits as hex, which is safe in a header, a file line and an env file.
func newKey() (string, error) {
	b := make([]byte, 32)
	if _, err := rand.Read(b); err != nil {
		return "", fmt.Errorf("make an engine key: %w", err)
	}
	return hex.EncodeToString(b), nil
}

// keyArgs is a's args with ${key_file} replaced by file.
func keyArgs(a *cookbook.APIKey, file string) []string {
	out := make([]string, len(a.Args))
	for i, arg := range a.Args {
		out[i] = strings.ReplaceAll(arg, cookbook.KeyFilePlaceholder, file)
	}
	return out
}

// nixPath is the store path of a Nix launch's engine, or "" for a launch that is not one. Whether vesta install built
// it, and it is still in the store, is the Host's Fit, which a start asks first.
func nixPath(l cookbook.Launch) (string, error) {
	if l.Nix == nil {
		return "", nil
	}
	out, ok := l.NixOut()
	if !ok {
		return "", fmt.Errorf("%s: install %q pins no Nix store path", l.ID, l.Install)
	}
	return out, nil
}

// engineDirOf is the directory an archive launch's engine is unpacked in, or a Python launch's environment is built
// in, or "" for a launch that is neither. Whether vesta install made it is the Host's Fit, which a start asks first.
func engineDirOf(l cookbook.Launch) (string, error) {
	switch {
	case l.Archive != nil:
		_, sha, ok := l.ArchivePin()
		if !ok {
			return "", fmt.Errorf("%s: install %q pins no archive", l.ID, l.Install)
		}
		return mark.EngineDir(l.ID, sha), nil
	case l.Python != nil:
		sha, ok := l.PythonLock()
		if !ok {
			return "", fmt.Errorf("%s: python has no valid lock", l.ID)
		}
		return mark.EngineDir(l.ID, sha), nil
	}
	return "", nil
}

func renderContainer(h config.Host, l cookbook.Launch, r cookbook.Recipe, cpu bool) (executor.Spec, error) {
	if len(l.Entrypoint) > 1 {
		return executor.Spec{}, fmt.Errorf("%s: entrypoint has %d elements; a container launch takes one", l.ID, len(l.Entrypoint))
	}
	name := containerName(r.Short())
	argv := []string{"docker", "run", "--rm", "--name", name, "--label", executor.ContainerLabel + "=" + r.Short()}
	if !cpu {
		argv = append(argv, "--gpus", "all")
	}
	if l.Shm != "" {
		argv = append(argv, "--shm-size", l.Shm)
	}
	argv = append(argv, "-p", fmt.Sprintf("127.0.0.1:%d:%d", h.HostPort(), l.Port))
	for _, w := range l.Weights {
		dir, err := weights.Dir(h, w)
		if err != nil {
			return executor.Spec{}, err
		}
		argv = append(argv, "-v", dir+":"+w.At+":ro")
	}
	if l.Config != nil {
		file, err := writeConfig(name, *l.Config)
		if err != nil {
			return executor.Spec{}, fmt.Errorf("%s: %w", l.ID, err)
		}
		argv = append(argv, "-v", file+":"+l.Config.At+":ro")
	}
	if l.Cache != "" {
		if !strings.HasPrefix(l.Cache, "/") {
			return executor.Spec{}, fmt.Errorf("%s: cache %q: want an absolute path inside the container", l.ID, l.Cache)
		}
		dir := filepath.Join(config.StateDir(), "cache", l.ID)
		if err := os.MkdirAll(dir, 0o755); err != nil {
			return executor.Spec{}, err
		}
		argv = append(argv, "-v", dir+":"+l.Cache)
	}
	for _, kv := range envList(l.Env) {
		argv = append(argv, "-e", kv)
	}
	var key string
	var keyArgv []string
	if l.APIKey != nil {
		var err error
		if key, argv, keyArgv, err = containerKey(l, name, argv); err != nil {
			return executor.Spec{}, err
		}
	}
	if len(l.Entrypoint) == 1 {
		argv = append(argv, "--entrypoint", l.Entrypoint[0])
	}
	argv = append(argv, l.ImageRef())
	argv = append(argv, l.Args...)
	argv = append(argv, keyArgv...)
	return executor.Spec{
		Name:      r.Short(),
		Argv:      argv,
		Container: name,
		APIKey:    key,
	}, nil
}

// containerKey makes a container launch's key and its files under StateDir()/run/<container>. It returns the key, argv
// with the docker run options that give the files to the container, and the engine arguments that tell it to require the key.
func containerKey(l cookbook.Launch, container string, argv []string) (key string, out, args []string, err error) {
	if key, err = newKey(); err != nil {
		return "", nil, nil, err
	}
	dir := filepath.Join(config.StateDir(), "run", container)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return "", nil, nil, err
	}
	file := filepath.Join(dir, keyFile)
	if l.APIKey.UsesFile() {
		if err := atomicfile.Write(file, []byte(key+"\n"), 0o600); err != nil {
			return "", nil, nil, fmt.Errorf("%s: write key file: %w", l.ID, err)
		}
		argv = append(argv, "-v", file+":"+l.APIKey.FileAt+":ro")
	}
	if len(l.APIKey.Env) > 0 {
		var env strings.Builder
		for _, name := range l.APIKey.Env {
			if _, set := l.Env[name]; set {
				return "", nil, nil, fmt.Errorf("%s: api_key env %s is also set in env", l.ID, name)
			}
			env.WriteString(name + "=" + key + "\n")
		}
		envFile := filepath.Join(dir, keyEnvFile)
		if err := atomicfile.Write(envFile, []byte(env.String()), 0o600); err != nil {
			return "", nil, nil, fmt.Errorf("%s: write key env file: %w", l.ID, err)
		}
		argv = append(argv, "--env-file", envFile)
	}
	return key, argv, keyArgs(l.APIKey, l.APIKey.FileAt), nil
}

// writeConfig writes c.Text to StateDir()/run/<container>/<base of c.At> and returns that path. Only inline Text is
// supported; a File kept next to the profile has nowhere to be read from.
func writeConfig(container string, c cookbook.LaunchConfig) (string, error) {
	if !strings.HasPrefix(c.At, "/") {
		return "", fmt.Errorf("config at %q: want an absolute path inside the container", c.At)
	}
	if c.Text == "" {
		return "", fmt.Errorf("config at %s has no inline text; a file kept next to the profile is not supported", c.At)
	}
	dir := filepath.Join(config.StateDir(), "run", container)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return "", err
	}
	file := filepath.Join(dir, filepath.Base(c.At))
	return file, atomicfile.Write(file, []byte(c.Text), 0o644)
}

// verifyInstall checks a file:// install against its #sha256= fragment. Other install URLs are not checked here.
func verifyInstall(install string) error {
	if !strings.HasPrefix(install, "file://") {
		return nil
	}
	file, frag, ok := strings.Cut(strings.TrimPrefix(install, "file://"), "#")
	want, found := strings.CutPrefix(frag, "sha256=")
	if !ok || !found {
		return fmt.Errorf("install %q needs a #sha256=<hex> fragment", install)
	}
	f, err := os.Open(file)
	if err != nil {
		return err
	}
	defer f.Close()
	hash := sha256.New()
	if _, err := io.Copy(hash, f); err != nil {
		return err
	}
	if got := hex.EncodeToString(hash.Sum(nil)); got != want {
		return fmt.Errorf("%s: engine binary changed since the launch was pinned (sha256 %s, pinned %s)", file, got, want)
	}
	return nil
}

// containerName is "vesta-" + short, with every rune outside [a-z0-9_.-] replaced by "-".
func containerName(short string) string {
	runes := []rune("vesta-" + short)
	for i, c := range runes {
		switch {
		case c >= 'a' && c <= 'z', c >= '0' && c <= '9', c == '_', c == '.', c == '-':
		default:
			runes[i] = '-'
		}
	}
	return string(runes)
}

// envList renders env as sorted "K=V" strings.
func envList(env map[string]string) []string {
	keys := make([]string, 0, len(env))
	for k := range env {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	out := make([]string, 0, len(keys))
	for _, k := range keys {
		out = append(out, k+"="+env[k])
	}
	return out
}
