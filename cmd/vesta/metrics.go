package main

import (
	"cmp"
	"flag"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"slices"
	"strings"

	"github.com/vestahq/vesta/internal/control"
	"github.com/vestahq/vesta/internal/telemetry"
	"github.com/vestahq/vesta/internal/units"
)

func init() {
	commands["metrics"] = command{usage: "metrics [--since 24h]", json: true, host: true, run: runMetrics, flags: func(string) *flag.FlagSet {
		fs, _ := metricsFlags()
		return fs
	}}
}

// metricsFlags defines the flags of metrics.
func metricsFlags() (fs *flag.FlagSet, since *string) {
	fs = newFlagSet("metrics")
	since = fs.String("since", "24h", "speeds over the last `WINDOW`: days as 7d or a duration as 12h")
	return fs, since
}

// runMetrics prints the Host's metrics document (--json prints the raw document).
func runMetrics(args []string, out io.Writer) error {
	fs, since := metricsFlags()
	if err := fs.Parse(args); err != nil {
		return usageWhy("metrics", "", err.Error())
	}
	if fs.NArg() != 0 {
		return usageWhy("metrics", "", fmt.Sprintf("unexpected arguments %q", fs.Args()))
	}
	if err := checkSince(*since); err != nil {
		return err
	}
	var m control.MetricsReply
	if err := call(http.MethodGet, "/metrics?since="+url.QueryEscape(*since), nil, &m); err != nil {
		return err
	}
	if jsonOut {
		truncateTimes(&m)
		return printJSON(out, m)
	}
	printMetrics(out, m)
	return nil
}

// checkSince is a usage error for a --since value the daemon would refuse (see control.ParseWindow), so a typo exits
// 2 like every other mistake in the command line.
func checkSince(since string) error {
	if _, err := control.ParseWindow(since); err != nil {
		return fmt.Errorf("%w: %w", err, errUsage)
	}
	return nil
}

// printMetrics writes a human-readable snapshot: host, current Deployment, latest sample, cards lost and claims,
// held state, aliases, each Plan's effect and per-recipe speeds.
func printMetrics(out io.Writer, m control.MetricsReply) {
	fmt.Fprintf(out, "%s  %s\n", m.Host, fmtTime(m.Now))
	if m.Deployment != nil {
		d := *m.Deployment
		line := fmt.Sprintf("deployment %s (%s): %s since %s", d.Name, firstLine(d.Alias, d.Recipe), d.State, fmtTime(d.Since))
		if d.Served != "" {
			line += ", serving " + d.Served
		}
		printWrapped(out, "", "  ", line)
	} else {
		fmt.Fprintln(out, "deployment none")
	}
	if len(m.Loaded) > 1 {
		var names []string
		for _, l := range m.Loaded {
			names = append(names, firstLine(l.Alias, l.Name))
		}
		printWrapped(out, "", "  ", "shared card, loaded together: "+strings.Join(names, ", "))
	}
	if m.Sample != nil {
		s := *m.Sample
		fmt.Fprintf(out, "sample %s: %s %s / %s (%s)  util %.0f%%  %.0f W  %.0f °C  RAM %s / %s\n",
			fmtAgo(m.Now, s.At), cmp.Or(m.Memory.Label, "VRAM"), fmtBytes(s.VRAMUsed), fmtBytes(s.VRAMTotal), units.Pct(float64(s.VRAMUsed)/float64(s.VRAMTotal)),
			s.UtilPct, s.PowerW, s.TempC, fmtBytes(s.RAMUsed), fmtBytes(s.RAMTotal))
	} else {
		fmt.Fprintln(out, "sample unavailable (no sample in the last 2 minutes): run vesta doctor")
	}
	printVRAMUsers(out, m.VRAMUsers, cmp.Or(m.Memory.Label, "VRAM"))
	if len(m.GPULost) > 0 {
		fmt.Fprintf(out, "gpu-lost: %s (this Host needs a reboot)\n", stringsJoin(m.GPULost))
	}
	if m.GPUUnusable != "" {
		printWrapped(out, "", "  ", "gpu-unusable: "+m.GPUUnusable)
	}
	if m.CatalogError != nil {
		printRefusal(out, m.CatalogError)
	}
	fmt.Fprintf(out, "claims: %s  held: %t\n", stringsOrNone(m.Claims), m.Held)
	if len(m.Aliases) > 0 {
		printWrapped(out, "aliases: ", "  ", strings.Join(m.Aliases, " "))
	}
	for _, p := range m.Plans {
		printWrapped(out, "plan "+p.Name+": ", "  ", effectWords[p.Effect]+" ("+p.Why+")")
	}
	fmt.Fprintf(out, "speeds (since %s):\n", m.Window)
	if len(m.Speeds) == 0 {
		fmt.Fprintln(out, "  (no measured answers in the window)")
		return
	}
	for _, id := range sortedKeys(m.Speeds) {
		speed := m.Speeds[id]
		fmt.Fprintf(out, "  %s\n", id)
		fmt.Fprintf(out, "    %d runs  decode %.0f tok/s  prefill %.0f tok/s  ttft %d ms  peak %s  last %s\n",
			speed.Runs, speed.DecodeTPS, speed.PrefillTPS, speed.TTFTMS, fmtBytes(speed.PeakVRAM), fmtTime(speed.Last))
		if speed.SharedRuns > 0 {
			fmt.Fprintf(out, "    %d runs on a shared card  decode %.0f tok/s (not counted above)\n", speed.SharedRuns, speed.SharedDecodeTPS)
		}
	}
}

func stringsJoin(items []string) string {
	return strings.Join(items, " ")
}

func stringsOrNone(items []string) string {
	if len(items) == 0 {
		return "(none)"
	}
	return strings.Join(items, " ")
}

func sortedKeys(speeds map[string]telemetry.Speed) []string {
	keys := make([]string, 0, len(speeds))
	for id := range speeds {
		keys = append(keys, id)
	}
	slices.Sort(keys)
	return keys
}

func firstLine(alias, recipe string) string {
	if alias != "" {
		return alias
	}
	return recipe
}

// printVRAMUsers lists who holds the card memory outside Vesta, largest first, and sums the rest. It prints nothing on
// a Host that cannot say (no NVIDIA card, a Mac) or where Vesta's engines hold all of it.
func printVRAMUsers(out io.Writer, u *control.VRAMUsers, memory string) {
	if u == nil || len(u.Others) == 0 {
		return
	}
	fmt.Fprintf(out, "%s held outside Vesta:\n", memory)
	for _, h := range u.Others {
		fmt.Fprintf(out, "  %-24s %10s  %-16s pid %d\n", h.Name, units.Size(h.Bytes), h.Kind, h.PID)
	}
	if u.RestCount > 0 {
		fmt.Fprintf(out, "  %-24s %10s\n", fmt.Sprintf("%d more", u.RestCount), units.Size(u.Rest))
	}
}
