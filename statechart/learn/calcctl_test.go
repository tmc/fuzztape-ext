package learn_test

// This file holds applearn's CalcControlSUL
// (~/tmp/fuzztape/20261211-spikes/applearn/targets.go), copied with
// its ground truth rebuilt as a learn.Mealy. It is a HAND-MADE CONTROL
// PROJECTION of calc.textpb (an 11-state finite machine written by
// hand, Gate 2 item 8's kind), not the calculator: learning it tests
// the pipeline, not whether a calculator's chart can be learned.

import (
	"github.com/tmc/fuzztape-exp/statechart"
	"github.com/tmc/fuzztape-exp/statechart/learn"
)

// calcCtlAlphabet is the abstract input alphabet matching calc.textpb's events:
// Digit, Op(+), Op(−), Op(×), Equals, Delete.
var calcCtlAlphabet = []string{"Digit", "OpAdd", "OpSub", "OpMul", "Equals", "Delete"}

// CalcControlState represents the finite control states of calc.textpb
// (refining Typing/OpPending by the guard bits that change transition targets).
type CalcControlState int

const (
	CalcTypingZero      CalcControlState = iota // Typing: p=[], cur="0", lastOp=""
	CalcTypingNum                               // Typing: p=[], cur="2", lastOp=""
	CalcTypingNeg                               // Typing: p=[], cur="-2"
	CalcLoneMinus                               // LoneMinus: p=[], cur="-"
	CalcOpAddPending                            // OpPending: top.op in {+, −}
	CalcOpMulPending                            // OpPending: top.op == ×
	CalcMinusAfterTimes                         // MinusAfterTimes: p=[..., ×], cur="-"
	CalcTypingRHS                               // Typing: p=[..., op], cur="2"
	CalcTypingRHSNeg                            // Typing: p=[..., ×], cur="-2"
	CalcResult                                  // Result: just evaluated, lastOp!=""
	CalcMathError                               // MathError: absorbing error state
	calcNumStates
)

var calcStateNames = [calcNumStates]string{
	CalcTypingZero:      "Typing_Zero",
	CalcTypingNum:       "Typing_Num",
	CalcTypingNeg:       "Typing_Neg",
	CalcLoneMinus:       "LoneMinus",
	CalcOpAddPending:    "OpPending_AddSub",
	CalcOpMulPending:    "OpPending_Mul",
	CalcMinusAfterTimes: "MinusAfterTimes",
	CalcTypingRHS:       "Typing_RHS",
	CalcTypingRHSNeg:    "Typing_RHSNeg",
	CalcResult:          "Result",
	CalcMathError:       "MathError",
}

// CalcChartRegion maps each refined Mealy state back to one of the 6 leaf
// states in ground-truth calc.textpb.
var CalcChartRegion = map[string]string{
	"Typing_Zero":      "Typing",
	"Typing_Num":       "Typing",
	"Typing_Neg":       "Typing",
	"LoneMinus":        "LoneMinus",
	"OpPending_AddSub": "OpPending",
	"OpPending_Mul":    "OpPending",
	"MinusAfterTimes":  "MinusAfterTimes",
	"Typing_RHS":       "Typing",
	"Typing_RHSNeg":    "Typing",
	"Result":           "Result",
	"MathError":        "MathError",
}

// CalcControlSUL implements the exact finite control-state machine of
// macOS Calculator 12.0 from calc.textpb, exposing only a black-box display
// observation ("<shape>:<changed|same>").
//
// Supported planted mutations (matching calcsut.go mutation IDs):
//   - mut 2: disable MinusAfterTimes (OpSub after OpMul replaces op instead)
//   - mut 4: Digit after Result appends instead of starting fresh operand
//   - mut 7: MathError displays "0" instead of ""
//   - mut 11: Delete in Result resets to "0" instead of editing
type CalcControlSUL struct {
	Mut   int
	state CalcControlState
}

func NewCalcControlSUL(mut int) *CalcControlSUL {
	return &CalcControlSUL{Mut: mut, state: CalcTypingZero}
}

