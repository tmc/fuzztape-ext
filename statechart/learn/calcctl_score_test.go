package learn_test

import (
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/tmc/fuzztape-ext/statechart"
	"github.com/tmc/fuzztape-ext/statechart/learn"
)

// learnOut returns the directory for a scored run's artifacts: under
// $LEARN_OUT if set, else a temporary directory.
func learnOut(t *testing.T, name string) string {
	if d := os.Getenv("LEARN_OUT"); d != "" {
		return filepath.Join(d, name)
	}
	return t.TempDir()
}

func seeds() int {
	n, _ := strconv.Atoi(os.Getenv("LEARN_SEEDS"))
	return max(n, 1)
}

// seedFrom is the first seed a scored run uses, from LEARN_SEED_FROM,
// so that long runs can be split across go test timeouts.
func seedFrom() int {
	n, _ := strconv.Atoi(os.Getenv("LEARN_SEED_FROM"))
	return max(n, 1)
}

func scBin(t *testing.T) string {
	bin := os.Getenv("SC")
	if bin == "" {
		t.Skip("SC (the path of an sc binary) not set")
	}
	return bin
}

// calcConcrete maps a projection input to a calc.textpb event.
var calcConcrete = map[string]statechart.Event{
	"Digit":  {Name: "Digit", Args: map[string]string{"d": "1"}},
	"OpAdd":  {Name: "Op", Args: map[string]string{"k": "+"}},
	"OpSub":  {Name: "Op", Args: map[string]string{"k": "−"}},
	"OpMul":  {Name: "Op", Args: map[string]string{"k": "×"}},
	"Equals": {Name: "Equals"},
	"Delete": {Name: "Delete"},
}

var calcLeaves = []string{"Typing", "Result", "LoneMinus", "OpPending", "MinusAfterTimes", "MathError"}

// leafMap replays each held-out trace through calc.textpb and records,
// for each state of h a prefix reaches, the calc.textpb leaf states the
// same prefix reaches. A replay stops at a step the chart cannot take
// (after MathError, which calc.textpb leaves unmodelled).
func leafMap(t *testing.T, h *learn.Mealy, traces []learn.Trace) (map[int]map[string]int, int) {
	text, err := os.ReadFile("testdata/calc.textpb")
	if err != nil {
		t.Fatal(err)
	}
	c, err := statechart.Parse(text)
	if err != nil {
		t.Fatal(err)
	}
	idx := map[string]int{}
	for i, e := range h.Inputs {
		idx[e.String()] = i
	}
	leaf := func(m *statechart.Model) string {
		for _, s := range m.States() {
			if slices.Contains(calcLeaves, s) {
				return s
			}
		}
		return "?"
	}
	out := map[int]map[string]int{}
	note := func(s int, l string) {
		if os.Getenv("LEARN_DEBUG") != "" && l != "Typing" && s == 0 && out[s][l] == 0 {
			t.Logf("S0 with leaf %s", l)
		}
		if out[s] == nil {
			out[s] = map[string]int{}
		}
		out[s][l]++
	}
	stopped := 0
	for _, tr := range traces {
		m, err := c.Start()
		if err != nil {
			t.Fatal(err)
		}
		s := 0
		note(s, leaf(m))
		for _, e := range tr.Events {
			if _, err := m.Step(calcConcrete[e.Name]); err != nil {
				stopped++
				break
			}
			s = h.Trans[s][idx[e.String()]].Target
			note(s, leaf(m))
		}
	}
	return out, stopped
}

var (
	reErr      = regexp.MustCompile(`^$`)
	reNum      = regexp.MustCompile(`^[0-9][0-9,]*$`)
	reNeg      = regexp.MustCompile(`^negative [0-9][0-9,]*$`)
	reAddPend  = regexp.MustCompile(`[0-9],? [+−]$`)
	reMulPend  = regexp.MustCompile(`[0-9],? ×$`)
	reMulMinus = regexp.MustCompile(`× −$`)
	reMulNeg   = regexp.MustCompile(`× − [0-9][0-9,]*$`)
	reRHS      = regexp.MustCompile(`[+−×] [0-9][0-9,]*$`)
)

