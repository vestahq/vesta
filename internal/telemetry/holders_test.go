package telemetry

import (
	"os"
	"testing"
)

const smiTable = `Thu Dec 18 10:00:00 2026
+-----------------------------------------------------------------------------------------+
| NVIDIA-SMI 580.95.05              Driver Version: 580.95.05      CUDA Version: 13.0     |
|=========================================+========================+======================|
|   0  NVIDIA GeForce RTX 5090        Off |   00000000:01:00.0  On |                  N/A |
| 30%   45C    P2             95W /  575W |   17000MiB /  32607MiB |     12%      Default |
+-----------------------------------------------------------------------------------------+

+-----------------------------------------------------------------------------------------+
| Processes:                                                                              |
|  GPU   GI   CI              PID   Type   Process name                        GPU Memory |
|        ID   ID                                                                Usage      |
|=========================================================================================|
|    0   N/A  N/A            2214      G   /usr/bin/gnome-shell                    16584MiB |
|    0   N/A  N/A            4310      G   ...irefox/firefox --type=renderer          256MiB |
|    0   N/A  N/A            9001    C+G   /usr/bin/llama-server                    8192MiB |
|    1   N/A  N/A            4310      G   /usr/lib/firefox/firefox                    64MiB |
+-----------------------------------------------------------------------------------------+
`

func TestParseHoldersReadsTheProcessTableLargestFirst(t *testing.T) {
	got := ParseHolders(smiTable)
	if len(got) != 3 {
		t.Fatalf("%d holders %+v, want 3", len(got), got)
	}
	want := []Holder{
		{PID: 2214, Name: "gnome-shell", Bytes: 16584 << 20, Kind: "graphics"},
		{PID: 9001, Name: "llama-server", Bytes: 8192 << 20, Kind: "compute+graphics"},
		{PID: 4310, Name: "firefox", Bytes: 320 << 20, Kind: "graphics"},
	}
	for i, w := range want {
		if got[i] != w {
			t.Errorf("holder %d = %+v, want %+v", i, got[i], w)
		}
	}
}

func TestParseHoldersWithNoProcesses(t *testing.T) {
	out := "| Processes:\n|  No running processes found                                                             |\n"
	if got := ParseHolders(out); len(got) != 0 {
		t.Fatalf("holders %+v, want none", got)
	}
}

// An engine's worker processes hold card memory under their own PIDs: they are Vesta's, a desktop shell is not.
func TestMarkVestaFollowsParentsToTheEngine(t *testing.T) {
	parents := map[int]int{9100: 9050, 9050: 9001, 9001: 1, 2214: 1}
	hs := []Holder{{PID: 9001}, {PID: 9100}, {PID: 2214}, {PID: 777}}
	MarkVesta(hs, []int{9001}, func(pid int) int { return parents[pid] })
	got := []bool{hs[0].Vesta, hs[1].Vesta, hs[2].Vesta, hs[3].Vesta}
	want := []bool{true, true, false, false}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("Vesta flags %v, want %v", got, want)
		}
	}
}

func TestProcParentReadsThisProcessesParent(t *testing.T) {
	if _, err := os.Stat("/proc/self/stat"); err != nil {
		t.Skip("no /proc")
	}
	if got := ProcParent(os.Getpid()); got != os.Getppid() {
		t.Fatalf("ProcParent = %d, want %d", got, os.Getppid())
	}
	if got := ProcParent(1 << 30); got != 0 {
		t.Fatalf("ProcParent of no process = %d, want 0", got)
	}
}

func TestNameTruncatedUsesTheProcessNameForACutOffOne(t *testing.T) {
	hs := []Holder{{PID: 1, Name: "...rack-uuid=3190708988185955192"}, {PID: 2, Name: "gnome-shell"}, {PID: 3, Name: "...gone"}}
	NameTruncated(hs, func(pid int) string { return map[int]string{1: "chrome", 2: "wrong"}[pid] })
	if hs[0].Name != "chrome" || hs[1].Name != "gnome-shell" || hs[2].Name != "...gone" {
		t.Fatalf("names %q %q %q", hs[0].Name, hs[1].Name, hs[2].Name)
	}
}
