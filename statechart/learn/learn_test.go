package learn_test

import (
	"errors"
	"math/rand/v2"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"github.com/tmc/fuzztape-ext/statechart"
	"github.com/tmc/fuzztape-ext/statechart/learn"
)

// lock opens after the input word a a b a and stays open until the next
// input; every other input word leaves it closed. Its outputs after one
// input cannot tell its four states apart, so L* needs counterexamples.
type lock struct {
	n   int  // length of the matched prefix of the code
	bug bool // b in state 3 restarts the code instead of keeping 0
}

var code = []string{"a", "a", "b", "a"}

func (l *lock) Step(e statechart.Event) string {
	if l.n == len(code) {
		l.n = 0
	}
	switch {
	case e.Name == code[l.n]:
		l.n++
	case e.Name == "a":
		l.n = 1 // after a mismatch, this a may start the code
	case l.bug && l.n == 3:
		l.n = 3
	default:
		l.n = 0
	}
	if l.n == len(code) {
		return "open"
	}
	return "closed"
}

var lockInputs = []statechart.Event{{Name: "a"}, {Name: "b"}}

func newLock() learn.System { return &lock{bug: os.Getenv("LEARN_BUG") != ""} }

// TestChild is the child side of every RunOracle in this package. The
// environment selects the target: LEARN_TARGET (lock if empty,
// calcctl or comma) and LEARN_MUT, a planted mutation.
func TestChild(t *testing.T) {
	newSys := newLock
	switch os.Getenv("LEARN_TARGET") {
	case "calcctl":
		mut, _ := strconv.Atoi(os.Getenv("LEARN_MUT"))
		newSys = func() learn.System { return calcCtlSystem{NewCalcControlSUL(mut)} }
	case "comma":
		newSys = newComma
	}
	if !learn.ServeRun(t, newSys) {
		t.Skip("not a child")
	}
}

func oracle(t *testing.T, guided bool, env ...string) *learn.RunOracle {
	return &learn.RunOracle{
		Test: "TestChild", Env: env, Inputs: lockInputs, New: newLock,
		Cases: 500, MaxOps: 12, Guided: guided, Seed: 1, Dir: t.TempDir(), Name: "Lock",
	}
}

func TestLearnLock(t *testing.T) {
	o := oracle(t, true)
	h, st, err := learn.Learn(learn.Config{Inputs: lockInputs, New: newLock, Oracle: o})
	if err != nil {
		t.Fatal(err)
	}
	t.Logf("states %d rounds %d counterexamples %v mq words %d steps %d; eq steps %d", len(h.Trans), st.Rounds, st.Counterexamples, st.MQWords, st.MQSteps, o.Steps)
	if !st.Converged || len(h.Trans) != 4 {
		t.Fatalf("converged %v with %d states, want 4", st.Converged, len(h.Trans))
	}
	if len(st.Counterexamples) == 0 {
		t.Errorf("converged without a counterexample; the test does not exercise the oracle")
	}
	// The hypothesis must reproduce the system on a long word.
	w := []int{0, 0, 1, 0, 0, 0, 1, 0, 1, 0, 0, 1, 0}
	sys := newLock()
	for i, out := range h.Run(w) {
		if got := sys.Step(lockInputs[w[i]]); got != out {
			t.Fatalf("step %d: system %s, hypothesis %s", i, got, out)
		}
	}
}

// TestOracleSeesFlippedOutput flips one output of a correct hypothesis
// and checks that Machine.Run on the strict bridge reports it.
func TestOracleSeesFlippedOutput(t *testing.T) {
	h, st, err := learn.Learn(learn.Config{Inputs: lockInputs, New: newLock, Oracle: oracle(t, true)})
	if err != nil || !st.Converged {
		t.Fatalf("learn: %v, converged %v", err, st.Converged)
	}
	if ce, err := oracle(t, true).Counterexample(h); err != nil || ce != nil {
		t.Fatalf("correct hypothesis: counterexample %v, %v", ce, err)
	}
	// Flip the output of the transition that opens the lock.
	s := h.StateOf([]int{0, 0, 1})
	h.Trans[s][0].Output = "closed"
	ce, err := oracle(t, true).Counterexample(h)
	if err != nil {
		t.Fatal(err)
	}
	if ce == nil {
		t.Fatal("Machine.Run passed a hypothesis that never opens")
	}
	t.Logf("counterexample %v", h.Events(ce))
}

