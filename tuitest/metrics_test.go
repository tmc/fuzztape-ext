package tuitest_test

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"os"
	"os/exec"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/tmc/fuzztape"
	"github.com/tmc/fuzztape-exp/tuitest"
)

// TestShrinkChild is invoked as a subprocess by TestPlantedBugsShrinkMetrics
// so each seed runs in a clean temp directory with zero stray corpus files.
func TestShrinkChild(t *testing.T) {
	bug := os.Getenv("FUZZTAPE_TUI_SHRINK_BUG")
	if bug == "" {
		t.Skip("child helper for TestPlantedBugsShrinkMetrics")
	}
	t.Chdir(t.TempDir())
	helperMachine(bug).Run(t, 40)
}

func TestPlantedBugsShrinkMetrics(t *testing.T) {
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	opsRE := regexp.MustCompile(`op sequence \((\d+) ops\):`)
	tokenRE := regexp.MustCompile(`-fuzztape\.replay=ft1_[A-Za-z0-9_-]+`)

	for _, tc := range []struct {
		bug     string
		wantOp  string
		wantMsg string
	}{
		{"resize-corrupt", "resize-roundtrip", `expected "> alpha"`},
		{"modal-leak", "help-roundtrip", "help modal leaked"},
		{"filter-stale", "filter-cancel", `item "alpha" missing`},
	} {
		t.Run(tc.bug, func(t *testing.T) {
			const seeds = 5
			detected := 0
			var shrunkLens []int
			var totalWall time.Duration
			for s := 1; s <= seeds; s++ {
				start := time.Now()
				cmd := exec.Command(exe, "-test.run=^TestShrinkChild$", "-test.v", fmt.Sprintf("-fuzztape.seed=%d", s))
				cmd.Env = append(os.Environ(), "FUZZTAPE_TUI_SHRINK_BUG="+tc.bug)
				outBytes, err := cmd.CombinedOutput()
				totalWall += time.Since(start)
				out := string(outBytes)
				if err == nil {
					continue
				}
				if !strings.Contains(out, tc.wantMsg) {
					t.Errorf("seed %d failed with unexpected message:\n%s", s, out)
					continue
				}
				if !tokenRE.MatchString(out) {
					t.Errorf("seed %d missing ft1_ replay token:\n%s", s, out)
				}
				m := opsRE.FindStringSubmatch(out)
				if m == nil {
					t.Errorf("seed %d missing ops summary:\n%s", s, out)
					continue
				}
				nOps, _ := strconv.Atoi(m[1])
				shrunkLens = append(shrunkLens, nOps)
				detected++
			}
			if detected != seeds {
				t.Fatalf("%s: detected %d/%d seeds", tc.bug, detected, seeds)
			}
			slices.Sort(shrunkLens)
			median := shrunkLens[len(shrunkLens)/2]
			t.Logf("%s: detected=%d/%d median_shrunk_ops=%d lens=%v avg_wall=%v",
				tc.bug, detected, seeds, median, shrunkLens, totalWall/seeds)
			if median > 2 {
				t.Fatalf("%s: median shrunk length = %d, want <= 2", tc.bug, median)
			}
		})
	}
}

func TestDeterminism(t *testing.T) {
	const runs = 10
	m := helperMachine("")
	// Fixed deterministic tape exercising all 5 ops.
	tape := []byte{0, 1, 2, 3, 4, 0, 1, 2, 3, 4, 1, 0}

	outcomes := make(map[string]int)
	for range runs {
		var h = sha256.New()
		m2 := m
		origCheck := m2.Check
		m2.Check = func(ft *fuzztape.T, s *helperState) {
			fmt.Fprintf(h, "%s\n---\n", s.tm.Screen())
			origCheck(ft, s)
		}
		res := m2.Exec(tape)
		if res.Failure != nil {
			t.Fatalf("clean machine failed: %v", res.Failure)
		}
		for _, rec := range res.Records {
			fmt.Fprintf(h, "%s:%s\n", rec.Name, rec.Outcome)
		}
		outcomes[hex.EncodeToString(h.Sum(nil))]++
	}
	t.Logf("determinism: runs=%d distinct_outcomes=%d", runs, len(outcomes))
	if len(outcomes) != 1 {
		t.Fatalf("nondeterministic: %d distinct outcomes across %d runs", len(outcomes), runs)
	}
}

func BenchmarkReset(b *testing.B) {
	exe, err := os.Executable()
	if err != nil {
		b.Fatal(err)
	}
	cfg := tuitest.Config{
		Cols: 80,
		Rows: 24,
		Env:  []string{"FUZZTAPE_TUI_HELPER=1"},
	}
	b.ResetTimer()
	for b.Loop() {
		tm, err := tuitest.Start(context.Background(), cfg, exe)
		if err != nil {
			b.Fatal(err)
		}
		_ = tm.Close()
	}
}
