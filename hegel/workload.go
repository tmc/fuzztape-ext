package hegel

import (
	"crypto/rand"
	"encoding/binary"
	"errors"
	"flag"
	"fmt"
	"io"
	"math"
	mathrand "math/rand/v2"
	"os"
	"strconv"
	"strings"

	"github.com/tmc/fuzztape"
)

// Test seams for observing exit code and output from Workload.
var (
	workloadExit             = os.Exit
	workloadStdout io.Writer = os.Stdout
	workloadStderr io.Writer = os.Stderr
)

const workloadTapeSize = 32 << 10

// Workload runs a property test as a standalone CLI binary, parsing flags
// from [os.Args].
//
// Runs unbounded unless overridden via an option or --test-cases flag.
// Flags override options.
func Workload(fn func(TestCase), opts ...Option) {
	err := workload(os.Args, workloadStdout, workloadStderr, fn, opts)
	if err == nil {
		return
	}
	fmt.Fprintln(workloadStderr, "Error:", err)
	workloadExit(1)
}

func workload(args []string, stdout, stderr io.Writer, fn func(TestCase), opts []Option) error {
	prog := "workload"
	var flagArgs []string
	if len(args) > 0 {
		prog = args[0]
		flagArgs = args[1:]
	}
	fs := flag.NewFlagSet(prog, flag.ContinueOnError)
	fs.SetOutput(stderr)

	fs.Var(&testCasesFlag{}, "test-cases", "maximum `number` of test cases to run")
	fs.Var(&derandomizeFlag{}, "derandomize", "use a fixed seed for reproducible runs")
	fs.Var(&seedFlag{}, "seed", "explicit `int64` seed for reproducible runs")
	fs.Var(&databaseFlag{}, "database", "example database `path`; empty string disables persistence")
	fs.Var(&suppressHealthCheckFlag{}, "suppress-health-check", "`name` of health check to suppress (repeatable)")

	if err := fs.Parse(flagArgs); errors.Is(err, flag.ErrHelp) {
		return nil
	} else if err != nil {
		return err
	}

	cfg := runOptions{testCases: math.MaxInt}
	for _, opt := range opts {
		if opt != nil {
			opt(&cfg)
		}
	}
	fs.Visit(func(f *flag.Flag) {
		if ov, ok := f.Value.(optionValue); ok {
			if opt := ov.Option(); opt != nil {
				opt(&cfg)
			}
		}
	})

	return runWorkload(stdout, fn, cfg)
}

