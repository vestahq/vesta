package main

import (
	"context"
	"flag"
	"fmt"
	"io"
	"log/slog"
	"net/http"

	"github.com/vestahq/vesta/internal/config"
	"github.com/vestahq/vesta/internal/control"
	"github.com/vestahq/vesta/internal/preflight"
)

func init() {
	commands["doctor"] = command{usage: "doctor [--deep]", json: true, run: runDoctor,
		flags: func(string) *flag.FlagSet { fs, _ := doctorFlags(); return fs }}
}

// doctorFlags defines the flags of doctor and of host check, its alias.
func doctorFlags() (fs *flag.FlagSet, deep *bool) {
	fs = newFlagSet("doctor")
	deep = fs.Bool("deep", false, "run a tiny container with --gpus all to prove docker, the NVIDIA toolkit and the driver work together (pulls an image the first time)")
	return fs, deep
}

// hostCheckEnv is the machine the checks ask; tests replace it.
var hostCheckEnv = preflight.Real

// runDoctor is `vesta doctor`; host check is the same command under its older name.
func runDoctor(args []string, out io.Writer) error { return doctor("doctor", "", args, out) }

// doctor checks this Host and the machine under it without the daemon: it reads host.json and the Cookbook and Registry
// the way `cookbook check` does and asks the machine what a first run needs. It prints the findings grouped by what to do
// about them (or the JSON report) and fails when any is blocking.
func doctor(name, sub string, args []string, out io.Writer) error {
	fs, deep := doctorFlags()
	if err := fs.Parse(args); err != nil {
		return usageWhy(name, sub, err.Error())
	}
	if fs.NArg() != 0 {
		return usageWhy(name, sub, fmt.Sprintf("unexpected %q", fs.Arg(0)))
	}
	env := hostCheckEnv()
	if *deep {
		env.DockerDeep = preflight.DeepDocker
	}
	findings := append(checkHost(env), foreignFinding()...)
	return finishCheck(out, "doctor", findings, func(f preflight.Finding) string { return f.Level },
		func(ok bool) any { return groupReport(ok, findings) }, func(w io.Writer, _ tally) { printDoctor(w, findings) })
}

// foreignVRAM asks this Host's daemon whether card memory held outside Vesta keeps growing or blocks a Recipe; nil when
// it does not, or when no daemon answers: doctor runs without one. Tests replace it.
var foreignVRAM = func() *control.ForeignVRAM {
	var m control.MetricsReply
	if err := call(http.MethodGet, "/metrics?since=1h", nil, &m); err != nil {
		return nil
	}
	return m.Foreign
}

// foreignFinding is the warning of foreignVRAM as a finding, none while there is no warning.
func foreignFinding() []preflight.Finding {
	f := foreignVRAM()
	if f == nil {
		return nil
	}
	return []preflight.Finding{{Level: preflight.Warn, Check: "card memory", Message: f.Summary(),
		Fix: "restart the largest holder (a desktop shell that leaks memory is restarted by logging out and in); `vesta ps` shows what Vesta itself holds"}}
}

// checkHost loads host.json and the Catalog. A file that does not load is one error finding, and the checks that
// need the Catalog are left out; the machine's checks run in every case.
func checkHost(env preflight.Env) []preflight.Finding {
	ctx := context.Background()
	h, err := config.Load(config.DefaultPath())
	if err != nil {
		return append([]preflight.Finding{{Level: preflight.Error, Check: "host.json", Message: err.Error(),
			Fix: "create or fix " + config.DefaultPath()}}, preflight.Machine(ctx, config.Host{}, nil, env)...)
	}
	vestaMissing := registryFinding(h)
	_, cat, err := loadMerged(h)
	if err != nil {
		// Without the Catalog the checks that need no Catalog still run.
		findings := append([]preflight.Finding{{Level: preflight.Error, Check: "cookbook", Message: err.Error(),
			Fix: "fix the file named; `vesta cookbook check` then checks the rest"}}, preflight.Run(ctx, h, nil, env)...)
		return append(findings, preflight.Machine(ctx, h, nil, env)...)
	}
	findings := append(preflight.Run(ctx, h, cat, env), preflight.Machine(ctx, h, cat, env)...)
	if errs := cat.Check(); len(errs) > 0 {
		findings = append(findings, preflight.Finding{Level: preflight.Error, Check: "cookbook", Message: fmt.Sprintf("%s, the first: %v", plural(len(errs), "problem"), errs[0]),
			Fix: "run `vesta cookbook check` for all of them; vesta serve refuses to start with them"})
	}
	return append(findings, vestaMissing...)
}

