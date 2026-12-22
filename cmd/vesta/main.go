// Command vesta is the Vesta command-line client.
package main

import (
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"regexp"
	"runtime/debug"
	"slices"
	"sort"
	"strings"
	"unicode/utf8"
)

// errUsage marks a command-line mistake; main exits 2 for it.
var errUsage = errors.New("usage")

// jsonOut is set by --json, which run accepts anywhere on the command line. Commands with structured output honor it.
var jsonOut bool

// hostName is set by --host NAME, which run accepts anywhere on the command line: the command then runs on that
// Fleet Host through this Host's daemon (call forwards it). Commands with host set honor it.
var hostName string

// command is one vesta command. usage holds one line per form, each starting with the command's name (and the
// subcommand's, when it has some); the listing indents them and help prints them.
type command struct {
	usage string
	// about is a sentence or two on what the command does, printed by `vesta help COMMAND` above the usage; empty for a
	// command whose name and usage say enough.
	about string
	// json says the command honors --json; run refuses the flag for the others.
	json bool
	// host says the command honors --host NAME; run refuses the flag for the others.
	host bool
	// hidden keeps the command out of `vesta help`'s listing and out of the docs site's reference: it is for a Host that
	// still needs it, and `vesta help COMMAND` still prints it.
	hidden bool
	run    func(args []string, out io.Writer) error
	// flags returns a FlagSet that describes the flags of the subcommand sub ("" for a command without subcommands),
	// or nil when it has none. -h and every usage error print its flags with their units; run does not parse with it.
	flags func(sub string) *flag.FlagSet
}

// commands is filled by init functions in the other files of this package.
var commands = map[string]command{}

func main() {
	setVersion(debug.ReadBuildInfo)
	os.Exit(exitCode(run(os.Args[1:], os.Stdout, os.Stderr), os.Stderr))
}

// exitCode reports err on stderr and returns the process exit status: 0 for none, 2 for a usage mistake, 1 otherwise.
// A bare errUsage means the usage text was already printed; a wrapped one carries the message to show.
func exitCode(err error, stderr io.Writer) int {
	if err == nil {
		return 0
	}
	if err != errUsage {
		// A wrapped usage error already says "usage: ..."; drop the sentinel's own ": usage" tail.
		fmt.Fprintln(stderr, "vesta:", strings.TrimSuffix(err.Error(), ": "+errUsage.Error()))
	}
	if errors.Is(err, errUsage) {
		return 2
	}
	return 1
}

// isHelp reports whether arg asks for help.
func isHelp(arg string) bool {
	return arg == "-h" || arg == "--help" || arg == "-help" || arg == "help"
}

// splitFlags removes --json from args, wherever it stands before a bare "--", and reports whether it was there.
func splitFlags(args []string) (rest []string, json bool) {
	rest = make([]string, 0, len(args))
	for i, a := range args {
		if a == "--" {
			return append(rest, args[i:]...), json
		}
		if a == "--json" || a == "-json" {
			json = true
			continue
		}
		rest = append(rest, a)
	}
	return rest, json
}

// splitHost removes --host NAME (or --host=NAME) from args, wherever it stands before a bare "--", and returns NAME.
func splitHost(args []string) (rest []string, name string, err error) {
	rest = make([]string, 0, len(args))
	for i := 0; i < len(args); i++ {
		a := args[i]
		if a == "--" {
			return append(rest, args[i:]...), name, nil
		}
		v, isHost := strings.CutPrefix(a, "--host=")
		switch {
		case a == "--host" || a == "-host":
			if i+1 == len(args) || strings.HasPrefix(args[i+1], "-") {
				return nil, "", fmt.Errorf("--host takes a Host name (vesta host ls lists them): %w", errUsage)
			}
			i++
			v, isHost = args[i], true
		case isHost && v == "":
			return nil, "", fmt.Errorf("--host takes a Host name (vesta host ls lists them): %w", errUsage)
		}
		if !isHost {
			rest = append(rest, a)
			continue
		}
		name = v
	}
	return rest, name, nil
}

