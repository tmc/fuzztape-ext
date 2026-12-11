package temporaltest

import (
	"fmt"
	"sort"
	"strings"
	"time"

	"github.com/tmc/fuzztape"
)

// Kind identifies the type of an external workflow [Event].
type Kind int

const (
	KindSignal Kind = iota
	KindUpdate
	KindQuery
	KindCancel
)

// String returns the lower-case name of k.
func (k Kind) String() string {
	switch k {
	case KindSignal:
		return "signal"
	case KindUpdate:
		return "update"
	case KindQuery:
		return "query"
	case KindCancel:
		return "cancel"
	default:
		return fmt.Sprintf("Kind(%d)", int(k))
	}
}

// Event is one external action injected at virtual time At during [Run].
type Event struct {
	At   time.Duration
	Kind Kind
	Name string
	Arg  any
}

// String formats e as a single timeline entry.
func (e Event) String() string {
	switch e.Kind {
	case KindCancel:
		return fmt.Sprintf("@%v cancel", e.At)
	case KindQuery:
		if e.Arg != nil {
			return fmt.Sprintf("@%v query %s(%v)", e.At, e.Name, e.Arg)
		}
		return fmt.Sprintf("@%v query %s", e.At, e.Name)
	default:
		if e.Arg != nil {
			return fmt.Sprintf("@%v %s %s(%v)", e.At, e.Kind, e.Name, e.Arg)
		}
		return fmt.Sprintf("@%v %s %s", e.At, e.Kind, e.Name)
	}
}

// ActivityOutcome is the pre-drawn result for one invocation of a mocked
// activity. The zero value succeeds immediately with the activity's zero
// return value.
type ActivityOutcome struct {
	Result any
	Err    error
	Delay  time.Duration
}

// String formats o concisely for failure timelines.
func (o ActivityOutcome) String() string {
	var parts []string
	if o.Err != nil {
		parts = append(parts, fmt.Sprintf("err=%v", o.Err))
	} else if o.Result != nil {
		parts = append(parts, fmt.Sprintf("ok=%v", o.Result))
	} else {
		parts = append(parts, "ok")
	}
	if o.Delay > 0 {
		parts = append(parts, fmt.Sprintf("delay=%v", o.Delay))
	}
	return strings.Join(parts, " ")
}

// Schedule is a complete, deterministic plan of timed workflow events and
// per-call activity outcomes drawn up front from a fuzztape tape.
type Schedule struct {
	Events     []Event
	Activities map[string][]ActivityOutcome
}

// String renders s as a readable multi-line timeline.
func (s Schedule) String() string {
	var b strings.Builder
	for i, ev := range s.Events {
		if i > 0 {
			b.WriteByte('\n')
		}
		b.WriteString(ev.String())
	}
	if len(s.Activities) > 0 {
		names := make([]string, 0, len(s.Activities))
		for name := range s.Activities {
			names = append(names, name)
		}
		sort.Strings(names)
		for _, name := range names {
			outs := s.Activities[name]
			if len(outs) == 0 {
				continue
			}
			if b.Len() > 0 {
				b.WriteByte('\n')
			}
			fmt.Fprintf(&b, "activity %s:", name)
			for i, o := range outs {
				fmt.Fprintf(&b, " [%d:%s]", i, o)
			}
		}
	}
	if b.Len() == 0 {
		return "(empty schedule)"
	}
	return b.String()
}

// SignalSpec describes a signal that [Draw] may emit.
type SignalSpec struct {
	Name string
	Arg  func(*fuzztape.T) any // optional; nil sends no payload
}

// UpdateSpec describes a workflow update that [Draw] may emit.
type UpdateSpec struct {
	Name string
	Arg  func(*fuzztape.T) any // optional; nil sends no payload
}

// ActivitySpec describes a mocked activity whose per-call outcomes are
// pre-drawn by [Draw].
type ActivitySpec struct {
	Name     string
	MaxCalls int // defaults to 4 when <= 0
	Draw     func(*fuzztape.T) ActivityOutcome
}

// Spec configures what [Draw] generates from a fuzztape tape.
type Spec struct {
	MaxEvents   int           // maximum external events; defaults to 8 when <= 0
	MaxStep     time.Duration // maximum virtual delay delta per event; defaults to 5s
	Signals     []SignalSpec
	Updates     []UpdateSpec
	Queries     []string
	AllowCancel bool
	Activities  []ActivitySpec
}

// Draw draws a [Schedule] up front from t's tape according to spec.
// Events are ordered by non-decreasing virtual time At. Smaller tape values
// produce fewer events, shorter delays, and zero (succeeding) activity outcomes,
// so fuzztape's shrinker reduces failing schedules cleanly.
func Draw(t *fuzztape.T, spec Spec) Schedule {
	maxEvents := spec.MaxEvents
	if maxEvents <= 0 {
		maxEvents = 8
	}
	maxStep := spec.MaxStep
	if maxStep <= 0 {
		maxStep = 5 * time.Second
	}

	type choice struct {
		kind Kind
		idx  int
	}
	var choices []choice
	for i := range spec.Signals {
		choices = append(choices, choice{KindSignal, i})
	}
	for i := range spec.Updates {
		choices = append(choices, choice{KindUpdate, i})
	}
	for i := range spec.Queries {
		choices = append(choices, choice{KindQuery, i})
	}
	if spec.AllowCancel {
		choices = append(choices, choice{KindCancel, 0})
	}

	var events []Event
	if len(choices) > 0 {
		n := t.IntN(maxEvents + 1)
		var at time.Duration
		cancelled := false
		// Step in 50ms virtual-time units (starting at 50ms) so delayed
		// callbacks do not race with initial activity goroutine startup at t=0.
		const unit = 50 * time.Millisecond
		maxUnits := int(maxStep / unit)
		if maxUnits < 1 {
			maxUnits = 1
		}
		for range n {
			delta := time.Duration(1+t.IntN(maxUnits)) * unit
			at += delta
			c := choices[t.IntN(len(choices))]
			switch c.kind {
			case KindSignal:
				ss := spec.Signals[c.idx]
				var arg any
				if ss.Arg != nil {
					arg = ss.Arg(t)
				}
				events = append(events, Event{At: at, Kind: KindSignal, Name: ss.Name, Arg: arg})
			case KindUpdate:
				us := spec.Updates[c.idx]
				var arg any
				if us.Arg != nil {
					arg = us.Arg(t)
				}
				events = append(events, Event{At: at, Kind: KindUpdate, Name: us.Name, Arg: arg})
			case KindQuery:
				events = append(events, Event{At: at, Kind: KindQuery, Name: spec.Queries[c.idx]})
			case KindCancel:
				if cancelled {
					continue
				}
				cancelled = true
				events = append(events, Event{At: at, Kind: KindCancel})
			}
		}
	}

	var acts map[string][]ActivityOutcome
	if len(spec.Activities) > 0 {
		acts = make(map[string][]ActivityOutcome, len(spec.Activities))
		for _, as := range spec.Activities {
			maxCalls := as.MaxCalls
			if maxCalls <= 0 {
				maxCalls = 4
			}
			k := t.IntN(maxCalls + 1)
			if k == 0 {
				continue
			}
			outs := make([]ActivityOutcome, k)
			for i := range k {
				if as.Draw != nil {
					outs[i] = as.Draw(t)
				}
			}
			acts[as.Name] = outs
		}
	}

	return Schedule{Events: events, Activities: acts}
}
