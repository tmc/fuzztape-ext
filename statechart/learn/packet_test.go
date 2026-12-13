package learn_test

import (
	"strings"
	"testing"

	"github.com/tmc/fuzztape-exp/statechart"
	"github.com/tmc/fuzztape-exp/statechart/learn"
)

// TestPacketFlags checks that the packet marks itself unaccepted, flags
// each kind of transition it names, reports a missed mutant, and shows
// a disagreement walk.
func TestPacketFlags(t *testing.T) {
	in := []statechart.Event{
		{Name: "d", Args: map[string]string{"v": "0"}},
		{Name: "d", Args: map[string]string{"v": "1"}},
		{Name: "x"},
	}
	h := &learn.Mealy{Inputs: in, Access: [][]int{{}, {0}}, Trans: [][]learn.Transition{
		{{Target: 1, Output: "zero"}, {Target: 0, Output: "n"}, {Target: 0, Output: "⊥"}},
		{{Target: 1, Output: "zero"}, {Target: 1, Output: "zero"}, {Target: 0, Output: "back"}},
	}}
	old := &learn.Mealy{Inputs: in, Access: [][]int{{}}, Trans: [][]learn.Transition{
		{{Target: 0, Output: "zero"}, {Target: 0, Output: "n"}, {Target: 0, Output: "⊥"}},
	}}
	p := &learn.Packet{
		Name: "T", Final: h, Refused: "⊥", Rounds: []*learn.Mealy{old},
		HeldOut: []learn.Trace{{Events: in[1:2], Outputs: []string{"n"}}},
		Mutants: []learn.Mutant{{Name: "null"}, {Name: "half", RunCE: in[:1]}, {Name: "real", RunCE: in[:1], ConformFailed: true, ConformLine: "1 of 1 failed"}},
	}
	md := p.Markdown()
	for _, want := range []string{
		"SUGGESTION. Not accepted",
		"| null | none (MISSED) | passes (MISSED) |",
		"Caught by both checks: 1 of 3.",
		"| S0 -d-> S1 | `event.data.v == '0'` | \"zero\" | 0 | unexercised, arg-split |",
		"| S0 -x-> S0 | `` | \"⊥\" | 0 | unexercised, refusal |",
		"| S0 -d-> S0 | `(fallback)` | \"n\" | 1 | arg-split |",
		"| real | `d(v=0)` | fails: 1 of 1 failed |",
		"round 1 hypothesis (1 states): `d(v=0) d(v=1)`, it says \"n\", final says \"zero\"",
	} {
		if !strings.Contains(md, want) {
			t.Errorf("packet lacks %q:\n%s", want, md)
		}
	}
}
