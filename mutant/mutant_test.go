package mutant

import (
	"bytes"
	"fmt"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/tmc/fuzztape"
)

// counter is a system under test: a counter with an increment that a
// plant can break.
type counter struct {
	n, model int
	step     int // what inc adds; 1 when correct
}

// machine returns a machine over a counter whose inc adds step, checked
// against a model when compare is set and otherwise only for n >= 0.
func machine(step int, compare bool) fuzztape.Machine[*counter] {
	return fuzztape.Machine[*counter]{
		Init: func(*fuzztape.T) *counter { return &counter{step: step} },
		Ops: []fuzztape.Op[*counter]{
			{Name: "inc", Apply: func(t *fuzztape.T, c *counter) { c.n += c.step; c.model++ }},
			{Name: "dec", When: func(c *counter) bool { return c.model > 0 },
				Apply: func(t *fuzztape.T, c *counter) { c.n--; c.model-- }},
		},
		Check: func(t *fuzztape.T, c *counter) {
			if compare && c.n != c.model {
				t.Fatalf("n = %d, model %d", c.n, c.model)
			}
			if c.n < 0 {
				t.Fatalf("n = %d", c.n)
			}
		},
	}
}

type fakeTB struct {
	testing.TB
	log    bytes.Buffer
	errors []string
	fatal  bool
}

func (f *fakeTB) Helper() {}
func (f *fakeTB) Logf(format string, args ...any) {
	fmt.Fprintf(&f.log, format+"\n", args...)
}
func (f *fakeTB) Errorf(format string, args ...any) {
	f.errors = append(f.errors, fmt.Sprintf(format, args...))
}
func (f *fakeTB) Fatalf(format string, args ...any) {
	f.Errorf(format, args...)
	f.fatal = true
	runtime.Goexit()
}

func require(m fuzztape.Machine[*counter], plants ...Plant[*counter]) *fakeTB {
	f := new(fakeTB)
	done := make(chan struct{})
	go func() {
		defer close(done)
		Require(f, m, 200, 1, plants...)
	}()
	<-done
	return f
}

func TestRequire(t *testing.T) {
	doubles := Plant[*counter]{Name: "inc adds 2", Machine: machine(2, true)}
	weakDoubles := Plant[*counter]{Name: "inc adds 2", Machine: machine(2, false)}
	for _, tt := range []struct {
		name   string
		m      fuzztape.Machine[*counter]
		plants []Plant[*counter]
		errors []string // substrings, one per error
		fatal  bool
	}{
		{"caught", machine(1, true), []Plant[*counter]{doubles}, nil, false},
		{"weakProperty", machine(1, false), []Plant[*counter]{weakDoubles}, []string{`"inc adds 2" survived 200 inputs`}, false},
		{"oneOfTwo", machine(1, true), []Plant[*counter]{doubles, {Name: "inc adds 0", Machine: machine(0, true)}}, nil, false},
		{"baseFails", machine(2, true), []Plant[*counter]{doubles}, []string{"the machine as written fails"}, true},
	} {
		t.Run(tt.name, func(t *testing.T) {
			f := require(tt.m, tt.plants...)
			if len(f.errors) != len(tt.errors) || f.fatal != tt.fatal {
				t.Fatalf("errors %q, fatal %v; want %d errors, fatal %v", f.errors, f.fatal, len(tt.errors), tt.fatal)
			}
			for i, want := range tt.errors {
				if !strings.Contains(f.errors[i], want) {
					t.Errorf("error %d = %q, want it to contain %q", i, f.errors[i], want)
				}
			}
			if len(tt.errors) == 0 && !strings.Contains(f.log.String(), "caught after") {
				t.Errorf("log lacks the inputs each plant took:\n%s", f.log.String())
			}
		})
	}
}

func TestCatchDeterministic(t *testing.T) {
	a, ra, oka := Catch(machine(2, true), 50, 7)
	b, rb, okb := Catch(machine(2, true), 50, 7)
	if !oka || !okb || !bytes.Equal(a, b) || ra.Failure.Message != rb.Failure.Message {
		t.Fatalf("Catch with one seed differed: %x %v / %x %v", a, ra.Failure, b, rb.Failure)
	}
	if _, _, ok := Catch(machine(1, true), 50, 7); ok {
		t.Fatal("Catch failed a correct machine")
	}
}

// TestRequireBubble checks that Require runs a machine that sets Bubble
// in a bubble. Its op tells by the clock, which a bubble starts at
// midnight UTC on 2000-01-01; the plant fails everywhere.
func TestRequireBubble(t *testing.T) {
	inBubble := fuzztape.Op[*int]{Name: "check clock", Apply: func(t *fuzztape.T, _ *int) {
		if time.Now().UTC().Year() != 2000 {
			t.Errorf("not in a bubble: the time is %v", time.Now())
		}
	}}
	broken := fuzztape.Op[*int]{Name: "fail", Apply: func(t *fuzztape.T, _ *int) { t.Errorf("planted") }}
	machine := func(op fuzztape.Op[*int]) fuzztape.Machine[*int] {
		return fuzztape.Machine[*int]{
			Bubble: true,
			Init:   func(t *fuzztape.T) *int { return new(int) },
			Ops:    []fuzztape.Op[*int]{op},
			MaxOps: 2,
		}
	}
	Require(t, machine(inBubble), 4, 1, Plant[*int]{Name: "always fails", Machine: machine(broken)})
}
