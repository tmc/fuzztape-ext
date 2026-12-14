//go:build darwin

package macostest_test

import (
	"fmt"
	"os"
	"os/exec"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/tmc/fuzztape-ext/macostest"
)

func TestMacOSMetrics(t *testing.T) {
	if testing.Short() {
		t.Skip("skipping macOS metrics GUI test in short mode")
	}
	if os.Getenv("MACOSTEST_METRICS") != "1" {
		t.Skip("set MACOSTEST_METRICS=1 to run multi-seed shrink and determinism metrics")
	}
	if !macostest.Trusted() {
		t.Skip("macOS Accessibility permission not granted")
	}
	exe, err := os.Executable()
	if err != nil {
		t.Fatalf("os.Executable: %v", err)
	}

	// 1. Determinism: 3 runs of identical seed on lock-leak.
	outcomes := make(map[string]int)
	for range 3 {
		cmd := exec.Command(exe, "-test.v", "-test.run=^TestPlantedBugChild$", "-fuzztape.seed=42")
		cmd.Env = append(os.Environ(), "MACOSTEST_RUN_BUG=lock-leak")
		out, _ := cmd.CombinedOutput()
		tok := parseReplayToken(string(out))
		outcomes[tok]++
	}
	t.Logf("determinism (lock-leak seed=42, 3 runs): distinct_outcomes=%d tokens=%v", len(outcomes), outcomes)
	if len(outcomes) != 1 {
		t.Errorf("expected 1 distinct outcome, got %d: %v", len(outcomes), outcomes)
	}

	// 2. Multi-seed detection rate, shrunk length, and wall time across all 3 planted bugs.
	seeds := []int{1, 2, 3}
	for _, bug := range []string{"overflow-skip", "lock-leak", "reset-stale"} {
		t.Run(bug, func(t *testing.T) {
			var lens []int
			var totalWall time.Duration
			detected := 0
			for _, seed := range seeds {
				start := time.Now()
				cmd := exec.Command(exe, "-test.v", "-test.run=^TestPlantedBugChild$", fmt.Sprintf("-fuzztape.seed=%d", seed))
				cmd.Env = append(os.Environ(), "MACOSTEST_RUN_BUG="+bug)
				out, err := cmd.CombinedOutput()
				totalWall += time.Since(start)
				if err != nil {
					if n, ok := parseOpCount(string(out)); ok {
						detected++
						lens = append(lens, n)
					}
				}
			}
			median := 0
			if len(lens) > 0 {
				sorted := append([]int(nil), lens...)
				slices.Sort(sorted)
				median = sorted[len(sorted)/2]
			}
			t.Logf("%s: detected=%d/%d median_shrunk_ops=%d lens=%v avg_wall=%v",
				bug, detected, len(seeds), median, lens, totalWall/time.Duration(len(seeds)))
			if detected != len(seeds) {
				t.Errorf("%s: detected %d/%d", bug, detected, len(seeds))
			}
		})
	}
}

func parseReplayToken(out string) string {
	for _, line := range strings.Split(out, "\n") {
		if idx := strings.Index(line, "-fuzztape.replay="); idx >= 0 {
			return strings.TrimSpace(line[idx+len("-fuzztape.replay="):])
		}
	}
	return "<none>"
}

func parseOpCount(out string) (int, bool) {
	for _, line := range strings.Split(out, "\n") {
		const marker = "fuzztape: op sequence ("
		if idx := strings.Index(line, marker); idx >= 0 {
			rest := line[idx+len(marker):]
			var n int
			if _, err := fmt.Sscanf(rest, "%d ops):", &n); err == nil {
				return n, true
			}
		}
	}
	return 0, false
}
