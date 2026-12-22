package main

import (
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"path/filepath"
	"strings"

	"github.com/vestahq/vesta/internal/clients"
	"github.com/vestahq/vesta/internal/config"
	"github.com/vestahq/vesta/internal/control"
	"github.com/vestahq/vesta/internal/fleet"
)

var clientsUsage = "clients add NAME --harness " + strings.Join(append(clients.Harnesses(), "other"), "|") + `
clients rm NAME
clients sync
clients check`

func init() {
	commands["clients"] = command{usage: clientsUsage, json: true, run: runClients, flags: func(sub string) *flag.FlagSet {
		if sub == "add" {
			fs, _ := clientsAddFlags()
			return fs
		}
		return nil
	}}
}

func runClients(args []string, out io.Writer) error {
	if len(args) == 0 {
		return usageErr("clients", "")
	}
	switch args[0] {
	case "add":
		return clientsAdd(args[1:], out)
	case "rm":
		return clientsRm(args[1:], out)
	case "sync", "check", "rename-roles":
		if len(args) != 1 {
			return usageErr("clients", args[0])
		}
		switch args[0] {
		case "sync":
			return clientsFindings(http.MethodPost, "/clients/sync", "clients sync", out)
		case "rename-roles":
			return clientsRenameRoles(out)
		}
		return clientsFindings(http.MethodGet, "/clients/check", "clients check", out)
	}
	return fmt.Errorf("unknown clients command %q; %w", args[0], usageErr("clients", ""))
}

// clientsRenameRoles rewrites the model references in this user's omp config.yml that still name the provider by its
// old name, llamos: `vesta clients rename-roles`. It runs here, without the daemon, on the user's own file. It is not in the
// usage or the docs: only a Host moved from the old name needs it.
func clientsRenameRoles(out io.Writer) error {
	home, err := clients.OmpHome()
	if err != nil {
		return err
	}
	n, err := clients.RenameRoles(home)
	if err != nil {
		return err
	}
	if jsonOut {
		return json.NewEncoder(out).Encode(map[string]int{"renamed": n})
	}
	if n == 0 {
		fmt.Fprintln(out, "config.yml names no model of the earlier provider; nothing to rename")
		return nil
	}
	fmt.Fprintf(out, "renamed %d model references to the vesta/ provider in %s (a .bak copy is beside it)\n", n, filepath.Join(home, "config.yml"))
	return nil
}