// projShape maps a real calcSUT display onto the projection's shapes.
func projShape(d string) string {
	switch {
	case reErr.MatchString(d):
		return ""
	case d == "0":
		return "0"
	case d == "−":
		return "−"
	case reNum.MatchString(d):
		return "N"
	case reNeg.MatchString(d):
		return "-N"
	case reMulNeg.MatchString(d):
		return "N × -M"
	case reMulMinus.MatchString(d):
		return "N × −"
	case reAddPend.MatchString(d):
		return "N +"
	case reMulPend.MatchString(d):
		return "N ×"
	case reRHS.MatchString(d):
		return "N op M"
	}
	return "?" + d
}

// realCalc is the real calcSUT seen through the projection's mapper:
// its display mapped by projShape, tagged chg or same.
type realCalc struct{ sut *calcSUT }

func (r *realCalc) Step(e statechart.Event) string {
	c := calcConcrete[e.Name]
	before := r.sut.display()
	r.sut.press(Ev{Name: c.Name, Arg: c.Args["d"] + c.Args["k"]})
	after := r.sut.display()
	tag := "same"
	if after != before {
		tag = "chg"
	}
	return projShape(after) + ":" + tag
}

// TestCalcControl is Target 1 (c): it learns the hand-made control
// projection and scores the result as PREREG.md says. LEARN_SEEDS sets
// the number of seeds (default 1); LEARN_OUT keeps the artifacts.
func TestCalcControl(t *testing.T) {
	sc := scBin(t)
	truth := calcCtlTruth(0)
	finals := map[string]*learn.Mealy{}
	var first *learn.Packet
	var firstDir string
	for s := seedFrom(); s < seedFrom()+seeds(); s++ {
		dir := learnOut(t, fmt.Sprintf("calcctl/seed%d", s))
		p := &learn.Pipeline{
			Test: "TestChild", Env: []string{"LEARN_TARGET=calcctl"}, Dir: dir,
			Seed: int64(1000 * s), Cases: 1000, MaxOps: 12, SC: sc,
			HeldOut: 2000, HeldSeed: uint64(100 + s),
		}
		// Mutation 0 is the clean system, a control that must be missed.
		var muts []learn.Mutation
		for _, m := range []int{0, 2, 4, 7, 11} {
			muts = append(muts, learn.Mutation{
				Name: map[bool]string{true: "null-control", false: fmt.Sprintf("mut%d", m)}[m == 0],
				New:  func() learn.System { return calcCtlSystem{NewCalcControlSUL(m)} },
				Env:  []string{"LEARN_MUT=" + strconv.Itoa(m)},
			})
		}
		pk, err := p.Learn(learn.Target{
			Name:        "CalcControl",
			Description: "applearn's CalcControlSUL: a HAND-MADE 11-state control projection of calc.textpb (Gate 2 item 8's kind), not the calculator; inputs Digit, OpAdd, OpSub, OpMul, Equals, Delete; output <shape>:<chg|same>",
			Inputs:      calcCtlInputs,
			New:         func() learn.System { return calcCtlSystem{NewCalcControlSUL(0)} },
			Mutants:     muts,
		})
		if err != nil {
			t.Fatalf("seed %d: %v", s, err)
		}
		h := pk.Final
		agree := h.Agreement(pk.HeldOut)
		lm, stopped := leafMap(t, h, pk.HeldOut)
		multi, leaves := 0, map[string]bool{}
		plural, total := 0, 0
		var lines []string
		for st := range h.Trans {
			ls := lm[st]
			best := 0
			for l, n := range ls {
				leaves[l] = true
				best = max(best, n)
				total += n
			}
			plural += best
			if len(ls) != 1 {
				multi++
			}
			lines = append(lines, fmt.Sprintf("S%d→%v", st, ls))
		}
		caught, nullSeen := 0, false
		for _, m := range pk.Mutants {
			if m.Name == "null-control" {
				nullSeen = m.RunCE != nil || m.ConformFailed || m.RunErr != nil
				continue
			}
			if m.RunCE != nil && m.ConformFailed {
				caught++
			}
		}
		if nullSeen {
			t.Errorf("seed %d: the clean system, run as a mutant, was reported caught", s)
		}
		// The real calculator through the same mapper.
		real := func() learn.System { return &realCalc{newSUT()} }
		realAgree, realSteps, steps := 0, 0, 0
		for _, tr := range pk.HeldOut {
			sys := real()
			ok := true
			for j, e := range tr.Events {
				steps++
				if sys.Step(e) == tr.Outputs[j] {
					realSteps++
				} else {
					ok = false
				}
			}
			if ok {
				realAgree++
			}
		}
		t.Logf("seed %d: converged=%v states=%d iso=%v heldout=%d/%d conform=%v (%s) leaf-multi=%d leaves=%d/6 replay-stopped=%d mutants=%d/%d(+null) rounds=%d mq=%d/%d eq-steps=%d eq-wall=%v",
			s, pk.Stats.Converged, len(h.Trans), learn.Isomorphic(h, truth), agree, len(pk.HeldOut), pk.ConformOK, strings.TrimSpace(lastLine(pk.ConformOutput)),
			multi, len(leaves), stopped, caught, len(pk.Mutants)-1, pk.Stats.Rounds, pk.Stats.MQWords, pk.Stats.MQSteps, pk.Oracle.Steps, pk.Oracle.Wall)
		t.Logf("seed %d: prefix steps in their state's plurality leaf: %d/%d", s, plural, total)
		t.Logf("seed %d: real calcSUT through the same mapper: %d/%d traces, %d/%d steps agree", s, realAgree, len(pk.HeldOut), realSteps, steps)
		t.Logf("seed %d: state → calc.textpb leaves: %s", s, strings.Join(lines, " "))
		if !pk.Stats.Converged || !learn.Isomorphic(h, truth) || agree != len(pk.HeldOut) || !pk.ConformOK || caught != len(pk.Mutants)-1 {
			t.Errorf("seed %d misses the preregistered learning bar", s)
		}
		// PREREG.md also asked that each learned state map to exactly one
		// calc.textpb leaf. It cannot: the projection forgets digit counts
		// and stack depth (Digit Digit Delete gives Typing_Zero, but
		// calc.textpb's "11" deletes to "1"), so it departs from calc.textpb
		// on some prefixes. That is reported, not asserted.
		if len(leaves) != 6 {
			t.Errorf("seed %d: learned states reach %d of calc.textpb's 6 leaves", s, len(leaves))
		}
		finals[fmt.Sprintf("seed %d", s)] = h
		if first == nil {
			first, firstDir = pk, dir
			first.Extra = append(first.Extra, fmt.Sprintf("**Real calculator.** The real calcSUT through this mapper (display mapped to the projection's shapes, Digit sent as Digit(d=1)) agrees with the learned chart on %d of %d held-out traces (%d of %d steps). The projection is hand-made and drops data the calculator's control reads.", realAgree, len(pk.HeldOut), realSteps, steps),
				fmt.Sprintf("**Map onto calc.textpb: preregistered bar MISSED.** %d of 11 learned states are reached by held-out prefixes that put calc.textpb in more than one leaf state; %d of %d prefix steps fall in their state's plurality leaf. The learned chart matches the projection exactly (isomorphic), so the misses are where the hand-made projection departs from calc.textpb, not learning errors.", multi, plural, total),
				"**Map onto calc.textpb.** Each learned state, by the calc.textpb leaf states that held-out prefixes reaching it put the chart in: "+strings.Join(lines, " "))
		}
	}
	delete(finals, fmt.Sprintf("seed %d", seedFrom()))
	first.Seeds = finals
	if err := os.WriteFile(filepath.Join(firstDir, "PACKET.md"), []byte(first.Markdown()), 0o644); err != nil {
		t.Fatal(err)
	}
}
