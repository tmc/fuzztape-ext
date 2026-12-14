package mutant

import (
	"bytes"
	"fmt"

	"github.com/tmc/fuzztape"
)

// A Witness is a minimized input that fails a planted bug in the
// intended way and passes the machine without the bug, confirmed by
// replay.
type Witness struct {
	// Input is the shrunk input.
	Input []byte

	// Token is Input's replay token for the test named when the
	// witness was confirmed. Passing it to -fuzztape.replay runs the
	// input in that test.
	Token string

	// Plant and Control are the results of the last replay of Input on
	// the planted machine and on the control.
	Plant, Control fuzztape.Result
}

// Confirm shrinks input, which must fail plant the way fails accepts,
// and confirms the result. It returns an error unless all of these hold:
//
//   - input fails plant with fails true, and passes control;
//   - the shrunk input, decoded from its replay token for test, does the
//     same on each of replays runs (at least 1);
//   - plant applied at least one op before failing, so the witness is
//     not a failure of Init or of an empty sequence;
//   - control decoded the same ops with the same arguments as plant, up
//     to and including the op at which plant failed, so the two runs
//     compared the same operation.
//
// The last check needs ops whose arguments are recorded (see
// [fuzztape.NewRecordedOp] and [fuzztape.T.RecordArgs]); ops that record
// none compare by name alone.
//
// Like Exec, Confirm fails at PhaseInit for a machine that sets Bubble;
// run it inside a synctest bubble.
func Confirm[S any](test string, control, plant fuzztape.Machine[S], input []byte, fails func(fuzztape.Result) bool, replays int) (Witness, error) {
	if r := plant.Exec(input); r.Failure == nil {
		return Witness{}, fmt.Errorf("mutant: input does not fail the planted machine")
	} else if !fails(r) {
		return Witness{}, fmt.Errorf("mutant: input fails the planted machine the wrong way: %s, op %d: %s", r.Failure.Phase, r.Failure.Op, r.Failure.Message)
	}
	if r := control.Exec(input); r.Failure != nil {
		return Witness{}, fmt.Errorf("mutant: input fails the control: %s, op %d: %s", r.Failure.Phase, r.Failure.Op, r.Failure.Message)
	}
	shrunk := plant.Shrink(input, fails)
	w := Witness{Token: plant.EncodeReplayToken(test, shrunk)}
	name, data, err := fuzztape.DecodeReplayToken(w.Token)
	if err != nil {
		return Witness{}, fmt.Errorf("mutant: decode replay token: %w", err)
	}
	if name != test || !bytes.Equal(data, shrunk) {
		return Witness{}, fmt.Errorf("mutant: replay token does not round-trip: test %q, %d bytes; want %q, %d bytes", name, len(data), test, len(shrunk))
	}
	w.Input = data
	for i := range max(replays, 1) {
		w.Plant, w.Control = plant.Exec(data), control.Exec(data)
		if err := check(w.Plant, w.Control, fails); err != nil {
			return Witness{}, fmt.Errorf("mutant: replay %d of %d-byte witness: %w", i+1, len(data), err)
		}
	}
	return w, nil
}

// check reports why p and c are not a witness pair.
func check(p, c fuzztape.Result, fails func(fuzztape.Result) bool) error {
	if p.Failure == nil {
		return fmt.Errorf("planted machine passed")
	}
	if !fails(p) {
		return fmt.Errorf("planted machine failed the wrong way: %s, op %d: %s", p.Failure.Phase, p.Failure.Op, p.Failure.Message)
	}
	if c.Failure != nil {
		return fmt.Errorf("control failed: %s, op %d: %s", c.Failure.Phase, c.Failure.Op, c.Failure.Message)
	}
	applied := 0
	for _, r := range p.Records {
		if r.Outcome == fuzztape.Applied {
			applied++
		}
	}
	if applied == 0 && !(p.Failure.Phase == fuzztape.PhaseApply && len(p.Records) > 0) {
		return fmt.Errorf("planted machine failed before applying any op (%s)", p.Failure.Phase)
	}
	last := min(max(p.Failure.Op, 0), len(p.Records)-1)
	if last >= len(c.Records) {
		return fmt.Errorf("control decoded %d ops, planted machine failed at op %d", len(c.Records), last)
	}
	for i := 0; i <= last; i++ {
		pr, cr := p.Records[i], c.Records[i]
		if pr.Name != cr.Name || pr.Args != cr.Args {
			return fmt.Errorf("op %d differs: planted %s(%s), control %s(%s)", i, pr.Name, pr.Args, cr.Name, cr.Args)
		}
	}
	return nil
}