// TestBugChangesModel learns a lock with a planted bug and checks that
// the result differs from the true lock on a word that shows the bug.
func TestBugChangesModel(t *testing.T) {
	t.Setenv("LEARN_BUG", "1")
	h, st, err := learn.Learn(learn.Config{Inputs: lockInputs, New: newLock, Oracle: oracle(t, true, "LEARN_BUG=1")})
	if err != nil || !st.Converged {
		t.Fatalf("learn: %v, converged %v", err, st.Converged)
	}
	// a a b b a: the bug keeps state 3 on the second b, so the a opens.
	if got := h.Run([]int{0, 0, 1, 1, 0})[4]; got != "open" {
		t.Errorf("buggy lock model: a a b b a gives %s, want open", got)
	}
}

type flaky struct{ n *int }

func (f flaky) Step(statechart.Event) string {
	*f.n++
	if *f.n%7 == 0 {
		return "x"
	}
	return "y"
}

func TestNondeterministic(t *testing.T) {
	n := 0
	_, _, err := learn.Learn(learn.Config{
		Inputs: lockInputs, New: func() learn.System { return flaky{&n} }, Oracle: oracle(t, false),
	})
	if !errors.Is(err, learn.ErrNondeterministic) {
		t.Fatalf("err = %v, want ErrNondeterministic", err)
	}
}

func TestChartGuards(t *testing.T) {
	in := []statechart.Event{
		{Name: "d", Args: map[string]string{"v": "0"}},
		{Name: "d", Args: map[string]string{"v": "1"}},
		{Name: "d", Args: map[string]string{"v": "2"}},
	}
	h := &learn.Mealy{Inputs: in, Access: [][]int{{}}, Trans: [][]learn.Transition{{
		{Target: 0, Output: "zero"}, {Target: 0, Output: "n"}, {Target: 0, Output: "n"},
	}}}
	text := h.Chart("G")
	if !strings.Contains(text, `guard { condition { source: "event.data.v == '0'" } }`) {
		t.Errorf("no guard for v == '0':\n%s", text)
	}
	c, err := statechart.Parse([]byte(text))
	if err != nil {
		t.Fatal(err)
	}
	m, err := c.Start()
	if err != nil {
		t.Fatal(err)
	}
	for i, e := range c.Events() {
		if _, err := m.Step(e); err != nil {
			t.Fatal(err)
		}
		got, _ := m.Observe(learn.Out)
		want := h.Trans[0][i].Output
		if got != want {
			t.Errorf("%v: chart %s, want %s", e, got, want)
		}
	}
}

// scConform runs sc conform (the binary named by $SC) on a chart and
// traces and returns its output and whether it passed.
func scConform(t *testing.T, chart string, traces []byte) (string, bool) {
	t.Helper()
	bin := os.Getenv("SC")
	if bin == "" {
		t.Skip("SC (the path of an sc binary) not set")
	}
	dir := t.TempDir()
	cp, tp := filepath.Join(dir, "chart.textpb"), filepath.Join(dir, "traces.textpb")
	if err := os.WriteFile(cp, []byte(chart), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(tp, traces, 0o644); err != nil {
		t.Fatal(err)
	}
	out, err := exec.Command(bin, "conform", cp, tp).CombinedOutput()
	return string(out), err == nil
}

// TestConformFlipped checks the learned chart against held-out system
// traces with sc conform, and that the same traces fail a chart with
// one output flipped.
func TestConformFlipped(t *testing.T) {
	h, st, err := learn.Learn(learn.Config{Inputs: lockInputs, New: newLock, Oracle: oracle(t, true)})
	if err != nil || !st.Converged {
		t.Fatalf("learn: %v, converged %v", err, st.Converged)
	}
	traces := learn.Record(newLock, lockInputs, 50, 1, 15, rand.New(rand.NewPCG(7, 8)))
	if n := h.Agreement(traces); n != len(traces) {
		t.Fatalf("hypothesis reproduces %d of %d traces", n, len(traces))
	}
	log, err := learn.EventLog("held", traces)
	if err != nil {
		t.Fatal(err)
	}
	if out, ok := scConform(t, h.Chart("Lock"), log); !ok {
		t.Fatalf("sc conform fails the learned chart:\n%s", out)
	}
	h.Trans[h.StateOf([]int{0, 0, 1})][0].Output = "closed"
	out, ok := scConform(t, h.Chart("Lock"), log)
	if ok {
		t.Fatalf("sc conform passes a chart that never opens:\n%s", out)
	}
	if n := h.Agreement(traces); n == len(traces) {
		t.Errorf("flipped hypothesis still reproduces every trace")
	}
	t.Logf("flipped chart: %s", lastLine(out))
}

func lastLine(s string) string {
	lines := strings.Split(strings.TrimSpace(s), "\n")
	return lines[len(lines)-1]
}
