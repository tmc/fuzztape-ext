package suitehealth_test

import (
	"context"
	"os"
	"path/filepath"
	"runtime"
	"testing"

	"github.com/tmc/fuzztape-ext/suitehealth"
)

// TestFalsePositivesStdlibBase64 independently re-measures suitehealth's
// false-positive rate (R=3) on Go's standard library encoding/base64 package.
func TestFalsePositivesStdlibBase64(t *testing.T) {
	if testing.Short() {
		t.Skip("skipping stdlib base64 false-positive re-measurement in -short mode")
	}
	goroot := runtime.GOROOT()
	base64Dir := filepath.Join(goroot, "src", "encoding", "base64")
	if _, err := os.Stat(base64Dir); err != nil {
		t.Skipf("stdlib encoding/base64 source not found at %s: %v", base64Dir, err)
	}

	rep, err := suitehealth.CheckPackage(context.Background(), "encoding/base64", suitehealth.Options{
		Dir:  filepath.Join(goroot, "src"),
		Runs: 3,
	})
	if err != nil {
		t.Fatalf("CheckPackage(encoding/base64): %v", err)
	}
	t.Logf("encoding/base64 (R=%d): tests=%d flaky=%d overlap_only=%d total_time=%v",
		rep.Runs, len(rep.Tests), rep.FlakyCount, rep.OverlapOnlyCount, rep.TotalTime)
	for _, ts := range rep.Tests {
		if ts.Flaky {
			t.Errorf("false positive flaky test in encoding/base64: %s (flaky_blocks=%d)", ts.Name, len(ts.FlakyBlocks))
		}
	}
}
