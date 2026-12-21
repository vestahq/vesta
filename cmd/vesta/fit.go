package main

import (
	"cmp"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"

	"github.com/vestahq/vesta/internal/control"
	"github.com/vestahq/vesta/internal/fit"
	"github.com/vestahq/vesta/internal/units"
)

func init() {
	commands["fit"] = command{usage: "fit MODEL", json: true, host: true, run: runFit,
		about: "Says whether MODEL fits this Host's card, and the card memory, RAM and disk it needs, without starting anything."}
}

// runFit asks the running vesta daemon whether MODEL fits its card. --json prints the reply as is.
func runFit(args []string, out io.Writer) error {
	if len(args) != 1 {
		return fmt.Errorf("usage: vesta fit MODEL: %w", errUsage)
	}
	var a control.FitReply
	if err := call(http.MethodGet, "/fit?model="+url.QueryEscape(args[0]), nil, &a); err != nil {
		return withHint(err, args[0])
	}
	if jsonOut {
		return printJSON(out, a)
	}
	printFit(out, args[0]+onHost(), a.Answer)
	return nil
}

// printFit writes the verdict and numbers on one line (name as typed, fits, VRAM, RAM and disk, card), then the
// source and its detail indented below, wrapped.
func printFit(out io.Writer, name string, a fit.Answer) {
	fmt.Fprintf(out, "%s  fits: %s  %s %s  ram %s  disk %s  card %s\n",
		name, a.Fits, cmp.Or(strings.ToLower(a.Memory), "vram"), fmtBytes(a.VRAM), fmtBytes(a.RAM), fmtBytes(a.Disk), a.Card)
	if a.Detail != "" {
		label := a.Source
		if a.Registry != "" && a.Registry != a.Source {
			label += " " + a.Registry
		}
		printWrapped(out, "  "+label+": ", "    ", a.Detail)
	}
}

// fmtBytes renders n as units.Bytes does. Zero means unknown and prints "?".
func fmtBytes(n uint64) string {
	if n == 0 {
		return "?"
	}
	return units.Bytes(n)
}
