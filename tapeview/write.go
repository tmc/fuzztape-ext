package tapeview

import (
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"

	"github.com/tmc/fuzztape"
)

type execution struct {
	V       int            `json:"v"`
	Kind    string         `json:"kind"`
	Test    string         `json:"test"`
	Hex     string         `json:"hex"`
	Splits  []int          `json:"splits"`
	Ops     []op           `json:"ops"`
	Phase   fuzztape.Phase `json:"phase,omitempty"`
	Op      *int           `json:"op,omitempty"`
	Message *string        `json:"message,omitempty"`
}

type op struct {
	Name    string `json:"name"`
	Args    string `json:"args,omitempty"`
	Outcome string `json:"outcome"`
	Reason  string `json:"reason,omitempty"`
	State   string `json:"state,omitempty"`
}

// Write writes one JSON line for the result of executing input, labeled name.
// Pass the same bytes that were supplied to Machine.Exec.
// Write does not run the machine. It preserves a missing terminal split when
// the last operation consumed implicit zeros past the end of the input.
func Write(w io.Writer, name string, input []byte, r fuzztape.Result) error {
	return WriteStates(w, name, input, r, nil)
}

// WriteStates is like [Write] but includes the state after each operation.
// If states is non-nil, it must have one entry per record. An empty string
// omits the state for that operation.
func WriteStates(w io.Writer, name string, input []byte, r fuzztape.Result, states []string) error {
	n := len(r.Records)
	if states != nil && len(states) != n {
		return fmt.Errorf("tapeview: %d states for %d operations", len(states), n)
	}
	if len(r.Splits) < n || len(r.Splits) > n+1 {
		return fmt.Errorf("tapeview: %d offsets for %d operations", len(r.Splits), n)
	}
	for i, off := range r.Splits {
		if off < 0 || off > len(input) || i < n && off == len(input) || i > 0 && off <= r.Splits[i-1] {
			return fmt.Errorf("tapeview: invalid offset %d at split %d", off, i)
		}
	}
	e := execution{V: 1, Kind: "execution", Test: name, Hex: hex.EncodeToString(input),
		Splits: append([]int{}, r.Splits...), Ops: make([]op, n)}
	for i, r := range r.Records {
		if r.Outcome > fuzztape.Failed {
			return fmt.Errorf("tapeview: invalid outcome for operation %d", i)
		}
		e.Ops[i] = op{Name: r.Name, Args: r.Args, Outcome: r.Outcome.String(), Reason: r.Reason}
		if states != nil {
			e.Ops[i].State = states[i]
		}
	}
	if fail := r.Failure; fail != nil {
		switch fail.Phase {
		case fuzztape.PhaseInit:
			if fail.Op != -1 {
				return fmt.Errorf("tapeview: init failure at operation %d", fail.Op)
			}
		case fuzztape.PhaseApply, fuzztape.PhaseCheck, fuzztape.PhaseCleanup:
			if fail.Op >= n || fail.Op < 0 && !(fail.Phase == fuzztape.PhaseCleanup && fail.Op == -1) {
				return fmt.Errorf("tapeview: invalid failure index %d", fail.Op)
			}
		default:
			return fmt.Errorf("tapeview: unknown failure phase %q", fail.Phase)
		}
		e.Phase, e.Op, e.Message = fail.Phase, &fail.Op, &fail.Message
	}
	if err := json.NewEncoder(w).Encode(e); err != nil {
		return fmt.Errorf("tapeview: write execution: %w", err)
	}
	return nil
}
