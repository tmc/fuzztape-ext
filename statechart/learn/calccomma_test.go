package learn_test

import (
	"fmt"
	"testing"

	"github.com/tmc/fuzztape-exp/statechart"
	"github.com/tmc/fuzztape-exp/statechart/learn"
)

// This file holds applearn's CalcCommaSUL
// (~/tmp/fuzztape/20261211-spikes/applearn/targets.go), copied. It is a
// HAND-MADE model of the calculator's 4-digit comma threshold whose digit
// count is hidden, used to test that Machine.Run's counterexamples, and
// prefix guidance, drive L* refinement.

type CalcCommaSUL struct {
	digits int  // 0..4 (clamped at 4)
	inOp   bool // true after OpAdd
	comma  bool // true if OpAdd was pressed with >=4 digits
}

var CalcCommaAlphabet = []string{"Digit", "OpAdd", "Delete", "Clear"}

func NewCalcCommaSUL() *CalcCommaSUL {
	return &CalcCommaSUL{}
}

func (c *CalcCommaSUL) Reset() {
	c.digits = 0
	c.inOp = false
	c.comma = false
}

func (c *CalcCommaSUL) Step(input string) string {
	switch input {
	case "Clear":
		c.Reset()
	case "Digit":
		if c.inOp {
			c.inOp = false
			c.comma = false
			c.digits = 1
		} else if c.digits < 4 {
			c.digits++
		}
	case "OpAdd":
		if !c.inOp {
			c.inOp = true
			c.comma = c.digits >= 4
		}
	case "Delete":
		if c.inOp {
			c.inOp = false
			c.comma = false
		} else if c.digits > 0 {
			c.digits--
		}
	default:
		panic("calccomma: unknown input " + input)
	}
	if c.inOp {
		if c.comma {
			return "N, +"
		}
		return "N +"
	}
	if c.digits == 0 {
		return "0"
	}
	// Black-box display shape does NOT expose digit count directly (only "N")!
	// L* must infer the hidden digit-count states (1, 2, 3, 4) from multi-step
	// counterexamples supplied by the fuzztape equivalence oracle.
	return "N"
}

type commaSystem struct{ s *CalcCommaSUL }

func (c *commaSystem) Step(e statechart.Event) string { return c.s.Step(e.Name) }

var commaInputs = []statechart.Event{{Name: "Digit"}, {Name: "OpAdd"}, {Name: "Delete"}, {Name: "Clear"}}

func newComma() learn.System { return &commaSystem{NewCalcCommaSUL()} }

func commaClone(s learn.System) learn.System { c := *s.(*commaSystem).s; return &commaSystem{&c} }

func commaKey(s learn.System) string { return fmt.Sprintf("%+v", *s.(*commaSystem).s) }

// commaTruth is the BFS machine of CalcCommaSUL's own state.
func commaTruth() *learn.Mealy {
	idx := map[string]int{}
	var sys []learn.System
	add := func(s learn.System) int {
		k := commaKey(s)
		if i, ok := idx[k]; ok {
			return i
		}
		idx[k] = len(sys)
		sys = append(sys, s)
		return len(sys) - 1
	}
	add(newComma())
	h := &learn.Mealy{Inputs: commaInputs}
	for i := 0; i < len(sys); i++ {
		var row []learn.Transition
		for _, e := range commaInputs {
			c := commaClone(sys[i])
			out := c.Step(e)
			row = append(row, learn.Transition{Target: add(c), Output: out})
		}
		h.Trans = append(h.Trans, row)
	}
	return h
}

// TestCalcCommaGuidance compares guided and unguided Machine.Run
// oracles on CalcComma, as PREREG.md's addendum says. Run with SC set
// (to mark a scored run) and LEARN_SEEDS.
func TestCalcCommaGuidance(t *testing.T) {
	scBin(t)
	truth := commaTruth()
	_, minimal := minimalStates(newComma, commaClone, commaKey, commaInputs)
	t.Logf("yardstick: %d states reached, %d minimal", len(truth.Trans), minimal)
	for _, guided := range []bool{true, false} {
		eq := 0
		for s := 1; s <= seeds(); s++ {
			o := &learn.RunOracle{
				Test: "TestChild", Env: []string{"LEARN_TARGET=comma"}, Inputs: commaInputs, New: newComma,
				Cases: 2000, MaxOps: 12, Guided: guided, Seed: int64(1000 * s),
				Dir: learnOut(t, fmt.Sprintf("comma/guided=%v/seed%d", guided, s)), Name: "CalcComma",
			}
			h, st, err := learn.Learn(learn.Config{Inputs: commaInputs, New: newComma, Oracle: o, MaxRounds: 20})
			if err != nil {
				t.Fatalf("guided=%v seed %d: %v", guided, s, err)
			}
			ok := learn.Diff(h, truth) == nil
			if ok {
				eq++
			}
			t.Logf("guided=%v seed %d: equivalent=%v states=%d converged=%v rounds=%d ces=%d mq=%d/%d run-steps=%d run-wall=%v ces=%v",
				guided, s, ok, len(h.Trans), st.Converged, st.Rounds, len(st.Counterexamples), st.MQWords, st.MQSteps, o.Steps, o.Wall, st.Counterexamples)
		}
		t.Logf("guided=%v: equivalent on %d of %d seeds", guided, eq, seeds())
	}
}
