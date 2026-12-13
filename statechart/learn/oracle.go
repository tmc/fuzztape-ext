package learn

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/tmc/fuzztape"
	"github.com/tmc/fuzztape-ext/statechart"
)

// An Instance is one case's system in a machine from [Guided]: the
// system, its last output, and the events applied to it.
type Instance struct {
	sys   System
	out   string
	Trace []statechart.Event
}

type adapter struct {
	new   func() System
	last  *Instance
	steps atomic.Int64
}

func (a *adapter) Init(*fuzztape.T) *Instance {
	a.last = &Instance{sys: a.new()}
	return a.last
}

func (a *adapter) Events(*Instance) []statechart.Event { return nil }

func (a *adapter) Apply(t *fuzztape.T, s *Instance, e statechart.Event) {
	s.out = s.sys.Step(e)
	s.Trace = append(s.Trace, e)
	a.steps.Add(1)
}

func (a *adapter) Observe(t *fuzztape.T, s *Instance, name string) string {
	if name != Out {
		t.Fatalf("unknown observation %s", name)
	}
	return s.out
}

// Guided returns the strict bridge's machine for c, a chart from
// [Mealy.Chart], against systems from newSys. If prefixes is non-empty,
// Init first draws one of them from the tape and steps the chart and
// the system through it, failing at the first output that differs, so
// that a case starts in any state of the hypothesis (the randomized
// W-method). It also returns a function that reports the events the
// last case applied and the system steps taken so far.
func Guided(c *statechart.Chart, newSys func() System, prefixes [][]statechart.Event) (fuzztape.Machine[*statechart.Pair[*Instance]], func() ([]statechart.Event, int64)) {
	a := &adapter{new: newSys}
	m := statechart.Machine(c, a)
	if len(prefixes) > 0 {
		init := m.Init
		m.Init = func(t *fuzztape.T) *statechart.Pair[*Instance] {
			p := init(t)
			for _, e := range prefixes[t.IntN(len(prefixes))] {
				if _, err := p.Model.Step(e); err != nil {
					t.Fatalf("prefix: chart: %v", err)
				}
				a.Apply(t, p.System, e)
				want, err := p.Model.Observe(Out)
				if err != nil {
					t.Fatalf("prefix: chart: %v", err)
				}
				if got := p.System.out; got != want {
					t.Fatalf("prefix %v: %s: system %q, chart %q in %v", e, Out, got, want, p.Model.States())
				}
			}
			return p
		}
	}
	report := func() ([]statechart.Event, int64) {
		var tr []statechart.Event
		if a.last != nil {
			tr = a.last.Trace
		}
		return tr, a.steps.Load()
	}
	return m, report
}

// A RunOracle answers equivalence queries with [fuzztape.Machine.Run]
// on the strict bridge. A failing Run fails its test, so each query
// runs in a child process: the test binary, re-executed to run only
// the test named Test, which must call [ServeRun] first. The child
// saves the shrunk failing input, which the parent executes again to
// recover the counterexample's events.
type RunOracle struct {
	Test   string   // the test that calls ServeRun
	Env    []string // extra environment for the child, e.g. a target name
	Inputs []statechart.Event
	New    func() System
	Cases  int    // random cases per query; 0 means 1000
	MaxOps int    // 0 means 12
	Guided bool   // start cases from the hypothesis's access words
	Seed   int64  // query n runs with -fuzztape.seed=Seed+n
	Dir    string // scratch directory; query n uses Dir/eq-n
	Name   string // chart name

	Queries int
	Steps   int64 // system steps in the children
	Wall    time.Duration
	Charts  []string // the hypothesis charts, in query order
	Hyps    []*Mealy // the hypotheses, in query order
}

type runSpec struct {
	Cases, MaxOps int
	Prefixes      [][]string // access words, as Event.String
}

