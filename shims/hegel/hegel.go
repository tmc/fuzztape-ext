package hegel

import (
	"fmt"
	"math"
	"testing"

	"github.com/tmc/fuzztape"
)

type assumeAbort struct{}

// TestCase is the test context passed to generators, [Test], and stateful
// rules and invariants.
type TestCase interface {
	Assume(condition bool)
	Note(message string)
	Event(label string)
	EventValue(label string, value float64)
	Target(value float64, label string)
	Errorf(format string, args ...any)
	Fail()
	FailNow()
	Log(args ...any)
	ft() *fuzztape.T
}

// T is the test context passed to [Test] bodies. It embeds *testing.T for
// helper methods like TempDir while routing assertions and draws through
// fuzztape.
type T struct {
	*testing.T
	f          *fuzztape.T
	onNote     func(string)
	wantsTrace bool
}

func (t *T) ft() *fuzztape.T { return t.f }

// Assume rejects the current test case (or current stateful rule) if condition
// is false.
func (t *T) Assume(condition bool) {
	if !condition {
		panic(assumeAbort{})
	}
}

// Note logs message on failing/replayed inputs.
func (t *T) Note(message string) {
	if t.T != nil {
		t.T.Helper()
	}
	if t.onNote != nil {
		t.onNote(message)
	}
	t.f.Logf("%s", message)
}

// Event records a labeled event (no-op in this shim).
func (t *T) Event(label string) {}

// EventValue records a labeled numeric observation (no-op in this shim).
func (t *T) EventValue(label string, value float64) {}

// Target steers fuzztape's search toward higher values of value for label.
func (t *T) Target(value float64, label string) {
	if math.IsNaN(value) || math.IsInf(value, 0) {
		return
	}
	t.f.Target(value, label)
}

// Fatal marks the case failed and aborts it.
func (t *T) Fatal(args ...any) {
	if t.T != nil {
		t.T.Helper()
	}
	t.f.Helper()
	t.f.Fatalf("%s", fmt.Sprint(args...))
}

// Fatalf marks the case failed with a formatted message and aborts it.
func (t *T) Fatalf(format string, args ...any) {
	if t.T != nil {
		t.T.Helper()
	}
	t.f.Helper()
	t.f.Fatalf(format, args...)
}

// Error marks the case failed and aborts it (matching hegel-go semantics).
func (t *T) Error(args ...any) {
	if t.T != nil {
		t.T.Helper()
	}
	t.f.Helper()
	t.f.Fatalf("%s", fmt.Sprint(args...))
}

// Errorf marks the case failed with a formatted message and aborts it
// (matching hegel-go semantics).
func (t *T) Errorf(format string, args ...any) {
	if t.T != nil {
		t.T.Helper()
	}
	t.f.Helper()
	t.f.Fatalf(format, args...)
}

// Fail marks the case failed and aborts it (matching hegel-go semantics).
func (t *T) Fail() {
	if t.T != nil {
		t.T.Helper()
	}
	t.f.Helper()
	t.f.Fatalf("failed")
}

// FailNow marks the case failed and aborts it.
func (t *T) FailNow() {
	if t.T != nil {
		t.T.Helper()
	}
	t.f.Helper()
	t.f.Fatalf("failed")
}

// Skip rejects the current case or rule (equivalent to Assume(false)).
func (t *T) Skip(_ ...any) { t.Assume(false) }

// Skipf rejects the current case or rule (equivalent to Assume(false)).
func (t *T) Skipf(_ string, _ ...any) { t.Assume(false) }

// SkipNow rejects the current case or rule (equivalent to Assume(false)).
func (t *T) SkipNow() { t.Assume(false) }

// Log routes args through Note.
func (t *T) Log(args ...any) {
	if t.T != nil {
		t.T.Helper()
	}
	t.Note(fmt.Sprint(args...))
}

// Logf routes formatted output through Note.
func (t *T) Logf(format string, args ...any) {
	if t.T != nil {
		t.T.Helper()
	}
	t.Note(fmt.Sprintf(format, args...))
}

