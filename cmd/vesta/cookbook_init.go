package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"os/user"
	"path/filepath"
	"runtime"
	"slices"
	"strings"

	"github.com/vestahq/vesta/internal/atomicfile"
	"github.com/vestahq/vesta/internal/config"
	"github.com/vestahq/vesta/internal/cookbook"
)

// cookbookReadme is the README of a new Cookbook: what goes where.
const cookbookReadme = `# Cookbook

This is a Vesta Cookbook: your own models, engine profiles and recipes, in the layout of the Registry
(https://github.com/sybil-solutions/local-ai-registry). Vesta reads it next to the Registry and starts what its recipes
name. Everything is optional; add files as you need them, then run ` + "`vesta cookbook check`" + `.

| Path | What goes in it |
| --- | --- |
| ` + "`cards/<vendor>/<card>.json`" + ` | a GPU or machine the recipes target |
| ` + "`engines/`" + ` | engine profiles (with ` + "`defaults`" + `) and frozen launches |
| ` + "`launches/`" + ` | frozen launches: the exact image or install and arguments |
| ` + "`recipes/<card>/<model>.<launch>.json`" + ` | a model on a card, with a launch and its settings; ` + "`proof`" + ` lists what ran it |
| ` + "`drafts/`" + ` | recipes not yet proved (the web UI's "Save Draft" writes here) |
| ` + "`vesta/aliases.json`" + ` | ` + "`{\"<alias>\": \"<card>/<recipe>\"}`" + `: the names clients ask for |
| ` + "`vesta/`" + ` | Vesta's own files: ` + "`dialects.json`" + `, ` + "`default.json`" + `, ` + "`pools.json`" + `, ` + "`plans.json`" + `, ` + "`roles.json`" + `, ` + "`pace.json`" + ` |

Point ` + "`cookbook`" + ` in ` + "`~/.config/vesta/host.json`" + ` at this directory. Commit your changes; ` + "`git pull`" + ` in it on
another Host moves that Host to the same recipes.
`

// cookbookSkeleton is every file a new Cookbook holds, by path under its directory.
var cookbookSkeleton = []cookbook.SeedFile{
	{Path: "README.md", Body: cookbookReadme},
	{Path: "cards/.gitkeep", Body: ""},
	{Path: "engines/.gitkeep", Body: ""},
	{Path: "launches/.gitkeep", Body: ""},
	{Path: "recipes/.gitkeep", Body: ""},
	{Path: "vesta/aliases.json", Body: "{}\n"},
}

// seedApple: on a Mac, cookbook init adds the Apple cards and the Metal engine profile.
var seedApple = runtime.GOOS == "darwin"

// cookbookInitResult is what `cookbook init` did: where, the files it wrote, whether it made the first commit, and what
// it did about host.json: "set" (it wrote cookbook there) or "unchanged" (the line to add is in Line).
type cookbookInitResult struct {
	Dir       string   `json:"dir"`
	Files     []string `json:"files"`
	Committed bool     `json:"committed"`
	Host      string   `json:"host"`
	Line      string   `json:"line,omitempty"`
	Note      string   `json:"note,omitempty"`
}

// cookbookInit creates a Cookbook in dir (the current directory when empty): a git repo in the Registry's layout with a
// README, committed when git has an identity to commit as. dir must be absent or empty. It sets "cookbook" in host.json
// when that file exists without one, and otherwise prints the line to put there. It needs neither the daemon nor the
// network.
func cookbookInit(out io.Writer, dir string) error {
	if dir == "" {
		dir = "."
	}
	res, err := createCookbook(dir)
	if err != nil {
		return err
	}
	created := res.Note
	dir = res.Dir
	line, _ := json.Marshal(dir)
	res.Line = `"cookbook": ` + string(line)
	set, why, err := wireCookbook(config.DefaultPath(), res.Line)
	if err != nil {
		return err
	}
	if set {
		res.Host, res.Line = "set", ""
	} else if res.Note == "" {
		res.Note = why
	} else {
		res.Note += "; " + why
	}
	if jsonOut {
		return printJSON(out, res)
	}
	fmt.Fprintf(out, "created the Cookbook in %s\n", dir)
	if created != "" {
		fmt.Fprintf(out, "note: %s\n", created)
	}
	if set {
		fmt.Fprintf(out, "set cookbook in %s\n", config.DefaultPath())
	} else {
		fmt.Fprintf(out, "%s; add this line to it:\n  %s\n", why, res.Line)
	}
	fmt.Fprintln(out, "next: vesta cookbook check")
	return nil
}