// onHost is " on NAME" when --host is set, for a message that would otherwise read as this Host's.
func onHost() string {
	if hostName == "" {
		return ""
	}
	return " on " + hostName
}

// hostArg is " --host NAME" when --host is set, for a command line a message tells the user to run.
func hostArg() string {
	if hostName == "" {
		return ""
	}
	return " --host " + hostName
}

// run takes --json and --host NAME from anywhere in args, answers help requests on stdout, then dispatches to a
// command.
func run(args []string, stdout, stderr io.Writer) error {
	args, jsonOut = splitFlags(args)
	var err error
	if args, hostName, err = splitHost(args); err != nil {
		return err
	}
	if len(args) == 0 {
		printStart(stdout)
		return nil
	}
	if isVersionFlag(args[0]) {
		return runVersion(args[1:], stdout)
	}
	if isHelp(args[0]) {
		if len(args) > 1 && args[0] == "help" {
			return printHelp(stdout, args[1], args[2:])
		}
		printUsage(stdout)
		return nil
	}
	cmd, ok := commands[args[0]]
	if !ok {
		fmt.Fprintf(stderr, "vesta: unknown command %q\nrun vesta help for the commands, or vesta with no arguments to get started\n", args[0])
		return errUsage
	}
	for _, a := range args[1:] {
		if a == "--" {
			break
		}
		if isHelp(a) && a != "help" {
			return printHelp(stdout, args[0], args[1:])
		}
	}
	if jsonOut && !cmd.json {
		return fmt.Errorf("%s does not take --json: %w", args[0], errUsage)
	}
	if hostName != "" && !cmd.host {
		return fmt.Errorf("%s does not take --host (%s do): %w", args[0], hostCommandList(), errUsage)
	}
	return cmd.run(args[1:], stdout)
}

// hostCommandNames lists the commands that honor --host, sorted.
func hostCommandNames() []string {
	var names []string
	for name, c := range commands {
		if c.host {
			names = append(names, name)
		}
	}
	sort.Strings(names)
	return names
}

// hostCommandList is hostCommandNames as prose: "a, b and c".
func hostCommandList() string {
	names := hostCommandNames()
	return strings.Join(names[:len(names)-1], ", ") + " and " + names[len(names)-1]
}

// usageLines splits usage into its forms.
func (c command) usageLines() []string { return strings.Split(c.usage, "\n") }

// forms returns the lines of the usage of command name that belong to its subcommand sub (the line's second word),
// or all of them when sub is empty or names none of them.
func forms(name, sub string) []string {
	lines := commands[name].usageLines()
	if sub == "" {
		return lines
	}
	var own []string
	for _, l := range lines {
		if f := strings.Fields(l); len(f) > 1 && f[1] == sub {
			own = append(own, l)
		}
	}
	if len(own) == 0 {
		return lines
	}
	return own
}

// helpWidth is the column help output wraps at.
const helpWidth = 100

// wrap breaks s into lines of at most width columns at its spaces (never inside [brackets], so an optional flag
// stays whole). The first line starts with first, the others with cont. A word longer than a line stands alone.
func wrap(s, first, cont string, width int) string {
	var words []string
	depth, start := 0, 0
	for i, r := range s {
		switch r {
		case '[':
			depth++
		case ']':
			depth = max(depth-1, 0)
		case ' ':
			if depth == 0 {
				words = append(words, s[start:i])
				start = i + 1
			}
		}
	}
	words = append(words, s[start:])
	var b strings.Builder
	line, empty := first, true // empty: no word on this line yet
	for _, w := range words {
		if !empty && utf8.RuneCountInString(line)+1+utf8.RuneCountInString(w) > width {
			b.WriteString(line + "\n")
			line, empty = cont, true
		}
		if w == "" && empty {
			continue
		}
		if !empty {
			line += " "
		}
		line += w
		empty = false
	}
	b.WriteString(line)
	return b.String()
}