func runWorkload(stdout io.Writer, fn func(TestCase), cfg runOptions) error {
	var notes []string
	captureNotes := false

	m := fuzztape.Machine[struct{}]{
		Init: func(*fuzztape.T) struct{} { return struct{}{} },
		Ops: []fuzztape.Op[struct{}]{
			{
				Name: "workload",
				Apply: func(ft *fuzztape.T, _ struct{}) {
					ht := &T{f: ft, wantsTrace: captureNotes}
					if captureNotes {
						ht.onNote = func(msg string) {
							notes = append(notes, msg)
						}
					}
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

	rng := workloadRNG(cfg)
	buf := make([]byte, workloadTapeSize)

	for i := 0; i < cfg.testCases; i++ {
		fillRandomBytes(rng, buf)
		res := m.Exec(buf)
		if res.Failure == nil {
			continue
		}
		failing := append([]byte(nil), buf...)
		shrunk := shrinkWorkloadInput(m, failing)

		notes = nil
		captureNotes = true
		finalRes := m.Exec(shrunk)
		captureNotes = false

		failMsg := res.Failure.Error()
		if finalRes.Failure != nil {
			failMsg = finalRes.Failure.Error()
		}
		for _, n := range notes {
			fmt.Fprintln(stdout, n)
		}
		fmt.Fprintf(stdout, "Falsifying example: %s\n", failMsg)
		fmt.Fprintf(stdout, "Repro tape: %x\n", shrunk)
		return fmt.Errorf("property test failed: %s", failMsg)
	}
	return nil
}

func workloadRNG(cfg runOptions) *mathrand.Rand {
	if cfg.hasSeed {
		return mathrand.New(mathrand.NewPCG(uint64(cfg.seed), 0x9e3779b97f4a7c15))
	}
	if cfg.derandomize {
		return mathrand.New(mathrand.NewPCG(1, 0x9e3779b97f4a7c15))
	}
	var seed [16]byte
	_, _ = rand.Read(seed[:])
	s1 := binary.LittleEndian.Uint64(seed[:8])
	s2 := binary.LittleEndian.Uint64(seed[8:])
	return mathrand.New(mathrand.NewPCG(s1, s2))
}

func fillRandomBytes(rng *mathrand.Rand, dst []byte) {
	i := 0
	for ; i+8 <= len(dst); i += 8 {
		binary.LittleEndian.PutUint64(dst[i:], rng.Uint64())
	}
	if i < len(dst) {
		v := rng.Uint64()
		for ; i < len(dst); i++ {
			dst[i] = byte(v)
			v >>= 8
		}
	}
}

// shrinkWorkloadInput performs a bounded prefix and byte-level reduction of a
// failing tape without needing a *testing.T.
func shrinkWorkloadInput(m fuzztape.Machine[struct{}], data []byte) []byte {
	best := append([]byte(nil), data...)
	fails := func(candidate []byte) bool {
		return m.Exec(candidate).Failure != nil
	}

	// Binary search for shortest failing prefix.
	lo, hi := 0, len(best)
	for lo < hi {
		mid := lo + (hi-lo)/2
		if fails(best[:mid]) {
			hi = mid
		} else {
			lo = mid + 1
		}
	}
	best = append([]byte(nil), best[:hi]...)

	// Try zeroing or reducing individual bytes (capped for fast return).
	attempts := 0
	const maxAttempts = 256
	for i := 0; i < len(best) && attempts < maxAttempts; i++ {
		if best[i] == 0 {
			continue
		}
		orig := best[i]
		best[i] = 0
		attempts++
		if fails(best) {
			continue
		}
		best[i] = orig
	}
	return best
}

type optionValue interface {
	flag.Value
	Option() Option
}

type testCasesFlag struct {
	n int
}

func (f *testCasesFlag) String() string { return strconv.Itoa(f.n) }

func (f *testCasesFlag) Set(s string) error {
	n, err := strconv.Atoi(s)
	if err != nil {
		return err
	}
	f.n = n
	return nil
}

func (f *testCasesFlag) Option() Option { return WithTestCases(f.n) }

type derandomizeFlag struct {
	derandomize bool
}

func (f *derandomizeFlag) String() string { return strconv.FormatBool(f.derandomize) }

func (f *derandomizeFlag) Set(s string) error {
	b, err := strconv.ParseBool(s)
	if err != nil {
		return err
	}
	f.derandomize = b
	return nil
}

func (f *derandomizeFlag) IsBoolFlag() bool { return true }
func (f *derandomizeFlag) Option() Option   { return WithDerandomize(f.derandomize) }

type seedFlag struct {
	seed int64
	set  bool
}

func (f *seedFlag) String() string {
	if !f.set {
		return ""
	}
	return strconv.FormatInt(f.seed, 10)
}

func (f *seedFlag) Set(s string) error {
	v, err := strconv.ParseInt(s, 10, 64)
	if err != nil {
		return err
	}
	f.seed = v
	f.set = true
	return nil
}

func (f *seedFlag) Option() Option {
	if !f.set {
		return nil
	}
	return WithSeed(f.seed)
}

type databaseFlag struct {
	path string
}

func (f *databaseFlag) String() string     { return f.path }
func (f *databaseFlag) Set(s string) error { f.path = s; return nil }
func (f *databaseFlag) Option() Option     { return WithDatabase(f.path) }

type suppressHealthCheckFlag struct {
	checks []HealthCheck
}

func (f *suppressHealthCheckFlag) String() string {
	names := make([]string, len(f.checks))
	for i, hc := range f.checks {
		names[i] = hc.String()
	}
	return strings.Join(names, ",")
}

func (f *suppressHealthCheckFlag) Set(s string) error {
	hc, err := parseHealthCheck(s)
	if err != nil {
		return err
	}
	f.checks = append(f.checks, hc)
	return nil
}

func (f *suppressHealthCheckFlag) Option() Option { return SuppressHealthCheck(f.checks...) }

func parseHealthCheck(name string) (HealthCheck, error) {
	for _, hc := range AllHealthChecks() {
		if hc.String() == name {
			return hc, nil
		}
	}
	return 0, fmt.Errorf("unknown health check %q", name)
}
