package mutant

import (
	"bytes"
	"strings"
	"testing"

	"github.com/tmc/fuzztape"
)

// withBoom adds an op that always fails with "boom": an unrelated
// failure that any-failure shrinking would prefer, since one op is the
// shortest input that reaches it.
func withBoom(m fuzztape.Machine[*counter]) fuzztape.Machine[*counter] {
	m.Ops = append(append([]fuzztape.Op[*counter](nil), m.Ops...), fuzztape.Op[*counter]{
		Name: "boom", Weight: 1, Apply: func(t *fuzztape.T, c *counter) { t.Fatalf("boom") },
	})
	return m
}

func modelMismatch(r fuzztape.Result) bool {
	return r.Failure != nil && r.Failure.Phase == fuzztape.PhaseCheck && strings.Contains(r.Failure.Message, "model")
}

// findInput returns an input on which m fails with fails true.
func findInput(t *testing.T, m fuzztape.Machine[*counter], fails func(fuzztape.Result) bool) []byte {
	t.Helper()
	for data := range inputs(2000, 1) {
		if fails(m.Exec(data)) {
			return data
		}
	}
	t.Fatal("no input fails the intended way")
	return nil
}

func TestScoreFailsKeepsIntendedFailure(t *testing.T) {
	control := withBoom(machine(1, true))
	control.Ops[2].When = func(*counter) bool { return false }
	plant := withBoom(machine(2, true))
	rep := Score(control, 500, 1, Plant[*counter]{Name: "inc adds 2", Machine: plant, Fails: modelMismatch})
	if rep.Base != nil {
		t.Fatalf("control fails: %s", rep.Base.Message)
	}
	k := rep.Plants[0]
	if !k.Killed {
		t.Fatal("plant survived")
	}
	if !modelMismatch(plant.Exec(k.Tape)) {
		t.Fatalf("shrunk tape fails with %q, want the model mismatch", k.Failure.Message)
	}
}

func TestScoreFailsIgnoresOtherFailures(t *testing.T) {
	// The plant fails only with boom, never with the intended mismatch.
	plant := withBoom(machine(1, true))
	rep := Score(machine(1, true), 200, 1, Plant[*counter]{Name: "boom only", Machine: plant, Fails: modelMismatch})
	if rep.Plants[0].Killed {
		t.Fatalf("plant killed by %q, which Fails rejects", rep.Plants[0].Failure.Message)
	}
}

func TestConfirm(t *testing.T) {
	control, plant := machine(1, true), machine(2, true)
	input := findInput(t, plant, modelMismatch)
	w, err := Confirm("TestConfirm", control, plant, input, modelMismatch, 3)
	if err != nil {
		t.Fatal(err)
	}
	if len(w.Input) > len(input) {
		t.Errorf("witness grew from %d to %d bytes", len(input), len(w.Input))
	}
	name, data, err := fuzztape.DecodeReplayToken(w.Token)
	if err != nil || name != "TestConfirm" || !bytes.Equal(data, w.Input) {
		t.Errorf("token decodes to %q %x, %v; want TestConfirm %x", name, data, err, w.Input)
	}
	if !modelMismatch(w.Plant) || w.Control.Failure != nil {
		t.Errorf("last replay: plant %v, control %v", w.Plant.Failure, w.Control.Failure)
	}
}

func TestConfirmRejects(t *testing.T) {
	good := machine(1, true)
	bad := machine(2, true)
	input := findInput(t, bad, modelMismatch)

	initFails := good
	initFails.Init = func(t *fuzztape.T) *counter { t.Fatalf("init"); return nil }

	// flaky fails as intended on its first execution only, the one
	// Confirm makes before shrinking; every later run passes.
	flaky := bad
	execs := 0
	flaky.Init = func(*fuzztape.T) *counter { execs++; return &counter{step: 2} }
	flaky.Check = func(t *fuzztape.T, c *counter) {
		if execs == 1 && c.n != c.model {
			t.Fatalf("n = %d, model %d", c.n, c.model)
		}
	}

	tests := []struct {
		name           string
		control, plant fuzztape.Machine[*counter]
		fails          func(fuzztape.Result) bool
		want           string
	}{
		{"wrong failure", good, bad, func(r fuzztape.Result) bool { return r.Failure != nil && r.Failure.Message == "other" }, "wrong way"},
		{"plant passes", good, good, modelMismatch, "does not fail"},
		{"control fails", bad, bad, modelMismatch, "fails the control"},
		{"no op applied", good, initFails, func(r fuzztape.Result) bool { return r.Failure != nil }, "before applying"},
		{"flaky plant", good, flaky, modelMismatch, "replay"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			execs = 0
			_, err := Confirm("T", tt.control, tt.plant, input, tt.fails, 3)
			if err == nil || !strings.Contains(err.Error(), tt.want) {
				t.Fatalf("Confirm error = %v, want one containing %q", err, tt.want)
			}
		})
	}
}
