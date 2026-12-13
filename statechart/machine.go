package statechart

import (
	"fmt"

	"github.com/tmc/fuzztape"
)

// An Adapter connects a system under test, of type S, to a chart's
// events and observations.
type Adapter[S any] interface {
	// Init returns a fresh system.
	Init(t *fuzztape.T) S
	// Events returns the events the system offers in its current
	// state, or nil to offer every event in the chart's alphabet. An
	// empty, non-nil result offers none, which ends the sequence. It
	// may be called more than once per op and must return the same
	// events each time for the same state.
	Events(s S) []Event
	// Apply applies e to the system.
	Apply(t *fuzztape.T, s S, e Event)
	// Observe returns the system's value for the chart's observation
	// name, in the form the chart's expression produces.
	Observe(t *fuzztape.T, s S, name string) string
}

// A Pair is the state of one case of a [Machine]: an instance of the
// chart and the system under test.
type Pair[S any] struct {
	Model  *Model
	System S
}

// String returns the chart's active states, sorted, as in
// "[Locked __root__]". A shrunk replay prints it after each op.
func (p *Pair[S]) String() string { return fmt.Sprint(p.Model.States()) }

// Machine returns a machine that tests the system a adapts against c.
//
// Its one op, "event", draws an event from a.Events, or from c's
// alphabet if that returns nil. It steps the chart first, failing if the
// chart does not handle the event (see [Model.Step]), reports each
// transition fired to [fuzztape.T.Target], and then applies the event to
// the system. Its Check fails if any of c's observations differs from
// the system's.
//
// The machine's MaxOps and Name are unset; the caller may set them, and
// any other field, on the result.
func Machine[S any](c *Chart, a Adapter[S]) fuzztape.Machine[*Pair[S]] {
	events := func(p *Pair[S]) []Event {
		if ev := a.Events(p.System); ev != nil {
			return ev
		}
		return c.events
	}
	step := func(t *fuzztape.T, p *Pair[S], e Event) {
		fired, err := p.Model.Step(e)
		if err != nil {
			t.Fatalf("chart: %v", err)
		}
		t.Logf("%v: %v", e, fired)
		for _, label := range fired {
			t.Target(1, "transition "+label)
		}
		a.Apply(t, p.System, e)
	}
	return fuzztape.Machine[*Pair[S]]{
		Init: func(t *fuzztape.T) *Pair[S] {
			m, err := c.Start()
			if err != nil {
				t.Fatalf("%v", err)
			}
			return &Pair[S]{Model: m, System: a.Init(t)}
		},
		Ops: []fuzztape.Op[*Pair[S]]{fuzztape.OpOver("event", events, step)},
		Check: func(t *fuzztape.T, p *Pair[S]) {
			for _, name := range c.observations {
				want, err := p.Model.Observe(name)
				if err != nil {
					t.Fatalf("chart: %v", err)
				}
				if got := a.Observe(t, p.System, name); got != want {
					t.Fatalf("%s: system %q, chart %q in %v", name, got, want, p.Model.States())
				}
			}
		},
	}
}