func (c *CalcControlSUL) Reset() {
	c.state = CalcTypingZero
}

func (c *CalcControlSUL) shape(st CalcControlState) string {
	switch st {
	case CalcTypingZero:
		return "0"
	case CalcTypingNum, CalcResult:
		return "N"
	case CalcTypingNeg:
		return "-N"
	case CalcLoneMinus:
		return "−"
	case CalcOpAddPending:
		return "N +"
	case CalcOpMulPending:
		return "N ×"
	case CalcMinusAfterTimes:
		return "N × −"
	case CalcTypingRHS:
		return "N op M"
	case CalcTypingRHSNeg:
		return "N × -M"
	case CalcMathError:
		if c.Mut == 7 {
			return "0"
		}
		return ""
	default:
		return "?"
	}
}

func (c *CalcControlSUL) Step(input string) string {
	prev := c.state
	changed := false

	switch prev {
	case CalcMathError:
		// Absorbing error state until Clear/Reset (unmodeled in calc.textpb).
		return c.shape(CalcMathError) + ":same"

	case CalcTypingZero:
		switch input {
		case "Digit":
			c.state = CalcTypingNum
			changed = true
		case "OpSub":
			// leading-minus transition in calc.textpb
			c.state = CalcLoneMinus
			changed = true
		case "OpAdd":
			c.state = CalcOpAddPending
			changed = true
		case "OpMul":
			c.state = CalcOpMulPending
			changed = true
		case "Equals", "Delete":
			// no-op on "0"
		}

	case CalcTypingNum:
		switch input {
		case "Digit":
			c.state = CalcTypingNum
			changed = true // appends digit (display text grows)
		case "OpAdd", "OpSub":
			c.state = CalcOpAddPending
			changed = true
		case "OpMul":
			c.state = CalcOpMulPending
			changed = true
		case "Equals":
			// equals-ignored (no pending op, no lastOp)
		case "Delete":
			c.state = CalcTypingZero
			changed = true
		}

	case CalcTypingNeg:
		switch input {
		case "Digit":
			c.state = CalcTypingNeg
			changed = true
		case "OpAdd", "OpSub":
			c.state = CalcOpAddPending
			changed = true
		case "OpMul":
			c.state = CalcOpMulPending
			changed = true
		case "Equals":
			// equals-ignored
		case "Delete":
			// delete-to-lone-minus in calc.textpb
			c.state = CalcLoneMinus
			changed = true
		}

	case CalcLoneMinus:
		switch input {
		case "Digit":
			c.state = CalcTypingNeg
			changed = true
		case "OpSub":
			// lone-minus-ignores-minus
		case "OpAdd", "OpMul":
			// lone-minus-dropped -> Typing("0")
			c.state = CalcTypingZero
			changed = true
		case "Equals":
			// math-error transition in calc.textpb
			c.state = CalcMathError
			changed = true
		case "Delete":
			// delete-lone-minus -> Typing("0")
			c.state = CalcTypingZero
			changed = true
		}

	case CalcOpAddPending:
		switch input {
		case "Digit":
			c.state = CalcTypingRHS
			changed = true
		case "OpAdd", "OpSub":
			c.state = CalcOpAddPending
			changed = true // replace-op
		case "OpMul":
			c.state = CalcOpMulPending
			changed = true // replace-op
		case "Equals":
			// incomplete-equals-ignored
		case "Delete":
			// delete-op -> back to Typing
			c.state = CalcTypingNum
			changed = true
		}

	case CalcOpMulPending:
		switch input {
		case "Digit":
			c.state = CalcTypingRHS
			changed = true
		case "OpSub":
			if c.Mut == 2 {
				// Planted bug mut[2]: replaces op instead of entering MinusAfterTimes
				c.state = CalcOpAddPending
			} else {
				// minus-after-times transition in calc.textpb
				c.state = CalcMinusAfterTimes
			}
			changed = true
		case "OpAdd":
			c.state = CalcOpAddPending
			changed = true
		case "OpMul":
			// replace-op with same op
		case "Equals":
			// incomplete-equals-ignored
		case "Delete":
			c.state = CalcTypingNum
			changed = true
		}

	case CalcMinusAfterTimes:
		switch input {
		case "Digit":
			c.state = CalcTypingRHSNeg
			changed = true
		case "OpSub":
			// pending-minus-ignores-minus
		case "OpAdd":
			// pending-minus-replaced -> OpPending(+)
			c.state = CalcOpAddPending
			changed = true
		case "OpMul":
			// pending-minus-replaced -> OpPending(×)
			c.state = CalcOpMulPending
			changed = true
		case "Equals":
			// pending-minus-equals-ignored
		case "Delete":
			// delete-pending-minus -> OpPending(×)
			c.state = CalcOpMulPending
			changed = true
		}

	case CalcTypingRHS:
		switch input {
		case "Digit":
			c.state = CalcTypingRHS
			changed = true
		case "OpAdd", "OpSub":
			c.state = CalcOpAddPending
			changed = true
		case "OpMul":
			c.state = CalcOpMulPending
			changed = true
		case "Equals":
			// evaluate -> Result
			c.state = CalcResult
			changed = true
		case "Delete":
			// delete-last-digit -> OpPending
			c.state = CalcOpAddPending
			changed = true
		}

	case CalcTypingRHSNeg:
		switch input {
		case "Digit":
			c.state = CalcTypingRHSNeg
			changed = true
		case "OpAdd", "OpSub":
			c.state = CalcOpAddPending
			changed = true
		case "OpMul":
			c.state = CalcOpMulPending
			changed = true
		case "Equals":
			// evaluate -> Result
			c.state = CalcResult
			changed = true
		case "Delete":
			// delete-to-pending-minus -> MinusAfterTimes
			c.state = CalcMinusAfterTimes
			changed = true
		}

	case CalcResult:
		switch input {
		case "Digit":
			if c.Mut == 4 {
				// Planted bug mut[4]: appends to Result instead of starting fresh
				c.state = CalcResult
				changed = true
			} else {
				// digit-after-result -> Typing
				c.state = CalcTypingNum
				changed = true
			}
		case "OpAdd", "OpSub":
			c.state = CalcOpAddPending
			changed = true
		case "OpMul":
			c.state = CalcOpMulPending
			changed = true
		case "Equals":
			// repeat-equals -> stays Result, value changes!
			c.state = CalcResult
			changed = true
		case "Delete":
			if c.Mut == 11 {
				// Planted bug mut[11]: Delete clears to 0 immediately
				c.state = CalcTypingZero
				changed = true
			} else {
				// delete-digit -> Typing
				c.state = CalcTypingNum
				changed = true
			}
		}
	}

	tag := "same"
	if changed {
		tag = "chg"
	}
	return c.shape(c.state) + ":" + tag
}

// calcCtlInputs are the projection's inputs as chart events.
var calcCtlInputs = func() []statechart.Event {
	evs := make([]statechart.Event, len(calcCtlAlphabet))
	for i, n := range calcCtlAlphabet {
		evs[i] = statechart.Event{Name: n}
	}
	return evs
}()

type calcCtlSystem struct{ s *CalcControlSUL }

func (c calcCtlSystem) Step(e statechart.Event) string { return c.s.Step(e.Name) }

// calcCtlTruth is the projection's own machine, state i being
// CalcControlState i.
func calcCtlTruth(mut int) *learn.Mealy {
	h := &learn.Mealy{Inputs: calcCtlInputs}
	for st := CalcControlState(0); st < calcNumStates; st++ {
		var row []learn.Transition
		for _, sym := range calcCtlAlphabet {
			s := &CalcControlSUL{Mut: mut, state: st}
			out := s.Step(sym)
			row = append(row, learn.Transition{Target: int(s.state), Output: out})
		}
		h.Trans = append(h.Trans, row)
	}
	return h
}
