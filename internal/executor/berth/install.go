package berth

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"

	"github.com/vestahq/vesta/internal/atomicfile"
	"github.com/vestahq/vesta/internal/usersession"
)

// ReleaseVersion is the Berth version vesta pins. releaseSHA256 is the digest of each of its Linux binaries, from that
// release's SHA256SUMS; the install refuses any other bytes.
const ReleaseVersion = "v0.6.1"

var releaseSHA256 = map[string]string{
	"amd64": "f2c68deaccc9e198c66de2e6c67b1063641661e463c9197de9a62f779b1c8f4d",
	"arm64": "c3ad7e45076ce3fec37c1aabdc7902ed8b692fa828e96a964feeda8a251c22c1",
}

// release is the URL and digest of the pinned Berth binary for the architecture arch (GOARCH); ok is false when that
// release has none.
func release(arch string) (url, sha string, ok bool) {
	sha, ok = releaseSHA256[arch]
	return "https://github.com/T-Crypt/berth/releases/download/" + ReleaseVersion + "/berth-linux-" + arch, sha, ok
}

// maxRelease bounds the download; the release binary is a few tens of MiB.
const maxRelease = 256 << 20

// defaultConfig is written only when berth.toml does not exist yet. A berth.toml with only comments is valid: a
// missing or empty file means Berth's built-in defaults.
const defaultConfig = `# berth.toml written by vesta. Berth runs on its built-in defaults; add settings here only
# when vesta needs them. Check with: berth config check --strict
`

// Runner runs one command and sends its output to out. The Berth binary and systemctl both go through it.
type Runner func(ctx context.Context, out io.Writer, name string, args ...string) error

// InstallOptions configures Install. Out receives the output of the commands and must not be nil.
type InstallOptions struct {
	Bin        string // where the berth binary goes (host.json berth.bin)
	ConfigPath string // berth.toml; written when missing
	URL        string // "" = the pinned release's binary for this architecture
	SHA256     string // "" = its digest
	Service    bool   // ConfigPath must be ServiceConfigPath: the unit runs `berth daemon` without --config
	Run        Runner // nil = run the command
	// Session says why there is no systemd user session, to explain a failed `berth service install`; nil asks this
	// machine.
	Session func(ctx context.Context) usersession.Problem
	Out     io.Writer
}

// Install downloads the pinned Berth release, verifies it, writes it to o.Bin, writes berth.toml when missing,
// validates the config, and creates the systemd user directory and installs and starts the user service with `berth service install`. Re-running with the
// pinned binary already in place leaves it alone and downloads nothing; replacing a different binary restarts berthd
// so it runs the new one.
func Install(ctx context.Context, o InstallOptions) error {
	url, want := o.URL, o.SHA256
	if url == "" || want == "" {
		u, sum, ok := release(runtime.GOARCH)
		if !ok {
			return fmt.Errorf("berth %s has no linux/%s binary", ReleaseVersion, runtime.GOARCH)
		}
		if url == "" {
			url = u
		}
		if want == "" {
			want = sum
		}
	}
	run := o.Run
	if run == nil {
		run = execRun
	}
	bin, err := filepath.Abs(o.Bin)
	if err != nil {
		return err
	}
	if o.Service {
		svc, err := ServiceConfigPath()
		if err != nil {
			return err
		}
		if cfg, err := filepath.Abs(o.ConfigPath); err != nil {
			return err
		} else if cfg != svc {
			return fmt.Errorf("berth.toml %s is not the file berthd reads (%s): the service runs without --config", cfg, svc)
		}
	}
	existing, exists, err := fileSHA256(bin)
	if err != nil {
		return err
	}
	replaced := false
	switch {
	case exists && existing == want:
		// The pinned binary is already in place: no download, so a re-run works offline.
		fmt.Fprintf(o.Out, "berth %s already installed at %s\n", ReleaseVersion, bin)
	default:
		data, err := fetch(ctx, url)
		if err != nil {
			return err
		}
		sum := sha256.Sum256(data)
		if got := hex.EncodeToString(sum[:]); got != want {
			return fmt.Errorf("berth download sha256 %s, want %s: refusing to install", got, want)
		}
		if err := writeExecutable(bin, data); err != nil {
			return err
		}
		replaced = exists
	}
	if err := writeConfigIfMissing(o.ConfigPath); err != nil {
		return err
	}
	if err := run(ctx, o.Out, bin, "config", "check", "--config", o.ConfigPath, "--strict"); err != nil {
		return err
	}
	if o.Service {
		// `berth service install` writes the unit here and fails when the directory is missing (a fresh Host).
		cfgDir, err := os.UserConfigDir()
		if err != nil {
			return err
		}
		if err := os.MkdirAll(filepath.Join(cfgDir, "systemd", "user"), 0o755); err != nil {
			return err
		}
	}
	if err := run(ctx, o.Out, bin, "service", "install"); err != nil {
		return explainService(ctx, o, err)
	}
	if o.Service && runtime.GOOS != "darwin" {
		if err := restartAlways(ctx, o); err != nil {
			return err
		}
	}
	if replaced {
		if err := run(ctx, o.Out, "systemctl", "--user", "restart", "berthd"); err != nil {
			return fmt.Errorf("restart berthd after upgrade: %w", err)
		}
		fmt.Fprintf(o.Out, "restarted berthd so the running daemon uses the new %s binary\n", ReleaseVersion)
	}
	fmt.Fprintf(o.Out, "berth installed at %s; host.json berth.bin must name it\n", bin)
	return nil
}

