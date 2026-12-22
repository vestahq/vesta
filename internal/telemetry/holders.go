package telemetry

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"
)

// Holder is one process that holds card memory, as nvidia-smi's process table reports it. The table lists the
// graphics clients (a desktop shell) as well as the compute ones, which `--query-compute-apps` leaves out.
type Holder struct {
	PID   int    `json:"pid"`
	Name  string `json:"name"`  // the process's name, the base of the path nvidia-smi prints
	Bytes uint64 `json:"bytes"` // card memory it holds
	// Kind is what the process does on the card: "compute", "graphics" (a desktop shell, a browser) or "compute+graphics".
	Kind string `json:"kind"`
	// Vesta is true when the process is one of a Deployment's engines or a child of one (see MarkVesta).
	Vesta bool `json:"vesta"`
}

// kinds are the words for the Type column of nvidia-smi's process table.
var kinds = map[string]string{"C": "compute", "G": "graphics", "C+G": "compute+graphics"}

// holderRE is one row of nvidia-smi's process table: `|    0   N/A  N/A   1234   G   /usr/bin/gnome-shell   16584MiB |`.
var holderRE = regexp.MustCompile(`^\|\s+(?:\d+|N/A)\s+\S+\s+\S+\s+(\d+)\s+(\S+)\s+(.+?)\s+(\d+)MiB\s*\|\s*$`)

// ParseHolders reads the process table at the end of nvidia-smi's output, largest holder first. A row that is not
// a process (the GPU table above it, a "No running processes found" line) is skipped; a process on two cards is
// summed.
func ParseHolders(out string) []Holder {
	var hs []Holder
	for _, line := range strings.Split(out, "\n") {
		m := holderRE.FindStringSubmatch(strings.TrimRight(line, "\r"))
		if m == nil {
			continue
		}
		pid, _ := strconv.Atoi(m[1])
		mib, _ := strconv.ParseUint(m[4], 10, 64)
		name := strings.Fields(m[3])[0] // the table may follow the path with its arguments
		if i := strings.LastIndex(name, "/"); i >= 0 {
			name = name[i+1:]
		}
		if i := slices.IndexFunc(hs, func(h Holder) bool { return h.PID == pid }); i >= 0 {
			hs[i].Bytes += mib << 20
			continue
		}
		hs = append(hs, Holder{PID: pid, Name: name, Bytes: mib << 20, Kind: kinds[m[2]]})
	}
	slices.SortStableFunc(hs, func(a, b Holder) int {
		switch {
		case a.Bytes > b.Bytes:
			return -1
		case a.Bytes < b.Bytes:
			return 1
		}
		return 0
	})
	return hs
}

// NvidiaHolders runs nvidia-smi once and returns the processes that hold card memory.
func NvidiaHolders(ctx context.Context) ([]Holder, error) {
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, "nvidia-smi")
	cmd.WaitDelay = 2 * time.Second
	out, err := cmd.Output()
	if err != nil {
		var ee *exec.ExitError
		if errors.As(err, &ee) && len(ee.Stderr) > 0 {
			return nil, fmt.Errorf("nvidia-smi: %w: %s", err, strings.TrimSpace(string(ee.Stderr)))
		}
		return nil, fmt.Errorf("nvidia-smi: %w", err)
	}
	hs := ParseHolders(string(out))
	NameTruncated(hs, ProcComm)
	return hs, nil
}

// NameTruncated replaces the name of each holder that nvidia-smi cut short (it prints "...rack-uuid=123" for a long
// command line) with comm's answer for its PID; a name comm cannot give stays.
func NameTruncated(hs []Holder, comm func(pid int) string) {
	for i := range hs {
		if !strings.HasPrefix(hs[i].Name, "...") {
			continue
		}
		if c := comm(hs[i].PID); c != "" {
			hs[i].Name = c
		}
	}
}

// ProcComm is the name of process pid from /proc/PID/comm, "" when it cannot be read.
func ProcComm(pid int) string {
	b, err := os.ReadFile("/proc/" + strconv.Itoa(pid) + "/comm")
	if err != nil {
		return ""
	}
	return strings.TrimSpace(string(b))
}

// MarkVesta sets Vesta on each holder that is one of roots (the engines' PIDs) or has one among its ancestors, as
// parent reports them (0 for none): an engine's worker processes hold card memory under their own PIDs.
func MarkVesta(hs []Holder, roots []int, parent func(pid int) int) {
	if len(roots) == 0 {
		return
	}
	for i := range hs {
		pid := hs[i].PID
		for depth := 0; pid > 1 && depth < 32; depth++ {
			if slices.Contains(roots, pid) {
				hs[i].Vesta = true
				break
			}
			pid = parent(pid)
		}
	}
}

// ProcParent is the parent PID of pid from /proc/PID/stat, 0 when it cannot be read (a process that is gone, a Host
// without /proc).
func ProcParent(pid int) int {
	b, err := os.ReadFile("/proc/" + strconv.Itoa(pid) + "/stat")
	if err != nil {
		return 0
	}
	// "pid (comm) S ppid ...": comm may hold spaces and parentheses, so the fields start after the last ")".
	_, rest, ok := strings.Cut(string(b[strings.LastIndexByte(string(b), ')')+1:]), " ")
	if !ok {
		return 0
	}
	f := strings.Fields(rest)
	if len(f) < 2 {
		return 0
	}
	ppid, _ := strconv.Atoi(f[1])
	return ppid
}