// createCookbook writes the skeleton of a Cookbook into dir (absent or empty), with extra files on top, and makes its
// first commit. When git has no identity to commit as (a fresh machine), the Cookbook gets one of its own, so this and
// every later commit in it (an alias, a Draft) land and vesta serve, which reloads on a new commit, sees them; Note says
// so. It leaves host.json alone.
func createCookbook(dir string, extra ...cookbook.SeedFile) (cookbookInitResult, error) {
	dir, err := filepath.Abs(dir)
	if err != nil {
		return cookbookInitResult{}, err
	}
	if err := requireEmptyDir(dir); err != nil {
		return cookbookInitResult{}, err
	}
	if _, err := exec.LookPath("git"); err != nil {
		return cookbookInitResult{}, errors.New("cookbook init: git is not installed: a Cookbook is a git repository")
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return cookbookInitResult{}, err
	}
	res := cookbookInitResult{Dir: dir, Host: "unchanged"}
	files := cookbookSkeleton
	if seedApple {
		files = append(slices.Clone(files), cookbook.AppleSeeds()...)
	}
	files = append(slices.Clone(files), extra...)
	seen := map[string]bool{}
	for i := len(files) - 1; i >= 0; i-- { // a later file of one path wins
		if seen[files[i].Path] {
			files = slices.Delete(files, i, i+1)
			continue
		}
		seen[files[i].Path] = true
	}
	for _, f := range files {
		file := filepath.Join(dir, f.Path)
		if err := os.MkdirAll(filepath.Dir(file), 0o755); err != nil {
			return res, err
		}
		if err := atomicfile.Write(file, []byte(f.Body), 0o644); err != nil {
			return res, err
		}
		res.Files = append(res.Files, f.Path)
	}
	if b, err := exec.Command("git", "-C", dir, "init", "--quiet").CombinedOutput(); err != nil {
		return res, fmt.Errorf("git init: %v: %s", err, strings.TrimSpace(string(b)))
	}
	if b, err := exec.Command("git", "-C", dir, "add", "-A").CombinedOutput(); err != nil {
		return res, fmt.Errorf("git add: %v: %s", err, strings.TrimSpace(string(b)))
	}
	if ident, err := ensureGitIdentity(dir); err != nil {
		return res, err
	} else if ident != "" {
		res.Note = "git has no identity on this machine, so the Cookbook commits as " + ident +
			" (git -C " + dir + " config user.name and user.email change it)"
	}
	if b, err := exec.Command("git", "-C", dir, "commit", "--quiet", "-m", "Create the Cookbook").CombinedOutput(); err == nil {
		res.Committed = true
	} else {
		res.Note = joinNotes(res.Note, "nothing committed ("+strings.TrimSpace(string(b))+"): set user.name and user.email, then commit")
	}
	return res, nil
}

// ensureGitIdentity gives the repository dir a committer identity of its own when git has none for it (`git var
// GIT_COMMITTER_IDENT` fails: no user.email, and a host name git cannot make one from): the user's name, and
// user@host as the address. It returns the identity it set, or "" when git already had one.
func ensureGitIdentity(dir string) (string, error) {
	if exec.Command("git", "-C", dir, "var", "GIT_COMMITTER_IDENT").Run() == nil {
		return "", nil
	}
	name := "vesta"
	if u, err := user.Current(); err == nil && u.Username != "" {
		name = u.Username
	}
	if b, err := exec.Command("git", "-C", dir, "config", "user.name").Output(); err == nil && strings.TrimSpace(string(b)) != "" {
		name = strings.TrimSpace(string(b))
	}
	host, err := os.Hostname()
	if err != nil || host == "" {
		host = "localhost"
	}
	email := nonNameChar.ReplaceAllString(strings.ToLower(name), "-") + "@" + host
	for _, kv := range [][2]string{{"user.name", name}, {"user.email", email}} {
		if b, err := exec.Command("git", "-C", dir, "config", kv[0], kv[1]).CombinedOutput(); err != nil {
			return "", fmt.Errorf("git config %s: %v: %s", kv[0], err, strings.TrimSpace(string(b)))
		}
	}
	return name + " <" + email + ">", nil
}