// doctorGroups splits findings by what the reader does about them, each group in the order the checks ran.
func doctorGroups(findings []preflight.Finding) (blocking, toFix, passed []preflight.Finding) {
	for _, f := range findings {
		switch f.Level {
		case preflight.Error:
			blocking = append(blocking, f)
		case preflight.Warn:
			toFix = append(toFix, f)
		default:
			passed = append(passed, f)
		}
	}
	return blocking, toFix, passed
}

// groupReport is the JSON of doctor: ok (nothing blocking) and the findings in their three groups.
func groupReport(ok bool, findings []preflight.Finding) any {
	blocking, toFix, passed := doctorGroups(findings)
	for _, g := range []*[]preflight.Finding{&blocking, &toFix, &passed} {
		if *g == nil {
			*g = []preflight.Finding{}
		}
	}
	return struct {
		OK       bool                `json:"ok"`
		Blocking []preflight.Finding `json:"blocking"`
		ToFix    []preflight.Finding `json:"to_fix"`
		Passed   []preflight.Finding `json:"passed"`
	}{ok, blocking, toFix, passed}
}

// printDoctor writes the findings in groups, what blocks first, each with its fix beneath, and one summary line:
//
//	blocking
//	  fail  docker: the NVIDIA container toolkit is missing ...
//	        fix: https://docs.nvidia.com/...
//	good to fix
//	  warn  PATH: ~/.local/bin is not on PATH ...
//	ok
//	  ok    card: rtx-4060-laptop-8gb is the card in this machine ...
//	1 blocking, 1 to fix, 9 ok
func printDoctor(out io.Writer, findings []preflight.Finding) {
	blocking, toFix, passed := doctorGroups(findings)
	for _, g := range []struct {
		title, label string
		findings     []preflight.Finding
	}{{"blocking", "fail", blocking}, {"good to fix", "warn", toFix}, {"ok", "ok", passed}} {
		if len(g.findings) == 0 {
			continue
		}
		fmt.Fprintln(out, g.title)
		for _, f := range g.findings {
			printWrapped(out, fmt.Sprintf("  %-5s %s: ", g.label, f.Check), "        ", f.Message)
			if f.Fix != "" {
				printWrapped(out, "        fix: ", "             ", f.Fix)
			}
		}
	}
	fmt.Fprintf(out, "%d blocking, %d to fix, %d ok\n", len(blocking), len(toFix), len(passed))
}

// logPreflight logs every finding that is not ok. vesta serve starts regardless: what it refuses is decided before.
func logPreflight(findings []preflight.Finding) {
	for _, f := range findings {
		switch f.Level {
		case preflight.Warn:
			slog.Warn("host check", "check", f.Check, "message", f.Message, "fix", f.Fix)
		case preflight.Error:
			slog.Error("host check", "check", f.Check, "message", f.Message, "fix", f.Fix)
		}
	}
}

// registryFinding warns when no Registry of h is the Vesta Registry (ADR 0025): the one named vesta, or the one in
// `vesta init`'s own clone of it.
func registryFinding(h config.Host) []preflight.Finding {
	for _, r := range h.Registry {
		if r.Name == vestaRepo.name {
			return nil
		}
		if repo, ok := repoOf(r.Path); ok && repo == vestaRepo {
			return nil
		}
	}
	return []preflight.Finding{{Level: preflight.Warn, Check: "registry", Message: "the Vesta Registry (tested first models) is not among host.json's registries",
		Fix: "run `vesta init` again, which adds it to a host.json whose registry is the one directory it wrote; or add " +
			`{"name": "vesta", "path": "` + vestaRepo.registryPath() + `"} before Sybil's in the registry list`}}
}
