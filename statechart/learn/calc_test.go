package learn_test

import (
	"math/rand/v2"
	"os"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/tmc/fuzztape-ext/statechart"
	"github.com/tmc/fuzztape-ext/statechart/learn"
)

// calcInputs are calc.textpb's events with their declared values.
var calcInputs = []statechart.Event{
	{Name: "Digit", Args: map[string]string{"d": "0"}},
	{Name: "Digit", Args: map[string]string{"d": "1"}},
	{Name: "Digit", Args: map[string]string{"d": "2"}},
	{Name: "Digit", Args: map[string]string{"d": "9"}},
	{Name: "Op", Args: map[string]string{"k": "+"}},
	{Name: "Op", Args: map[string]string{"k": "−"}},
	{Name: "Op", Args: map[string]string{"k": "×"}},
	{Name: "Equals"},
	{Name: "Delete"},
}

// refused is the output of an event the mapper does not apply.
const refused = "⊥"

// A calcMapper keeps calcSUT inside a bounded domain and abstracts its
// display. The domain: no number longer than digits digits, and at
// most ops pending operators. An event that would leave it is refused.
type calcMapper struct {
	digits, ops int
	abs         func(display string) string
	muts        []int
}

type calcSystem struct {
	m   *calcMapper
	sut *calcSUT
}

func (m *calcMapper) new() learn.System { return &calcSystem{m: m, sut: newSUT(m.muts...)} }

func (s *calcSystem) Step(e statechart.Event) string {
	ev := Ev{Name: e.Name, Arg: e.Args["d"] + e.Args["k"]}
	next := s.sut.clone()
	next.press(ev)
	if !s.m.inDomain(next) {
		return refused
	}
	s.sut = next
	return s.m.abs(s.sut.display())
}

func (m *calcMapper) inDomain(s *calcSUT) bool {
	if len(s.ops) > m.ops {
		return false
	}
	for _, n := range append([]string{s.lastArg}, s.nums...) {
		if len(strings.TrimPrefix(n, "-")) > m.digits {
			return false
		}
	}
	return true
}

func (m *calcSUT) clone() *calcSUT {
	c := *m
	c.nums = slices.Clone(m.nums)
	c.ops = slices.Clone(m.ops)
	return &c
}

var digitRun = regexp.MustCompile(`[0-9][0-9,]*`)

// Display abstractions.
var calcAbs = map[string]func(string) string{
	// raw: the display string itself (Gate 2's input).
	"raw": func(d string) string { return d },
	// shape: every number is "#", except a lone 0, which stays "0".
	"shape": func(d string) string {
		return digitRun.ReplaceAllStringFunc(d, func(n string) string {
			if n == "0" {
				return "0"
			}
			return "#"
		})
	},
	// len: every number is "#" and its count of digits.
	"len": func(d string) string {
		return digitRun.ReplaceAllStringFunc(d, func(n string) string {
			if n == "0" {
				return "0"
			}
			return "#" + string(rune('0'+len(strings.ReplaceAll(n, ",", ""))))
		})
	},
}

// walkOracle compares a hypothesis with fresh systems on random words.
// It is for sweeps only; the learner's oracle is a RunOracle.
type walkOracle struct {
	new   func() learn.System
	n     int
	r     *rand.Rand
	steps int
}

func (o *walkOracle) Counterexample(h *learn.Mealy) ([]int, error) {
	for range o.n {
		w := make([]int, 1+o.r.IntN(15))
		for i := range w {
			w[i] = o.r.IntN(len(h.Inputs))
		}
		sys := o.new()
		for i, out := range h.Run(w) {
			o.steps++
			if sys.Step(h.Inputs[w[i]]) != out {
				return w[:i+1], nil
			}
		}
	}
	return nil, nil
}

// TestCalcSweep learns calcSUT under each abstraction and bound with a
// random-walk oracle and logs the state counts: is the abstracted
// system finite and small? Run with LEARN_SWEEP=1.
func TestCalcSweep(t *testing.T) {
	if os.Getenv("LEARN_SWEEP") == "" {
		t.Skip("LEARN_SWEEP not set")
	}
	for _, abs := range strings.Fields(envOr("LEARN_ABS", "raw shape len")) {
		for _, digits := range ints(envOr("LEARN_DIGITS", "1 2 3")) {
			for _, ops := range ints(envOr("LEARN_OPS", "1 2")) {
				m := &calcMapper{digits: digits, ops: ops, abs: calcAbs[abs]}
				o := &walkOracle{new: m.new, n: 20000, r: rand.New(rand.NewPCG(1, 2))}
				h, st, err := learn.Learn(learn.Config{Inputs: calcInputs, New: m.new, Oracle: o, MaxStates: ints(envOr("LEARN_MAXSTATES", "400"))[0], MaxRounds: 60})
				if err != nil {
					t.Logf("%-5s digits=%d ops=%d: %v", abs, digits, ops, err)
					continue
				}
				mx, mo := maxPerOutput(h)
				t.Logf("  max states entered by one output: %d (%q)", mx, mo)
				t.Logf("%-5s digits=%d ops=%d: states=%d converged=%v capped=%v rounds=%d mq=%d/%d eq-steps=%d %v",
					abs, digits, ops, len(h.Trans), st.Converged, st.CappedStates, st.Rounds, st.MQWords, st.MQSteps, o.steps, st.Elapsed.Round(1e6))
			}
		}
	}
}