// Counterexample implements [Oracle].
func (o *RunOracle) Counterexample(h *Mealy) ([]int, error) {
	start := time.Now()
	defer func() { o.Wall += time.Since(start) }()
	o.Queries++
	dir := filepath.Join(o.Dir, fmt.Sprintf("eq-%d", o.Queries))
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return nil, err
	}
	chart := h.Chart(o.Name)
	o.Charts = append(o.Charts, chart)
	o.Hyps = append(o.Hyps, h)
	spec := runSpec{Cases: o.Cases, MaxOps: o.MaxOps}
	if spec.Cases <= 0 {
		spec.Cases = 1000
	}
	if spec.MaxOps <= 0 {
		spec.MaxOps = 12
	}
	var prefixes [][]statechart.Event
	if o.Guided {
		for _, w := range h.Access {
			evs := h.Events(w)
			prefixes = append(prefixes, evs)
			ss := make([]string, len(evs))
			for i, e := range evs {
				ss[i] = e.String()
			}
			spec.Prefixes = append(spec.Prefixes, ss)
		}
	}
	js, _ := json.Marshal(spec)
	if err := os.WriteFile(filepath.Join(dir, "chart.textpb"), []byte(chart), 0o644); err != nil {
		return nil, err
	}
	if err := os.WriteFile(filepath.Join(dir, "spec.json"), js, 0o644); err != nil {
		return nil, err
	}
	cmd := exec.Command(os.Args[0], "-test.run=^"+o.Test+"$", "-test.v",
		"-fuzztape.seed="+strconv.FormatInt(o.Seed+int64(o.Queries), 10))
	cmd.Env = append(append(os.Environ(), o.Env...), "LEARN_RUN_DIR="+dir)
	out, runErr := cmd.CombinedOutput()
	os.WriteFile(filepath.Join(dir, "child.log"), out, 0o644)
	if b, err := os.ReadFile(filepath.Join(dir, "steps")); err == nil {
		n, _ := strconv.ParseInt(strings.TrimSpace(string(b)), 10, 64)
		o.Steps += n
	} else {
		return nil, fmt.Errorf("child wrote no step count (%v): %s", runErr, tail(out))
	}
	data, err := os.ReadFile(filepath.Join(dir, "failure"))
	if errors.Is(err, os.ErrNotExist) {
		if runErr != nil {
			return nil, fmt.Errorf("child failed without a counterexample: %v: %s", runErr, tail(out))
		}
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	c, err := statechart.Parse([]byte(chart))
	if err != nil {
		return nil, err
	}
	m, report := Guided(c, o.New, prefixes)
	res := m.Exec(data)
	if res.Failure == nil {
		return nil, fmt.Errorf("saved input %s passes when executed again", filepath.Join(dir, "failure"))
	}
	trace, _ := report()
	idx := map[string]int{}
	for i, e := range o.Inputs {
		idx[e.String()] = i
	}
	word := make([]int, len(trace))
	for i, e := range trace {
		word[i] = idx[e.String()]
	}
	return word, nil
}

func tail(b []byte) string {
	if len(b) > 2000 {
		b = b[len(b)-2000:]
	}
	return string(b)
}

// ServeRun runs the child side of a [RunOracle] query if this process
// is a child, and reports whether it was. Call it first in the test
// that RunOracle.Test names, with that oracle's inputs and systems.
func ServeRun(t *testing.T, newSys func() System) bool {
	dir := os.Getenv("LEARN_RUN_DIR")
	if dir == "" {
		return false
	}
	chart, err := os.ReadFile(filepath.Join(dir, "chart.textpb"))
	if err != nil {
		t.Fatal(err)
	}
	js, err := os.ReadFile(filepath.Join(dir, "spec.json"))
	if err != nil {
		t.Fatal(err)
	}
	var spec runSpec
	if err := json.Unmarshal(js, &spec); err != nil {
		t.Fatal(err)
	}
	c, err := statechart.Parse(chart)
	if err != nil {
		t.Fatal(err)
	}
	var prefixes [][]statechart.Event
	if len(spec.Prefixes) > 0 {
		byName := map[string]statechart.Event{}
		for _, e := range c.Events() {
			byName[e.String()] = e
		}
		for _, w := range spec.Prefixes {
			evs := make([]statechart.Event, len(w))
			for i, n := range w {
				e, ok := byName[n]
				if !ok {
					t.Fatalf("prefix event %s not in the chart", n)
				}
				evs[i] = e
			}
			prefixes = append(prefixes, evs)
		}
	}
	m, report := Guided(c, newSys, prefixes)
	m.Name = "eq"
	m.MaxOps = spec.MaxOps
	m.Health = fuzztape.Health{MinCases: -1, MaxRejected: -1, MaxRejectedOps: -1, MaxOverrun: -1, AllowUnapplied: []string{"*"}}
	m.OnFailure = func(t *testing.T, data []byte, r fuzztape.Result) {
		os.WriteFile(filepath.Join(dir, "failure"), data, 0o644)
	}
	t.Cleanup(func() {
		_, n := report()
		os.WriteFile(filepath.Join(dir, "steps"), []byte(strconv.FormatInt(n, 10)), 0o644)
	})
	t.Chdir(dir)
	m.Run(t, spec.Cases)
	return true
}
