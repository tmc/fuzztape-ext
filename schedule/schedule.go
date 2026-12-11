package schedule

import (
	"fmt"
	"strings"
	"time"

	"github.com/tmc/fuzztape"
)

// Event is one scheduled item of type E at virtual time At.
// For untimed schedules, At is 0.
type Event[E any] struct {
	At    time.Duration
	Value E
}

// String formats e as "@<At> <Value>" when timed, or "<Value>" when At == 0.
func (e Event[E]) String() string {
	if e.At > 0 {
		return fmt.Sprintf("@%v %v", e.At, e.Value)
	}
	return fmt.Sprint(e.Value)
}

// Schedule is a deterministic sequence of [Event] values drawn up front from a
// fuzztape tape.
type Schedule[E any] struct {
	Events []Event[E]
}

// Len returns the number of events in s.
func (s Schedule[E]) Len() int { return len(s.Events) }

// String renders s as a readable multi-line timeline.
func (s Schedule[E]) String() string {
	if len(s.Events) == 0 {
		return "(empty schedule)"
	}
	var b strings.Builder
	for i, ev := range s.Events {
		if i > 0 {
			b.WriteByte('\n')
		}
		if ev.At > 0 {
			b.WriteString(ev.String())
		} else {
			fmt.Fprintf(&b, "%d: %v", i, ev.Value)
		}
	}
	return b.String()
}

// Timing controls virtual timestamps on events drawn by [Draw].
// When Unit <= 0, events are untimed (At == 0).
// When Unit > 0, each event advances At by 1..max(1, MaxStep/Unit) units,
// keeping timestamps monotonically increasing and strictly positive.
type Timing struct {
	Unit    time.Duration
	MaxStep time.Duration
}

// Draw draws up to maxEvents events up front from t using draw.
// If draw returns ok == false, that slot is omitted (useful for one-shot
// events such as cancellation). Smaller tape values yield fewer events and
// smaller delays, so fuzztape's shrinker reduces failing schedules cleanly.
func Draw[E any](t *fuzztape.T, maxEvents int, timing Timing, draw func(*fuzztape.T) (E, bool)) Schedule[E] {
	if maxEvents <= 0 || draw == nil {
		return Schedule[E]{}
	}
	n := t.IntN(maxEvents + 1)
	if n == 0 {
		return Schedule[E]{}
	}

	var maxUnits int
	if timing.Unit > 0 {
		maxUnits = int(timing.MaxStep / timing.Unit)
		if maxUnits < 1 {
			maxUnits = 1
		}
	}

	events := make([]Event[E], 0, n)
	var at time.Duration
	for range n {
		if timing.Unit > 0 {
			at += time.Duration(1+t.IntN(maxUnits)) * timing.Unit
		}
		v, ok := draw(t)
		if !ok {
			continue
		}
		events = append(events, Event[E]{At: at, Value: v})
	}
	return Schedule[E]{Events: events}
}

// DrawSlice draws between 0 and maxLen auxiliary items (such as pre-drawn
// activity outcomes or injected API faults) up front from t.
func DrawSlice[A any](t *fuzztape.T, maxLen int, draw func(*fuzztape.T) A) []A {
	if maxLen <= 0 || draw == nil {
		return nil
	}
	n := t.IntN(maxLen + 1)
	if n == 0 {
		return nil
	}
	out := make([]A, n)
	for i := range n {
		out[i] = draw(t)
	}
	return out
}