// Failed reports false, matching hegel-go where failures abort immediately.
func (t *T) Failed() bool { return false }

// Run is unsupported inside a property body and panics with a clear message.
func (t *T) Run(_ string, _ func(*testing.T)) bool {
	panic("hegel: t.Run is not supported inside hegel.Test")
}

// HealthCheck identifies a property test health check that can be suppressed
// with [SuppressHealthCheck].
type HealthCheck uint32

const (
	// FilterTooMuch indicates too many test cases are being filtered out via [TestCase.Assume].
	FilterTooMuch HealthCheck = 1 << iota
	// TooSlow indicates test execution is too slow.
	TooSlow
	// TestCasesTooLarge indicates generated test cases are too large.
	TestCasesTooLarge
	// LargeInitialTestCase indicates the smallest natural input is very large.
	LargeInitialTestCase
)

// String returns the canonical CLI flag name for h.
func (h HealthCheck) String() string {
	switch h {
	case FilterTooMuch:
		return "filter_too_much"
	case TooSlow:
		return "too_slow"
	case TestCasesTooLarge:
		return "test_cases_too_large"
	case LargeInitialTestCase:
		return "large_initial_test_case"
	default:
		return fmt.Sprintf("HealthCheck(%d)", uint32(h))
	}
}

// AllHealthChecks returns all health check variants.
func AllHealthChecks() []HealthCheck {
	return []HealthCheck{FilterTooMuch, TooSlow, TestCasesTooLarge, LargeInitialTestCase}
}

// Option configures [Test] and [Workload].
type Option func(*runOptions)

type runOptions struct {
	testCases   int
	seed        int64
	hasSeed     bool
	derandomize bool
	database    string
	suppressed  HealthCheck
}

// WithTestCases sets the number of test cases [Test] or [Workload] runs.
func WithTestCases(n int) Option {
	return func(o *runOptions) {
		if n > 0 {
			o.testCases = n
		}
	}
}

// WithSeed pins the PRNG seed for [Workload]; in [Test], use -fuzztape.seed=N
// in go test.
func WithSeed(seed int64) Option {
	return func(o *runOptions) {
		o.seed = seed
		o.hasSeed = true
	}
}

// WithDerandomize uses a fixed seed in [Workload]; in [Test], use
// -fuzztape.seed=name for deterministic runs.
func WithDerandomize(derandomize bool) Option {
	return func(o *runOptions) {
		o.derandomize = derandomize
	}
}

// WithDatabase is accepted for source and CLI compatibility.
func WithDatabase(path string) Option {
	return func(o *runOptions) {
		o.database = path
	}
}

// SuppressHealthCheck disables the named health checks for this run.
func SuppressHealthCheck(checks ...HealthCheck) Option {
	return func(o *runOptions) {
		for _, hc := range checks {
			o.suppressed |= hc
		}
	}
}

// Test runs fn as a property test using fuzztape's engine, shrinking any
// failure to a minimal input and persisting seeds to testdata/fuzz.
func Test(t *testing.T, fn func(*T), opts ...Option) {
	t.Helper()
	cfg := runOptions{testCases: 100}
	for _, opt := range opts {
		if opt != nil {
			opt(&cfg)
		}
	}
	m := fuzztape.Machine[struct{}]{
		Init: func(*fuzztape.T) struct{} { return struct{}{} },
		Ops: []fuzztape.Op[struct{}]{
			{
				Name: "prop",
				Apply: func(ft *fuzztape.T, _ struct{}) {
					ht := &T{T: t, f: ft}
					aborted := false
					func() {
						defer func() {
							if r := recover(); r != nil {
								if _, ok := r.(assumeAbort); ok {
									aborted = true
									return
								}
								panic(r)
							}
						}()
						fn(ht)
					}()
					if aborted {
						ft.Rejectf("assumption failed")
					}
				},
			},
		},
		MaxOps: 1,
		Health: fuzztape.Health{
			MaxRejected:    -1,
			MaxRejectedOps: -1,
			MaxOverrun:     -1,
		},
	}
	m.Run(t, cfg.testCases)
}