// clientsAddFlags defines the flags of clients add.
func clientsAddFlags() (fs *flag.FlagSet, harness *string) {
	fs = flag.NewFlagSet("clients add", flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	harness = fs.String("harness", "", "which `HARNESS` the Client is: "+clients.HarnessList("other")+" (required)")
	return fs, harness
}

// parseAddArgs reads "NAME --harness H". The name comes first so flags can follow it.
func parseAddArgs(args []string) (string, string, error) {
	if len(args) == 0 || strings.HasPrefix(args[0], "-") {
		return "", "", usageErr("clients", "add")
	}
	fs, h := clientsAddFlags()
	if err := fs.Parse(args[1:]); err != nil {
		return "", "", usageWhy("clients", "add", err.Error())
	}
	if *h == "" {
		return "", "", usageWhy("clients", "add", "--harness is required")
	}
	if *h == "web" {
		return "", "", usageWhy("clients", "add", "web clients are paired in the browser, not added here")
	}
	if *h == "peer" {
		return "", "", usageWhy("clients", "add", "peer clients are made by vesta host add")
	}
	if !clients.ValidHarness(*h) {
		return "", "", usageWhy("clients", "add", fmt.Sprintf("unknown harness %q", *h))
	}
	if fs.NArg() != 0 {
		return "", "", usageWhy("clients", "add", fmt.Sprintf("unexpected arguments %q", fs.Args()))
	}
	return args[0], *h, nil
}

// clientsRm removes the client NAME on the running control socket. Its token stops working at once. The Harness
// files that still name its key are listed: removing a Client does not rewrite them. A daemon older than this vesta
// answers without the list.
func clientsRm(args []string, out io.Writer) error {
	if len(args) != 1 || strings.HasPrefix(args[0], "-") {
		return usageErr("clients", "rm")
	}
	name := args[0]
	var reply struct {
		NamedIn []string             `json:"named_in"`
		Peers   []control.PeerRevoke `json:"peers"`
	}
	if err := call(http.MethodDelete, "/clients/"+url.PathEscape(name), nil, &reply); err != nil {
		return err
	}
	if reply.NamedIn == nil {
		reply.NamedIn = []string{}
	}
	if reply.Peers == nil {
		reply.Peers = []control.PeerRevoke{}
	}
	if jsonOut {
		return printJSON(out, map[string]any{"removed": name, "named_in": reply.NamedIn, "peers": reply.Peers})
	}
	fmt.Fprintf(out, "removed %s\n", name)
	// A web client is removed on every Host of the Fleet; one that could not be asked keeps it until rm runs there.
	for _, p := range reply.Peers {
		switch {
		case p.Error != "":
			fmt.Fprintf(out, "warn: %s\n  if %s was paired there, run vesta clients rm %s on it\n", p.Error, name, name)
		case p.Removed:
			fmt.Fprintf(out, "removed %s on %s\n", name, p.Host)
		}
	}
	if len(reply.NamedIn) > 0 {
		fmt.Fprintf(out, "warn: these files still name its key; remove its entry from them, or add a Client for the Harness and run vesta clients sync:\n")
		for _, f := range reply.NamedIn {
			fmt.Fprintf(out, "  %s\n", f)
		}
	}
	return nil
}

// registerClient makes the Client name for harness on the running daemon and returns where its key is. The server
// never returns the token; the key file is on this host.
func registerClient(name, harness string) (keyPath string, err error) {
	var reply struct {
		Name    string `json:"name"`
		KeyPath string `json:"key_path"`
	}
	if err := call(http.MethodPost, "/clients", map[string]string{"name": name, "harness": harness}, &reply); err != nil {
		return "", err
	}
	return reply.KeyPath, nil
}

// clientsAdd registers a client and prints its token once.
func clientsAdd(args []string, out io.Writer) error {
	name, harness, err := parseAddArgs(args)
	if err != nil {
		return err
	}
	keyPath, err := registerClient(name, harness)
	if err != nil {
		return err
	}
	reply := struct{ Name, KeyPath string }{name, keyPath}
	token, err := fleet.ReadKey(reply.KeyPath)
	warning := ""
	if err != nil {
		// The client is registered, so the add succeeded; only the token echo is lost.
		warning = fmt.Sprintf("could not read token; it is in %s", reply.KeyPath)
		token = ""
	}
	if jsonOut {
		m := map[string]string{"name": reply.Name, "key_path": reply.KeyPath, "token": token}
		if warning != "" {
			m["warning"] = warning
		}
		return printJSON(out, m)
	}
	fmt.Fprintf(out, "added %s (%s)\n", reply.Name, harness)
	if warning != "" {
		fmt.Fprintf(out, "warn: %s\n", warning)
	} else {
		fmt.Fprintf(out, "token: %s\n", token)
	}
	fmt.Fprintf(out, "key: %s (0600)\n", reply.KeyPath)
	if harness == "claude-code" {
		fmt.Fprintf(out, "claude: claude --settings %s\n", filepath.Join(config.ConfigDir(), "claude-code.settings.json"))
	}
	fmt.Fprintln(out, "next: vesta clients sync")
	return nil
}

// clientsFindings calls the control route and prints the findings, as {ok, findings} with --json. Any error finding
// makes the command fail. name is the command's, "clients check" or "clients sync".
func clientsFindings(method, path, name string, out io.Writer) error {
	var found []clients.Finding
	if err := call(method, path, nil, &found); err != nil {
		return err
	}
	return finishCheck(out, name, found, func(f clients.Finding) string { return f.Level }, nil,
		func(out io.Writer, _ tally) { writeFindings(out, found) })
}

// writeFindings prints the findings grouped, then one summary line. A
// group is a Host ("host NAME": findings about its endpoint or Cookbook) or a Client ("client NAME (harness)").
// Hosts come first, then Clients, each in the order a finding first names it; an endpoint finding that is ok is printed
// once per Host however many Clients probed it. A finding that names neither is printed flat, as the daemon of
// an older vesta sends them all.
func writeFindings(out io.Writer, fs []clients.Finding) {
	type group struct {
		title string
		lines []clients.Finding
	}
	var hosts, cls []*group
	byHost, byClient := map[string]*group{}, map[string]*group{}
	var flat []clients.Finding
	add := func(set map[string]*group, list *[]*group, key, title string, f clients.Finding) {
		g, ok := set[key]
		if !ok {
			g = &group{title: title}
			set[key] = g
			*list = append(*list, g)
		}
		g.lines = append(g.lines, f)
	}
	for _, f := range fs {
		switch {
		case f.Host != "" && f.Client != "" && f.Level == clients.LevelOK:
			add(byHost, &hosts, f.Host, "host "+f.Host, f)
		case f.Client != "":
			add(byClient, &cls, f.Client, fmt.Sprintf("client %s (%s)", f.Client, f.Harness), f)
		case f.Host != "":
			add(byHost, &hosts, f.Host, "host "+f.Host, f)
		default:
			flat = append(flat, f)
		}
	}
	var counts tally
	for _, g := range append(hosts, cls...) {
		fmt.Fprintln(out, g.title)
		seen := map[string]bool{}
		for _, f := range g.lines {
			if seen[f.Message] && f.Client != "" && f.Host != "" {
				continue // the same ok endpoint answer from another Client
			}
			seen[f.Message] = true
			fmt.Fprintf(out, "  %-5s %s\n", f.Level, f.Message)
			counts.add(f.Level)
		}
	}
	for _, f := range flat {
		fmt.Fprintf(out, "%-5s %-11s %s\n", f.Level, f.Harness, f.Message)
		counts.add(f.Level)
	}
	fmt.Fprintln(out, counts.summary())
}