// newFlagSet is a FlagSet that reports its errors through usageWhy, so it prints nothing itself.
func newFlagSet(name string) *flag.FlagSet {
	fs := flag.NewFlagSet(name, flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	return fs
}

// usageMessage renders usage lines as "usage: vesta A\n       vesta B", wrapped.
func usageMessage(lines []string) string {
	const first, cont = "usage: vesta ", "       vesta "
	wrapped := make([]string, len(lines))
	for i, l := range lines {
		wrapped[i] = wrap(l, "", strings.Repeat(" ", len(cont)+4), helpWidth-len(cont))
	}
	return first + strings.Join(wrapped, "\n"+cont)
}

// usageErr is the error for a mistake in command name's subcommand sub: it shows only that subcommand's usage, then
// its flags.
func usageErr(name, sub string) error { return usageWhy(name, sub, "") }

// usageWhy is usageErr that first says why the command line is wrong (a flag error's reason, a missing flag).
func usageWhy(name, sub, why string) error {
	msg := usageMessage(forms(name, sub)) + flagsText(name, sub, false)
	if why != "" {
		msg = why + "\n" + msg
	}
	return fmt.Errorf("%s: %w", msg, errUsage)
}

// flagGroup is the flags one usage form takes; title heads them.
type flagGroup struct {
	title string
	fs    *flag.FlagSet
}

// flagGroups finds the flags of command name's subcommand sub. A usage error (all false) shows the flags of that
// form alone; help for a whole command (all, and no sub) shows those of every subcommand.
func flagGroups(name, sub string, all bool) []flagGroup {
	c := commands[name]
	if c.flags == nil {
		return nil
	}
	if sub != "" || !all {
		if fs := c.flags(sub); fs != nil {
			return []flagGroup{{"flags:", fs}}
		}
		return nil
	}
	subs := false
	for _, l := range c.usageLines() {
		subs = subs || subcommandOf(l) != ""
	}
	if fs := c.flags(""); fs != nil && !subs {
		return []flagGroup{{"flags:", fs}}
	}
	// Subcommands that take the same flags share one group; the flags of the usage forms that name none (pools'
	// --since) are the group of the command itself.
	var groups []flagGroup
	var texts []string
	seen := map[string]bool{}
	for _, l := range c.usageLines() {
		sub := subcommandOf(l)
		if seen[sub] {
			continue
		}
		seen[sub] = true
		fs := c.flags(sub)
		if fs == nil {
			continue
		}
		title := name + " flags:"
		if sub != "" {
			title = name + " " + sub + " flags:"
		}
		text := strings.Join(flagLines(fs), "\n")
		if i := slices.Index(texts, text); i >= 0 {
			groups[i].title = strings.TrimSuffix(groups[i].title, " flags:") + ", " + name + " " + sub + " flags:"
			continue
		}
		texts = append(texts, text)
		groups = append(groups, flagGroup{title, fs})
	}
	return groups
}

// subcommandOf is the subcommand a usage line names (the lowercase word after the command's name: "cookbook lock"), or
// "" for a line that has none ("pools [--since 30d]").
func subcommandOf(line string) string {
	if f := strings.Fields(line); len(f) > 1 && subcommandWord.MatchString(f[1]) {
		return f[1]
	}
	return ""
}

var subcommandWord = regexp.MustCompile(`^[a-z][a-z-]*$`)

// flagsText is "\n" and the flag lines of flagGroups, or "" when there are none.
func flagsText(name, sub string, all bool) string {
	var b strings.Builder
	for _, g := range flagGroups(name, sub, all) {
		b.WriteString("\n" + g.title + "\n" + strings.Join(flagLines(g.fs), "\n"))
	}
	return b.String()
}

// flagLines describes the flags of fs, sorted, one entry each: "  --name WORD  what it is (default X)", the entries
// aligned and wrapped. A flag's usage names its unit by quoting it with backquotes, as the flag package does.
func flagLines(fs *flag.FlagSet) []string {
	type row struct{ left, desc string }
	var rows []row
	left := 0
	fs.VisitAll(func(f *flag.Flag) {
		word, usage := flag.UnquoteUsage(f)
		l := "--" + f.Name
		if word != "" {
			l += " " + word
		}
		switch f.DefValue {
		case "", "0", "false", "0s":
		default:
			usage += " (default\u00a0" + f.DefValue + ")" // the value stays on the line of "default"
		}
		rows = append(rows, row{l, usage})
		left = max(left, len(l))
	})
	lines := make([]string, len(rows))
	for i, r := range rows {
		pad := "  " + strings.Repeat(" ", left) + "  "
		lines[i] = strings.ReplaceAll(wrap(r.desc, fmt.Sprintf("  %-*s  ", left, r.left), pad, helpWidth), "\u00a0", " ")
	}
	return lines
}

// printHelp writes the usage of a command, narrowed to its subcommand when args starts with one, and its flags, to w.
func printHelp(w io.Writer, name string, args []string) error {
	if _, ok := commands[name]; !ok {
		return fmt.Errorf("unknown command %q: %w", name, errUsage)
	}
	sub := ""
	if len(args) > 0 && !strings.HasPrefix(args[0], "-") {
		sub = args[0]
	}
	if about := commands[name].about; about != "" {
		fmt.Fprintln(w, wrap(about, "", "", helpWidth)+"\n")
	}
	fmt.Fprintln(w, usageMessage(forms(name, sub))+flagsText(name, sub, true))
	return nil
}

// commandGroups orders the commands of `vesta help` by what they are for; every command that is not hidden is in exactly one.
var commandGroups = []struct {
	title string
	names []string
}{
	{"Set up a Host", []string{"init", "doctor", "service", "registry", "berth", "cookbook", "serve", "clients", "connect", "ui"}},
	{"Run models", []string{"suggest", "try", "models", "install", "up", "down", "ps", "fit", "free", "keep", "alias"}},
	{"Watch and plan", []string{"metrics", "pools", "plans", "roles"}},
	{"Prove and share", []string{"prove", "publish", "audition", "exam"}},
	{"Fleet", []string{"host", "peer"}},
	{"Other", []string{"version", "guard"}},
}

// printUsage is `vesta help`: the global flags, then every command's usage lines under its group.
func printUsage(w io.Writer) {
	fmt.Fprintln(w, "usage: vesta [--json] [--host NAME] <command> [args]")
	fmt.Fprintln(w, wrap(fmt.Sprintf("--json can stand anywhere; --host NAME runs the command on that Fleet Host (%s); "+
		"-h, --help or help [command] print usage and the command's flags on stdout; --version or -v is vesta version", strings.Join(hostCommandNames(), ", ")), "  ", "  ", helpWidth))
	for _, g := range commandGroups {
		fmt.Fprintf(w, "\n%s\n", g.title)
		for _, name := range g.names {
			for _, l := range commands[name].usageLines() {
				fmt.Fprintln(w, wrap(l, "  ", "      ", helpWidth))
			}
		}
	}
}

// printStart is what `vesta` with no arguments prints: the commands of a first run, in order.
func printStart(w io.Writer) {
	fmt.Fprint(w, `vesta puts the models on your GPUs behind one OpenAI- and Anthropic-compatible endpoint.

Getting started, in this order:
  vesta init                set up this Host and start vesta serve (--yes asks nothing)
  vesta try                 install a model that fits this card, start it and ask it one question
  vesta connect HARNESS     point a coding tool at the endpoint (HARNESS: omp, claude-code, opencode, pi, codex, hermes)

Then vesta doctor checks the Host and says what to fix; vesta models lists what the card can run.

vesta help lists every command and vesta help COMMAND describes one. Documentation: https://getvesta.app/docs
`)
}
