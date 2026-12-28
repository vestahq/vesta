package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/vestahq/vesta/internal/config"
	"github.com/vestahq/vesta/internal/control"
	"github.com/vestahq/vesta/internal/preflight"
	"github.com/vestahq/vesta/internal/telemetry"
)

func hostCheckFake(t *testing.T, missing string) {
	t.Helper()
	old, oldForeign := hostCheckEnv, foreignVRAM
	foreignVRAM = func() *control.ForeignVRAM { return nil } // no daemon answers: never the real socket
	t.Cleanup(func() { hostCheckEnv, foreignVRAM = old, oldForeign; jsonOut = false })
	hostCheckEnv = func() preflight.Env {
		return preflight.Env{
			LookPath: func(f string) (string, error) {
				if f == missing {
					return "", errors.New("not found")
				}
				return "/usr/bin/" + f, nil
			},
			DialSocket:   func(string) error { return nil },
			NixAvailable: func(context.Context) error { return nil },
			DockerInfo:   func(context.Context) error { return nil },
			StoreFree:    func(config.Host) uint64 { return 500 << 30 },
			Writable:     func(string) error { return nil },
		}
	}
}

// The command reads host.json and the Cookbook itself (no daemon), prints one line per check under the group of what to
// do about it and fails on a blocking finding.
func TestDoctorPrintsTheFindingsGrouped(t *testing.T) {
	cook := fixture(t, `{"l": "basalt"}`)
	hostCheckFake(t, "")
	root := filepath.Dir(cook)
	// A Host that lists the Vesta Registry, so the one warning about it does not show.
	hp := config.DefaultPath()
	hb, _ := os.ReadFile(hp)
	reg := filepath.Join(root, "registry")
	os.WriteFile(hp, bytes.Replace(hb, []byte(`"registry":"`+reg+`"`), []byte(`"registry":[{"name":"vesta","path":"`+reg+`"}]`), 1), 0o644)
	for _, dir := range []string{"registry/cards", "lab"} {
		if err := os.MkdirAll(filepath.Join(root, dir), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(filepath.Join(root, "lab", "lab.py"), nil, 0o644); err != nil {
		t.Fatal(err)
	}
	var out bytes.Buffer
	if err := runDoctor(nil, &out); err != nil {
		t.Fatalf("err = %v, output %q; want a passing Host", err, out.String())
	}
	lines := strings.Split(strings.TrimSpace(out.String()), "\n")
	if lines[0] != "ok" || lines[len(lines)-1] != "0 blocking, 0 to fix, 10 ok" {
		t.Errorf("heading %q and summary %q; want ok and 10 ok", lines[0], lines[len(lines)-1])
	}
	oks := 0
	for _, l := range lines[1 : len(lines)-1] {
		switch {
		case strings.HasPrefix(l, "  ok    "):
			oks++
		case !strings.HasPrefix(l, "        "): // a wrapped line of the one above
			t.Errorf("line %q; want an ok line", l)
		}
	}
	if oks != 10 {
		t.Errorf("%d ok lines in %q; want cards, registry, lab, berth x2, docker, nix, images, store and adopted", oks, out.String())
	}

	hostCheckFake(t, "docker")
	out.Reset()
	err := runDoctor(nil, &out)
	if err == nil || errors.Is(err, errUsage) || err.Error() != "doctor: 1 blocking" {
		t.Fatalf("err = %v; want %q, not a usage error", err, "doctor: 1 blocking")
	}
	got := out.String()
	if !strings.HasPrefix(got, "blocking\n  fail  docker: ") || !strings.Contains(got, "\n        fix: install Docker") ||
		!strings.Contains(got, "\nok\n") || !strings.HasSuffix(got, "1 blocking, 0 to fix, 9 ok\n") {
		t.Errorf("output:\n%s\nwant the docker failure first with its fix under it, then the ok group", got)
	}
}

// Warnings are a group of their own between what blocks and what passed, and do not fail the command.
func TestDoctorGroupsWarningsApart(t *testing.T) {
	var out bytes.Buffer
	printDoctor(&out, []preflight.Finding{
		{Level: preflight.OK, Check: "card", Message: "fine"},
		{Level: preflight.Warn, Check: "PATH", Message: "~/.local/bin is not on PATH", Fix: "export PATH"},
		{Level: preflight.Error, Check: "docker", Message: "toolkit missing", Fix: "install it"},
	})
	want := "blocking\n  fail  docker: toolkit missing\n        fix: install it\n" +
		"good to fix\n  warn  PATH: ~/.local/bin is not on PATH\n        fix: export PATH\n" +
		"ok\n  ok    card: fine\n1 blocking, 1 to fix, 1 ok\n"
	if out.String() != want {
		t.Errorf("output:\n%s\nwant:\n%s", out.String(), want)
	}
}

// host check is doctor under its older name: the same output, the same flags.
func TestHostCheckIsDoctor(t *testing.T) {
	fixture(t, `{"l": "basalt"}`)
	hostCheckFake(t, "")
	var a, b, errb bytes.Buffer
	errA := run([]string{"doctor"}, &a, &errb)
	errB := run([]string{"host", "check"}, &b, &errb)
	if a.String() != b.String() || fmt.Sprint(errA) != fmt.Sprint(errB) {
		t.Errorf("doctor:\n%s%v\nhost check:\n%s%v", a.String(), errA, b.String(), errB)
	}
	if err := run([]string{"host", "check", "--deep"}, &b, &errb); err != nil && errors.Is(err, errUsage) {
		t.Errorf("host check --deep: %v; want the flag accepted", err)
	}
	if err := run([]string{"doctor", "extra"}, &b, &errb); !errors.Is(err, errUsage) {
		t.Errorf("doctor extra: %v; want a usage error", err)
	}
}

func TestHostCheckJSON(t *testing.T) {
	fixture(t, `{"l": "basalt"}`) // its Registry has no cards/
	hostCheckFake(t, "")
	var out, errb bytes.Buffer
	err := run([]string{"doctor", "--json"}, &out, &errb)
	if err == nil || errors.Is(err, errUsage) {
		t.Fatalf("err = %v; want a failure for the Registry", err)
	}
	var rep struct {
		OK       bool                `json:"ok"`
		Blocking []preflight.Finding `json:"blocking"`
		ToFix    []preflight.Finding `json:"to_fix"`
		Passed   []preflight.Finding `json:"passed"`
	}
	if err := json.Unmarshal(out.Bytes(), &rep); err != nil || rep.OK || len(rep.Blocking) == 0 || rep.ToFix == nil || len(rep.Passed) == 0 {
		t.Fatalf("output %q: %+v, %v; want ok false and the findings in their groups", out.String(), rep, err)
	}
	var found bool
	for _, c := range rep.Blocking {
		if c.Check == "registry" && c.Level == preflight.Error && c.Fix != "" {
			found = true
		}
	}
	if !found {
		t.Errorf("blocking %+v; want the registry error with a fix", rep.Blocking)
	}
	for _, c := range append(rep.ToFix, rep.Passed...) {
		if c.Level == preflight.Error {
			t.Errorf("finding %+v is an error outside blocking", c)
		}
	}
}

func TestHostCheckBadHostJSONIsOneError(t *testing.T) {
	root := t.TempDir()
	t.Setenv("XDG_CONFIG_HOME", root)
	hostCheckFake(t, "")
	var out bytes.Buffer
	if err := runDoctor(nil, &out); err == nil {
		t.Fatal("missing host.json: want an error")
	}
	// A long temp path wraps the lines, so the fix is read as words.
	got := out.String()
	if !strings.HasPrefix(got, "blocking\n  fail  host.json: ") || !strings.Contains(strings.Join(strings.Fields(got), " "), "fix: create or fix ") {
		t.Errorf("output %q; want the host.json failure first, with its fix", got)
	}
}

// A Host whose nvidia-smi cannot start NVML fails host check with the loaded module's version and the libraries'.
func TestHostCheckReportsTheDriverLibraryMismatch(t *testing.T) {
	cook := fixture(t, `{"l": "basalt"}`)
	hostCheckFake(t, "")
	root := filepath.Dir(cook)
	for _, dir := range []string{"registry/cards", "lab"} {
		if err := os.MkdirAll(filepath.Join(root, dir), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(filepath.Join(root, "lab", "lab.py"), nil, 0o644); err != nil {
		t.Fatal(err)
	}
	base := hostCheckEnv
	hostCheckEnv = func() preflight.Env {
		env := base()
		env.NvidiaSMI = func(context.Context) (string, error) {
			return "Failed to initialize NVML: Driver/library version mismatch\nNVML library version: 620.85\n", errors.New("exit status 18")
		}
		env.ProcVersion = func() string {
			return "NVRM version: NVIDIA UNIX x86_64 Kernel Module  620.70  Tue Dec  2 18:44:03 UTC 2026\n"
		}
		return env
	}
	var out bytes.Buffer
	err := runDoctor(nil, &out)
	if err == nil || err.Error() != "doctor: 1 blocking" {
		t.Fatalf("err = %v; want one error", err)
	}
	want := "  fail  nvidia driver: nvidia-smi cannot use the driver: the driver and its libraries are two versions " +
		"(kernel module 620.70, libraries 620.85)\n        fix: reboot, or reload the nvidia module"
	// The line is longer than a terminal, so it wraps: compare the words.
	if !strings.Contains(strings.Join(strings.Fields(out.String()), " "), strings.Join(strings.Fields(want), " ")) {
		t.Fatalf("output:\n%s\nwant the line %q", out.String(), want)
	}
}

// Card memory that processes outside Vesta hold, and that keeps growing, is a warning that names the holders.
func TestDoctorWarnsAboutForeignCardMemory(t *testing.T) {
	fixture(t, `{"l": "basalt"}`)
	hostCheckFake(t, "")
	foreignVRAM = func() *control.ForeignVRAM {
		return &control.ForeignVRAM{Held: 16 << 30, Grew: 10 << 30, Window: "24h", Holders: []telemetry.Holder{{PID: 1, Name: "gnome-shell", Bytes: 16 << 30}}}
	}
	var out bytes.Buffer
	_ = runDoctor(nil, &out)
	got := strings.Join(strings.Fields(out.String()), " ")
	for _, want := range []string{"warn card memory: processes outside Vesta hold 16.0 GiB of card memory, 10.0 GiB more than 24h ago; the largest: gnome-shell 16.0 GiB"} {
		if !strings.Contains(got, want) {
			t.Errorf("output %q lacks %q", got, want)
		}
	}
}
