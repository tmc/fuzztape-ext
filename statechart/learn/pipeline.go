package learn

import (
	"fmt"
	"math/rand/v2"
	"os"
	"os/exec"
	"path/filepath"
	"strings"

	"github.com/tmc/fuzztape-exp/statechart"
)

// A Target is a system to learn, seen through its mapper.
type Target struct {
	Name        string
	Description string
	Inputs      []statechart.Event
	New         func() System
	Refused     string // the mapper's refusal output, if it has one
	Mutants     []Mutation
}

// A Mutation is a planted change to a target's system. Env selects it
// in a RunOracle child.
type Mutation struct {
	Name string
	New  func() System
	Env  []string
}

// A Pipeline learns a target with a RunOracle, checks the result on
// held-out traces with sc conform, checks it against the target's
// mutations, and writes the chart and its review packet to Dir.
type Pipeline struct {
	Test      string   // the test that calls ServeRun
	Env       []string // environment selecting the target in the child
	Dir       string
	Seed      int64
	Cases     int
	MaxOps    int
	MaxStates int
	MaxRounds int
	SC        string // path of an sc binary
	HeldOut   int    // traces of length 1..15
	HeldSeed  uint64
}

// Learn runs p on t and returns the review packet.
func (p *Pipeline) Learn(t Target) (*Packet, error) {
	if err := os.MkdirAll(p.Dir, 0o755); err != nil {
		return nil, err
	}
	o := &RunOracle{
		Test: p.Test, Env: p.Env, Inputs: t.Inputs, New: t.New,
		Cases: p.Cases, MaxOps: p.MaxOps, Guided: true, Seed: p.Seed,
		Dir: filepath.Join(p.Dir, "eq"), Name: t.Name,
	}
	h, st, err := Learn(Config{Inputs: t.Inputs, New: t.New, Oracle: o, MaxStates: p.MaxStates, MaxRounds: p.MaxRounds})
	if err != nil {
		return nil, fmt.Errorf("learn %s: %w", t.Name, err)
	}
	pk := &Packet{
		Name: t.Name, Target: t.Description, Final: h, Stats: st, Oracle: o,
		Refused: t.Refused, Rounds: o.Hyps[:max(0, len(o.Hyps)-1)],
	}
	chart := h.Chart(t.Name)
	if err := os.WriteFile(filepath.Join(p.Dir, "chart.textpb"), []byte(chart), 0o644); err != nil {
		return nil, err
	}
	r := rand.New(rand.NewPCG(p.HeldSeed, p.HeldSeed+100))
	pk.HeldOut = Record(t.New, t.Inputs, p.HeldOut, 1, 15, r)
	pk.ConformOutput, pk.ConformOK, err = p.conform(chart, pk.HeldOut, "heldout")
	if err != nil {
		return nil, err
	}
	for _, m := range t.Mutants {
		mo := *o
		mo.New, mo.Env = m.New, append(append([]string(nil), p.Env...), m.Env...)
		mo.Dir = filepath.Join(p.Dir, "mutant-"+m.Name)
		mo.Queries, mo.Steps, mo.Wall, mo.Charts, mo.Hyps = 0, 0, 0, nil, nil
		mu := Mutant{Name: m.Name}
		ce, err := mo.Counterexample(h)
		mu.RunErr = err
		if ce != nil {
			mu.RunCE = h.Events(ce)
		}
		mt := Record(m.New, t.Inputs, p.HeldOut, 1, 15, rand.New(rand.NewPCG(p.HeldSeed, p.HeldSeed+100)))
		out, ok, err := p.conform(chart, mt, "mutant-"+m.Name)
		if err != nil {
			return nil, err
		}
		mu.ConformFailed, mu.ConformLine = !ok, lastLineOf(out)
		pk.Mutants = append(pk.Mutants, mu)
	}
	return pk, nil
}

// conform writes traces and runs sc conform on chart.
func (p *Pipeline) conform(chart string, traces []Trace, name string) (string, bool, error) {
	log, err := EventLog(name, traces)
	if err != nil {
		return "", false, err
	}
	tp := filepath.Join(p.Dir, name+".textpb")
	if err := os.WriteFile(tp, log, 0o644); err != nil {
		return "", false, err
	}
	out, err := exec.Command(p.SC, "conform", filepath.Join(p.Dir, "chart.textpb"), tp).CombinedOutput()
	if _, ok := err.(*exec.ExitError); err != nil && !ok {
		return "", false, fmt.Errorf("sc conform: %w", err)
	}
	if !strings.Contains(string(out), "traces") {
		return "", false, fmt.Errorf("sc conform: unexpected output: %s", tail(out))
	}
	return string(out), err == nil, nil
}
