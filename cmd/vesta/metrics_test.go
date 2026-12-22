package main

import (
	"bytes"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/vestahq/vesta/internal/control"
	"github.com/vestahq/vesta/internal/deploy"
	"github.com/vestahq/vesta/internal/telemetry"
)

func testMetrics() control.MetricsReply {
	deployment := deploy.Status{
		Name:   "coder-3d",
		Recipe: "rtx-5090-32gb/coder-3d.llama.cpp.64k",
		Alias:  "coder-3d",
		State:  deploy.Ready,
		Since:  time.Date(2026, 12, 7, 2, 0, 0, 0, time.UTC),
		Served: "qwen4",
	}
	sample := telemetry.Sample{
		At:         time.Date(2026, 12, 7, 3, 0, 0, 0, time.UTC),
		Deployment: "coder-3d",
		VRAMUsed:   30 << 30,
		VRAMTotal:  48 << 30,
		UtilPct:    62,
		PowerW:     310,
		TempC:      54,
		RAMUsed:    31 << 30,
		RAMTotal:   48 << 30,
	}
	return control.MetricsReply{
		Host:        "alpaca",
		Now:         time.Date(2026, 12, 7, 3, 0, 0, 0, time.UTC),
		Deployment:  &deployment,
		Sample:      &sample,
		Claims:      []string{"gaming"},
		Held:        true,
		GPULost:     []string{"0000:01:00.0"},
		GPUUnusable: "NVML does not start: reboot, or reload the nvidia module",
		Aliases:     []string{"coder-3d", "inkling"},
		Speeds: map[string]telemetry.Speed{
			"rtx-5090-32gb/coder-3d.llama.cpp.64k": {
				Runs:       128,
				DecodeTPS:  171.5,
				PrefillTPS: 98,
				TTFTMS:     340,
				Last:       time.Date(2026, 12, 7, 2, 55, 0, 0, time.UTC),
				PeakVRAM:   31 << 30,
			},
		},
		Window: "24h",
	}
}

func TestPrintMetricsShowsHostDeploymentSampleAndSpeeds(t *testing.T) {
	var out bytes.Buffer
	printMetrics(&out, testMetrics())
	got := out.String()
	for _, want := range []string{
		"alpaca",
		"deployment coder-3d",
		"ready",
		"serving qwen4",
		"VRAM 30.0 GiB / 48.0 GiB (62%)",
		"util 62%",
		"RAM 31.0 GiB / 48.0 GiB",
		"gpu-lost: 0000:01:00.0",
		"gpu-unusable: NVML does not start: reboot, or reload the nvidia module",
		"claims: gaming",
		"held: true",
		"aliases: coder-3d inkling",
		"speeds (since 24h):",
		"coder-3d.llama.cpp.64k",
		"128 runs",
		"decode 172 tok/s",
		"prefill 98 tok/s",
		"ttft 340 ms",
		"peak 31.0 GiB",
	} {
		if !strings.Contains(got, want) {
			t.Errorf("printMetrics output missing %q:\n%s", want, got)
		}
	}
}

func TestPrintMetricsEmptyHostShowsNone(t *testing.T) {
	var out bytes.Buffer
	printMetrics(&out, control.MetricsReply{
		Host:    "alpaca",
		Now:     time.Date(2026, 12, 7, 3, 0, 0, 0, time.UTC),
		Claims:  []string{},
		GPULost: []string{},
		Aliases: []string{},
		Speeds:  map[string]telemetry.Speed{},
		Window:  "24h",
	})
	got := out.String()
	for _, want := range []string{"deployment none", "sample unavailable (no sample in the last 2 minutes): run vesta doctor", "claims: (none)", "held: false", "speeds", "(no measured answers"} {
		if !strings.Contains(got, want) {
			t.Errorf("printMetrics output missing %q:\n%s", want, got)
		}
	}
}

func TestRunMetricsRequiresSinceFlag(t *testing.T) {
	if err := runMetrics([]string{"--nonsense"}, &bytes.Buffer{}); !errors.Is(err, errUsage) {
		t.Fatalf("runMetrics(--nonsense) = %v, want errUsage", err)
	}
}

func TestRunMetricsRejectsBareSinceFlag(t *testing.T) {
	// --since is the only valid flag; a bare one with no value is a usage error.
	if err := runMetrics([]string{"--since"}, &bytes.Buffer{}); !errors.Is(err, errUsage) {
		t.Fatalf("runMetrics(--since) = %v, want errUsage", err)
	}
}

func TestPrintMetricsSaysWhenTheCardIsShared(t *testing.T) {
	m := testMetrics()
	m.Loaded = []deploy.Status{{Name: "coder-3d", Alias: "coder-3d"}, {Name: "inkling", Alias: "inkling"}}
	for id, sp := range m.Speeds {
		sp.SharedRuns, sp.SharedDecodeTPS = 3, 41
		m.Speeds[id] = sp
	}
	var out bytes.Buffer
	printMetrics(&out, m)
	for _, want := range []string{"shared card, loaded together: coder-3d, inkling", "3 runs on a shared card  decode 41 tok/s"} {
		if !strings.Contains(out.String(), want) {
			t.Errorf("output missing %q:\n%s", want, out.String())
		}
	}
}

func TestPrintMetricsListsWhoHoldsTheCardOutsideVesta(t *testing.T) {
	var out strings.Builder
	printVRAMUsers(&out, &control.VRAMUsers{
		Others:    []telemetry.Holder{{PID: 2214, Name: "gnome-shell", Bytes: 7600 << 20, Kind: "graphics"}},
		Rest:      300 << 20,
		RestCount: 4,
	}, "VRAM")
	got := out.String()
	for _, want := range []string{"VRAM held outside Vesta:", "gnome-shell", "7.4 GiB", "graphics", "pid 2214", "4 more", "300.0 MiB"} {
		if !strings.Contains(got, want) {
			t.Errorf("output missing %q:\n%s", want, got)
		}
	}
	out.Reset()
	printVRAMUsers(&out, nil, "VRAM")
	printVRAMUsers(&out, &control.VRAMUsers{Others: []telemetry.Holder{}}, "VRAM")
	if out.Len() != 0 {
		t.Errorf("a Host that cannot say printed %q", out.String())
	}
}