func envOr(k, def string) string {
	if v := os.Getenv(k); v != "" {
		return v
	}
	return def
}

func ints(s string) []int {
	var out []int
	for _, f := range strings.Fields(s) {
		n := 0
		for _, c := range f {
			n = n*10 + int(c-'0')
		}
		out = append(out, n)
	}
	return out
}

// maxPerOutput returns the largest number of states of h entered by
// transitions with one output, and that output: a lower bound on the
// states of an exact chart whose guards read only out and the event.
func maxPerOutput(h *learn.Mealy) (int, string) {
	in := map[string]map[int]bool{}
	for _, row := range h.Trans {
		for _, tr := range row {
			if in[tr.Output] == nil {
				in[tr.Output] = map[int]bool{}
			}
			in[tr.Output][tr.Target] = true
		}
	}
	best, arg := 0, ""
	for o, ss := range in {
		if len(ss) > best {
			best, arg = len(ss), o
		}
	}
	return best, arg
}

// minimalStates enumerates the states newSys reaches on inputs (by
// their String keys) and returns the size of the minimal Mealy machine
// over the mapped outputs, by partition refinement. It is white-box:
// key must identify a system's full state. For scoring only.
func minimalStates(newSys func() learn.System, clone func(learn.System) learn.System, key func(learn.System) string, inputs []statechart.Event) (reached, minimal int) {
	type node struct {
		next []int
		out  []string
	}
	idx := map[string]int{}
	var sys []learn.System
	var nodes []node
	add := func(s learn.System) int {
		k := key(s)
		if i, ok := idx[k]; ok {
			return i
		}
		idx[k] = len(sys)
		sys = append(sys, s)
		nodes = append(nodes, node{})
		return len(sys) - 1
	}
	add(newSys())
	for i := 0; i < len(sys); i++ {
		var nd node
		for _, e := range inputs {
			c := clone(sys[i])
			nd.out = append(nd.out, c.Step(e))
			nd.next = append(nd.next, add(c))
		}
		nodes[i] = nd
	}
	block := make([]int, len(nodes))
	for n := 1; ; {
		sig := map[string]int{}
		nb := make([]int, len(nodes))
		for i, nd := range nodes {
			var b strings.Builder
			b.WriteString(strings.Join(nd.out, "\x1f"))
			for _, t := range nd.next {
				b.WriteString("|" + strconv.Itoa(block[t]))
			}
			k := strconv.Itoa(block[i]) + "#" + b.String()
			j, ok := sig[k]
			if !ok {
				j = len(sig)
				sig[k] = j
			}
			nb[i] = j
		}
		block = nb
		if len(sig) == n {
			return len(nodes), n
		}
		n = len(sig)
	}
}

func calcClone(s learn.System) learn.System {
	c := *s.(*calcSystem)
	c.sut = c.sut.clone()
	return &c
}

func calcKey(s learn.System) string {
	m := s.(*calcSystem).sut
	return strings.Join(m.nums, ",") + "|" + strings.Join(m.ops, ",") + "|" + m.lastOp + "|" + m.lastArg + "|" + boolStr(m.result) + boolStr(m.err)
}

func boolStr(b bool) string {
	if b {
		return "1"
	}
	return "0"
}

// TestCalcExact reports, per bound and abstraction, how many calcSUT
// states the bounded domain holds and the size of its minimal Mealy
// machine: the yardstick for L*. Run with LEARN_SWEEP=1.
func TestCalcExact(t *testing.T) {
	if os.Getenv("LEARN_SWEEP") == "" {
		t.Skip("LEARN_SWEEP not set")
	}
	for _, abs := range strings.Fields(envOr("LEARN_ABS", "raw shape")) {
		for _, digits := range ints(envOr("LEARN_DIGITS", "1")) {
			for _, ops := range ints(envOr("LEARN_OPS", "1")) {
				m := &calcMapper{digits: digits, ops: ops, abs: calcAbs[abs]}
				r, n := minimalStates(m.new, calcClone, calcKey, calcInputs)
				t.Logf("%-5s digits=%d ops=%d: reachable %d, minimal Mealy %d", abs, digits, ops, r, n)
			}
		}
	}
}
