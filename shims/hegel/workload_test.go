package hegel

import (
	"bytes"
	"strings"
	"testing"
)

func TestHealthCheckNamesRoundTrip(t *testing.T) {
	all := AllHealthChecks()
	if len(all) != 4 {
		t.Fatalf("AllHealthChecks: got %d, want 4", len(all))
	}
	for _, hc := range all {
		got, err := parseHealthCheck(hc.String())
		if err != nil {
			t.Errorf("parseHealthCheck(%q): %v", hc.String(), err)
			continue
		}
		if got != hc {
			t.Errorf("parseHealthCheck(%q) = %v, want %v", hc.String(), got, hc)
		}
	}
	if _, err := parseHealthCheck("bogus"); err == nil {
		t.Error("expected error for unknown health check")
	}
}

func TestWorkloadPassAndFlags(t *testing.T) {
	var stdout, stderr bytes.Buffer
	runs := 0
	err := workload(
		[]string{
			"example",
			"--test-cases=15",
			"--derandomize",
			"--database=",
			"--suppress-health-check=too_slow",
			"--suppress-health-check=filter_too_much",
		},
		&stdout,
		&stderr,
		func(tc TestCase) {
			runs++
			n := Draw(tc, Integers(0, 10))
			if n < 0 || n > 10 {
				tc.Errorf("out of range: %d", n)
			}
		},
		[]Option{SuppressHealthCheck(TooSlow)},
	)
	if err != nil {
		t.Fatalf("workload failed: %v (stderr=%q)", err, stderr.String())
	}
	if runs != 15 {
		t.Fatalf("runs = %d, want 15", runs)
	}
}

func TestWorkloadHelp(t *testing.T) {
	var stdout, stderr bytes.Buffer
	called := false
	err := workload(
		[]string{"example", "--help"},
		&stdout,
		&stderr,
		func(TestCase) { called = true },
		nil,
	)
	if err != nil {
		t.Fatalf("workload --help returned error: %v", err)
	}
	if called {
		t.Fatal("workload --help should not run body")
	}
	if !strings.Contains(stderr.String(), "test-cases") {
		t.Errorf("expected usage in stderr, got %q", stderr.String())
	}
}

func TestWorkloadBadFlag(t *testing.T) {
	var stdout, stderr bytes.Buffer
	err := workload(
		[]string{"example", "--suppress-health-check=unknown"},
		&stdout,
		&stderr,
		func(TestCase) {},
		nil,
	)
	if err == nil {
		t.Fatal("expected error for unknown health check flag")
	}
}

func TestWorkloadCatchesAndShrinksBug(t *testing.T) {
	var stdout, stderr bytes.Buffer
	err := workload(
		[]string{"example", "--test-cases=50", "--derandomize"},
		&stdout,
		&stderr,
		func(tc TestCase) {
			x := Draw(tc, Integers(0, 100))
			tc.Note("drawn value")
			if x >= 10 {
				tc.Errorf("x too big: %d", x)
			}
		},
		nil,
	)
	if err == nil {
		t.Fatal("expected workload to fail on planted bug")
	}
	if !strings.Contains(stdout.String(), "drawn value") {
		t.Errorf("expected Note output in stdout, got %q", stdout.String())
	}
	if !strings.Contains(stdout.String(), "Falsifying example:") {
		t.Errorf("expected Falsifying example in stdout, got %q", stdout.String())
	}
}

func TestWorkloadSeedAndStatefulTrace(t *testing.T) {
	var stdout, stderr bytes.Buffer
	err := workload([]string{"prog", "--test-cases=20", "--seed=7"}, &stdout, &stderr, func(tc TestCase) {
		var c buggyTraceCounter
		RunStateful(tc, &c, WithStatefulStepCount(10))
	}, nil)
	if err == nil {
		t.Fatalf("expected failure, got nil")
	}
	out := stdout.String()
	if !strings.Contains(out, "Step 1: RuleInc") {
		t.Errorf("expected Step 1: RuleInc trace note in stdout:\n%s", out)
	}
	if !strings.Contains(out, "Repro tape:") {
		t.Errorf("expected Repro tape in stdout:\n%s", out)
	}
}

type buggyTraceCounter struct{ n int }

func (c *buggyTraceCounter) RuleInc(TestCase) { c.n++ }
func (c *buggyTraceCounter) InvariantSmall(tc TestCase) {
	if c.n >= 2 {
		tc.Errorf("reached %d", c.n)
	}
}