// requireEmptyDir refuses a dir that holds anything, or that is not a directory. A dir that does not exist passes.
func requireEmptyDir(dir string) error {
	entries, err := os.ReadDir(dir)
	switch {
	case errors.Is(err, fs.ErrNotExist):
		return nil
	case err != nil:
		return fmt.Errorf("cookbook init: %w", err)
	case len(entries) > 0:
		return fmt.Errorf("cookbook init: %s is not empty: init a new directory, or run vesta cookbook check on an existing Cookbook", dir)
	}
	return nil
}

// wireCookbook inserts line (`"cookbook": "<dir>"`) as the first member of the object in the host.json at path, leaving
// the rest of the file as it is. It reports whether it wrote the file; when it did not, why says so (no file, or a
// cookbook already named). A file that is not a JSON object is an error: the Host cannot start with it anyway.
func wireCookbook(path, line string) (set bool, why string, err error) {
	b, err := os.ReadFile(path)
	if errors.Is(err, fs.ErrNotExist) {
		return false, path + " does not exist yet", nil
	}
	if err != nil {
		return false, "", err
	}
	var members map[string]json.RawMessage
	if err := json.Unmarshal(b, &members); err != nil {
		return false, "", fmt.Errorf("%s: %w: fix it, then add %s", path, err, line)
	}
	if raw, ok := members["cookbook"]; ok {
		var current string
		if json.Unmarshal(raw, &current) != nil || current != "" {
			return false, fmt.Sprintf("%s already names a cookbook (%s)", path, raw), nil
		}
		return false, path + ` has an empty "cookbook"; replace it`, nil
	}
	text := string(b)
	open := strings.Index(text, "{")
	head, tail := text[:open+1], text[open+1:]
	if rest := strings.TrimLeft(tail, " \t\r\n"); strings.HasPrefix(rest, "}") {
		text = head + "\n  " + line + "\n" + rest
	} else {
		text = head + "\n  " + line + "," + tail
	}
	if err := atomicfile.Write(path, []byte(text), 0o644); err != nil {
		return false, "", err
	}
	return true, "", nil
}

// missingSeeds is the files of seeds that the Cookbook at dir does not have.
func missingSeeds(dir string, seeds []cookbook.SeedFile) []cookbook.SeedFile {
	var out []cookbook.SeedFile
	for _, f := range seeds {
		if _, err := os.Stat(filepath.Join(dir, f.Path)); errors.Is(err, fs.ErrNotExist) {
			out = append(out, f)
		}
	}
	return out
}

// seedPaths is the paths of files.
func seedPaths(files []cookbook.SeedFile) []string {
	out := make([]string, len(files))
	for i, f := range files {
		out[i] = f.Path
	}
	return out
}

// addSeeds writes files into the existing Cookbook at dir and commits them, and only them, with message. A Cookbook
// git cannot commit in keeps the files, which vesta serve reads at its next start.
func addSeeds(dir string, files []cookbook.SeedFile, message string) error {
	for _, f := range files {
		file := filepath.Join(dir, f.Path)
		if err := os.MkdirAll(filepath.Dir(file), 0o755); err != nil {
			return err
		}
		if err := atomicfile.Write(file, []byte(f.Body), 0o644); err != nil {
			return err
		}
	}
	args := append([]string{"-C", dir, "commit", "--quiet", "-m", message, "--"}, seedPaths(files)...)
	if b, err := exec.Command("git", append([]string{"-C", dir, "add", "--"}, seedPaths(files)...)...).CombinedOutput(); err != nil {
		return fmt.Errorf("git add: %v: %s", err, strings.TrimSpace(string(b)))
	}
	if b, err := exec.Command("git", args...).CombinedOutput(); err != nil {
		return fmt.Errorf("git commit: %v: %s", err, strings.TrimSpace(string(b)))
	}
	return nil
}