// explainService adds to a failed `berth service install` why systemctl --user cannot work here, when that is the
// reason: Berth's own message for it is an empty "systemctl --user daemon-reload failed:".
func explainService(ctx context.Context, o InstallOptions, err error) error {
	session := o.Session
	if session == nil {
		session = usersession.Real().Check
	}
	p := session(ctx)
	if p == (usersession.Problem{}) {
		return err
	}
	return fmt.Errorf("%w\nsystemctl --user cannot run here: %s\nfix: %s\nberth is installed at %s; run vesta berth install again once there is a user session (vesta doctor checks it)",
		err, p.Reason, p.Fix, o.Bin)
}

// ServiceConfigPath is the berth.toml the user service reads. The unit runs `berth daemon` with no --config and no
// BERTH_CONFIG, so the daemon reads <user config dir>/berth/berth.toml (berth/internal/cli/daemon.go:52).
func ServiceConfigPath() (string, error) {
	dir, err := os.UserConfigDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(dir, "berth", "berth.toml"), nil
}

// fetch GETs url and returns the body; any status other than 200 is an error, and so is a body over maxRelease.
func fetch(ctx context.Context, url string) ([]byte, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return nil, err
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("GET %s: %s", url, resp.Status)
	}
	data, err := io.ReadAll(io.LimitReader(resp.Body, maxRelease+1))
	if err != nil {
		return nil, err
	}
	if len(data) > maxRelease {
		return nil, fmt.Errorf("GET %s: body exceeds %d bytes", url, maxRelease)
	}
	return data, nil
}

// fileSHA256 returns the hex SHA-256 of the file at path; exists is false when there is no such file.
func fileSHA256(path string) (sum string, exists bool, err error) {
	f, err := os.Open(path)
	if errors.Is(err, fs.ErrNotExist) {
		return "", false, nil
	}
	if err != nil {
		return "", false, err
	}
	defer f.Close()
	h := sha256.New()
	if _, err := io.Copy(h, f); err != nil {
		return "", false, err
	}
	return hex.EncodeToString(h.Sum(nil)), true, nil
}

// writeExecutable writes data to path atomically, mode 0755, through a temp file in the same directory.
func writeExecutable(path string, data []byte) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	return atomicfile.Write(path, data, 0o755)
}

// writeConfigIfMissing creates berth.toml with defaultConfig when the file does not exist. An existing file is kept.
func writeConfigIfMissing(path string) error {
	if _, err := os.Stat(path); err == nil {
		return nil
	} else if !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	return atomicfile.Write(path, []byte(defaultConfig), 0o644)
}

// execRun is the Runner for real commands. A failure names the command.
func execRun(ctx context.Context, out io.Writer, name string, args ...string) error {
	cmd := exec.CommandContext(ctx, name, args...)
	cmd.Stdout = out
	cmd.Stderr = out
	if err := cmd.Run(); err != nil {
		return fmt.Errorf("%s %s: %w", name, strings.Join(args, " "), err)
	}
	return nil
}

// restartDropIn makes systemd bring berthd back whatever way it ended: the unit `berth service install` writes has
// Restart=on-failure, so a berthd that exits cleanly (a SIGTERM from a script) stays down and every start fails.
const restartDropIn = "[Service]\nRestart=always\nRestartSec=2\n"

// restartAlways writes the drop-in that sets Restart=always on berthd.service and reloads systemd to apply it.
func restartAlways(ctx context.Context, o InstallOptions) error {
	cfgDir, err := os.UserConfigDir()
	if err != nil {
		return err
	}
	dir := filepath.Join(cfgDir, "systemd", "user", "berthd.service.d")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	if err := os.WriteFile(filepath.Join(dir, "vesta.conf"), []byte(restartDropIn), 0o644); err != nil {
		return err
	}
	run := o.Run
	if run == nil {
		run = execRun
	}
	if err := run(ctx, o.Out, "systemctl", "--user", "daemon-reload"); err != nil {
		return fmt.Errorf("reload systemd after the berthd restart policy: %w", err)
	}
	return nil
}
