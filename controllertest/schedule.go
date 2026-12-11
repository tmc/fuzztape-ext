package controllertest

import (
	"fmt"
	"strings"
	"time"

	"github.com/tmc/fuzztape"
	"k8s.io/apimachinery/pkg/types"
)

// Kind identifies the type of a scheduled controller [Step].
type Kind int

const (
	// KindApply runs a user-defined external mutation against the live store.
	KindApply Kind = iota
	// KindDelete deletes the target object (setting DeletionTimestamp when
	// finalizers are present).
	KindDelete
	// KindReconcile invokes Reconcile once against the current client view.
	KindReconcile
	// KindSyncCache refreshes the stale cache snapshot from the live store.
	KindSyncCache
	// KindAdvanceClock advances the fake clock by Step.Delay.
	KindAdvanceClock
)

// String returns the lower-case name of k.
func (k Kind) String() string {
	switch k {
	case KindApply:
		return "apply"
	case KindDelete:
		return "delete"
	case KindReconcile:
		return "reconcile"
	case KindSyncCache:
		return "sync-cache"
	case KindAdvanceClock:
		return "advance-clock"
	default:
		return fmt.Sprintf("Kind(%d)", int(k))
	}
}

// FaultKind identifies an injected Kubernetes API error.
type FaultKind int

const (
	FaultNone FaultKind = iota
	FaultConflict
	FaultAlreadyExists
	FaultNotFound
	FaultTransient
)

// String returns the lower-case name of f.
func (f FaultKind) String() string {
	switch f {
	case FaultNone:
		return "none"
	case FaultConflict:
		return "conflict"
	case FaultAlreadyExists:
		return "already-exists"
	case FaultNotFound:
		return "not-found"
	case FaultTransient:
		return "transient"
	default:
		return fmt.Sprintf("FaultKind(%d)", int(f))
	}
}

// FaultOp identifies which client operation a [Fault] targets.
type FaultOp string

const (
	OpCreate       FaultOp = "create"
	OpUpdate       FaultOp = "update"
	OpStatusUpdate FaultOp = "status_update"
	OpDelete       FaultOp = "delete"
	OpGet          FaultOp = "get"
	OpList         FaultOp = "list"
)

// Fault is one pre-drawn API error injected on the next matching client call.
type Fault struct {
	Op   FaultOp
	Kind FaultKind
}

// String formats f concisely for schedule timelines.
func (f Fault) String() string {
	return fmt.Sprintf("%s:%s", f.Op, f.Kind)
}

// Step is one scheduled action in a [Schedule].
type Step struct {
	Kind   Kind
	Action string
	Arg    any
	Target types.NamespacedName
	Delay  time.Duration
	Stale  bool // for KindReconcile: read from lagging cache snapshot
}

// String formats s as a single timeline entry.
func (s Step) String() string {
	switch s.Kind {
	case KindApply:
		if s.Arg != nil {
			return fmt.Sprintf("apply %s(%v)", s.Action, s.Arg)
		}
		return fmt.Sprintf("apply %s", s.Action)
	case KindDelete:
		return fmt.Sprintf("delete %s", s.Target)
	case KindReconcile:
		if s.Stale {
			return fmt.Sprintf("reconcile %s [stale]", s.Target)
		}
		return fmt.Sprintf("reconcile %s", s.Target)
	case KindSyncCache:
		return "sync-cache"
	case KindAdvanceClock:
		return fmt.Sprintf("advance-clock %v", s.Delay)
	default:
		return s.Kind.String()
	}
}

// Schedule is a complete, deterministic plan of external mutations, reconciles,
// stale-cache toggles, clock advances, and API faults drawn up front from a
// fuzztape tape.
type Schedule struct {
	Steps  []Step
	Faults []Fault
}

// String renders s as a readable multi-line timeline.
func (s Schedule) String() string {
	var b strings.Builder
	for i, st := range s.Steps {
		if i > 0 {
			b.WriteByte('\n')
		}
		fmt.Fprintf(&b, "%2d: %s", i, st)
	}
	if len(s.Faults) > 0 {
		if b.Len() > 0 {
			b.WriteByte('\n')
		}
		parts := make([]string, len(s.Faults))
		for i, f := range s.Faults {
			parts[i] = f.String()
		}
		fmt.Fprintf(&b, "faults: [%s]", strings.Join(parts, ", "))
	}
	return b.String()
}

// ActionSpec describes one external mutation that [Draw] may schedule.
type ActionSpec struct {
	Name string
	Draw func(t *fuzztape.T) any
}

// Spec configures what [Draw] generates.
type Spec struct {
	Target          types.NamespacedName
	MaxSteps        int
	MaxFaults       int
	Actions         []ActionSpec
	AllowDelete     bool
	AllowStaleCache bool
	AllowFaults     bool
	FaultOps        []FaultOp // defaults to create, update, status_update, delete
}

var defaultFaultOps = []FaultOp{
	OpCreate,
	OpUpdate,
	OpStatusUpdate,
	OpDelete,
}

var faultKindsByOp = map[FaultOp][]FaultKind{
	OpCreate:       {FaultAlreadyExists, FaultTransient},
	OpUpdate:       {FaultConflict, FaultNotFound, FaultTransient},
	OpStatusUpdate: {FaultConflict, FaultNotFound, FaultTransient},
	OpDelete:       {FaultNotFound, FaultTransient},
	OpGet:          {FaultNotFound, FaultTransient},
	OpList:         {FaultTransient},
}

// Draw draws a deterministic [Schedule] from t according to spec.
// All randomness is consumed here so [Run] and its fault interceptors never
// touch the tape.
func Draw(t *fuzztape.T, spec Spec) Schedule {
	maxSteps := spec.MaxSteps
	if maxSteps <= 0 {
		maxSteps = 10
	}
	nSteps := 1 + t.IntN(maxSteps)

	var kinds []Kind
	if len(spec.Actions) > 0 {
		kinds = append(kinds, KindApply)
	}
	kinds = append(kinds, KindReconcile)
	if spec.AllowDelete {
		kinds = append(kinds, KindDelete)
	}
	if spec.AllowStaleCache {
		kinds = append(kinds, KindSyncCache)
	}
	kinds = append(kinds, KindAdvanceClock)

	steps := make([]Step, 0, nSteps)
	for range nSteps {
		k := fuzztape.Pick(t, kinds)
		st := Step{Kind: k, Target: spec.Target}
		switch k {
		case KindApply:
			act := fuzztape.Pick(t, spec.Actions)
			st.Action = act.Name
			if act.Draw != nil {
				st.Arg = act.Draw(t)
			}
		case KindReconcile:
			if spec.AllowStaleCache {
				st.Stale = t.IntN(2) == 1
			}
		case KindAdvanceClock:
			st.Delay = time.Duration(1+t.IntN(10)) * time.Second
		}
		steps = append(steps, st)
	}

	var faults []Fault
	if spec.AllowFaults {
		maxFaults := spec.MaxFaults
		if maxFaults <= 0 {
			maxFaults = 4
		}
		nFaults := t.IntN(maxFaults + 1)
		ops := spec.FaultOps
		if len(ops) == 0 {
			ops = defaultFaultOps
		}
		faults = make([]Fault, 0, nFaults)
		for range nFaults {
			op := fuzztape.Pick(t, ops)
			choices := faultKindsByOp[op]
			if len(choices) == 0 {
				choices = []FaultKind{FaultTransient}
			}
			fk := fuzztape.Pick(t, choices)
			faults = append(faults, Fault{Op: op, Kind: fk})
		}
	}

	return Schedule{Steps: steps, Faults: faults}
}
