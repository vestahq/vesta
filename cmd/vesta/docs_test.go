package main

import (
	"flag"
	"os"
	"regexp"
	"slices"
	"strings"
	"testing"
)

const cliReference = "../../docs-site/src/content/docs/reference/cli.md"

// cliSections returns the docs site's CLI reference split at its "### `vesta NAME`" headings (and "### `--json`"-style
// ones), keyed by what is in the backticks.
func cliSections(t *testing.T) map[string]string {
	t.Helper()
	b, err := os.ReadFile(cliReference)
	if err != nil {
		t.Fatal(err)
	}
	heading := regexp.MustCompile("^###? `(?:vesta )?([^` ]+)[^`]*`$")
	sections := map[string]string{}
	key := ""
	for _, line := range strings.Split(string(b), "\n") {
		if m := heading.FindStringSubmatch(line); m != nil {
			key = m[1]
			continue
		}
		if strings.HasPrefix(line, "## ") {
			key = ""
		}
		if key != "" {
			sections[key] += line + "\n"
		}
	}
	return sections
}

// namesIn returns the backticked words of the first capture of re in text.
func namesIn(t *testing.T, text string, re *regexp.Regexp) []string {
	t.Helper()
	m := re.FindStringSubmatch(text)
	if m == nil {
		t.Fatalf("%s: no text matches %s", cliReference, re)
	}
	var names []string
	for _, w := range regexp.MustCompile("`(\\w+)`").FindAllStringSubmatch(m[1], -1) {
		names = append(names, w[1])
	}
	slices.Sort(names)
	return names
}

// Every command vesta registers has its section in the docs site's CLI reference, and every flag of it is named there.
func TestEveryCommandAndFlagIsInTheCLIReference(t *testing.T) {
	sections := cliSections(t)
	for name := range commands {
		if commands[name].hidden {
			continue
		}
		sec, ok := sections[name]
		if !ok {
			t.Errorf("command %q has no \"### `vesta %s`\" section in %s", name, name, cliReference)
			continue
		}
		for _, line := range commands[name].usageLines() {
			// A subcommand is the lowercase word after the command's name ("cookbook lock", "peer join").
			if f := strings.Fields(line); len(f) > 1 && regexp.MustCompile(`^[a-z][a-z-]*$`).MatchString(f[1]) {
				if !regexp.MustCompile(`\b` + regexp.QuoteMeta(f[1]) + `\b`).MatchString(sec) {
					t.Errorf("subcommand %q of vesta %s is not in its section of %s", f[1], name, cliReference)
				}
			}
		}
		for _, g := range flagGroups(name, "", true) {
			g.fs.VisitAll(func(f *flag.Flag) {
				if !strings.Contains(sec, "`--"+f.Name) {
					t.Errorf("flag --%s of vesta %s is not in its section of %s", f.Name, name, cliReference)
				}
			})
		}
	}
	for name := range sections {
		if _, ok := commands[name]; !ok && !strings.HasPrefix(name, "-") {
			t.Errorf("%s documents a command %q that vesta does not have", cliReference, name)
		}
	}
}

// The reference says which commands take --json and --host; both lists are the ones the commands declare.
func TestCLIReferenceListsWhatTakesJSONAndHost(t *testing.T) {
	sections := cliSections(t)
	var noJSON, host []string
	for name, c := range commands {
		if c.hidden {
			continue
		}
		if !c.json {
			noJSON = append(noJSON, name)
		}
		if c.host {
			host = append(host, name)
		}
	}
	slices.Sort(noJSON)
	slices.Sort(host)
	flat := func(s string) string { return strings.Join(strings.Fields(s), " ") }
	if got := namesIn(t, flat(sections["--json"]), regexp.MustCompile(`exits 2: (.*?)\.`)); !slices.Equal(got, noJSON) {
		t.Errorf("--json section lists %v as refusing it; the commands that do are %v", got, noJSON)
	}
	if got := namesIn(t, flat(sections["--host"]), regexp.MustCompile(`It works for (.*?);`)); !slices.Equal(got, host) {
		t.Errorf("--host section lists %v as taking it; the commands that do are %v", got, host)
	}
}

// Every `vesta COMMAND --flag` the agent skill and the page that has an agent install Vesta show, in inline code or as a
// command line, is a command and a flag vesta has, so neither can teach an agent something that does not exist.
func TestAgentSkillAndInstallPageNameOnlyRealCommandsAndFlags(t *testing.T) {
	global := map[string]bool{"--json": true, "--host": true, "--help": true}
	span := regexp.MustCompile("`(vesta [^`]+)`|(?:^|&& |nohup )(vesta [^`&|;<>]*)")
	for file, least := range map[string]int{"skills/vesta/SKILL.md": 20, "docs-site/src/content/docs/start/install-with-an-agent.md": 15} {
		b, err := os.ReadFile("../../" + file)
		if err != nil {
			t.Fatal(err)
		}
		seen := 0
		for _, line := range strings.Split(string(b), "\n") {
			for _, m := range span.FindAllStringSubmatch(strings.TrimSpace(line), -1) {
				text := m[1] + m[2]
				if i := strings.Index(text, " #"); i >= 0 {
					text = text[:i]
				}
				words := strings.Fields(text)
				if len(words) < 2 || !regexp.MustCompile(`^[a-z]+$`).MatchString(words[1]) {
					continue
				}
				name := words[1]
				if name == "help" {
					continue
				}
				if _, ok := commands[name]; !ok {
					t.Errorf("%s shows %q: vesta has no command %q", file, text, name)
					continue
				}
				seen++
				known := map[string]bool{}
				for _, g := range flagGroups(name, "", true) {
					g.fs.VisitAll(func(f *flag.Flag) { known["--"+f.Name] = true })
				}
				for _, w := range words[2:] {
					if flagName, _, _ := strings.Cut(w, "="); strings.HasPrefix(flagName, "--") && !known[flagName] && !global[flagName] {
						t.Errorf("%s shows %q: vesta %s has no flag %s", file, text, name, flagName)
					}
				}
			}
		}
		if seen < least {
			t.Errorf("found only %d vesta commands in %s; the test no longer reads it", seen, file)
		}
	}
}
