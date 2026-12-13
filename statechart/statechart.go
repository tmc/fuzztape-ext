package statechart

import (
	"fmt"
	"maps"
	"slices"
	"strings"

	"github.com/tmc/sc"
	semantics "github.com/tmc/sc/semantics/v1"
	"google.golang.org/protobuf/encoding/prototext"
	"google.golang.org/protobuf/types/known/structpb"
)

// A Chart is a validated statechart and its event alphabet.
type Chart struct {
	sc           *semantics.Statechart
	events       []Event
	observations []string
}

// Parse returns the chart in text, a statecharts.v1.Statechart in
// protobuf text format.
func Parse(text []byte) (*Chart, error) {
	pb := new(sc.Statechart)
	if err := prototext.Unmarshal(text, pb); err != nil {
		return nil, fmt.Errorf("parse chart: %w", err)
	}
	return New(pb)
}

// New returns the chart pb after validating it. Each parameter of each
// event in pb must declare its values as a list of strings.
func New(pb *sc.Statechart) (*Chart, error) {
	c := &Chart{sc: semantics.NewStatechart(pb)}
	if err := c.sc.Validate(); err != nil {
		return nil, fmt.Errorf("validate chart: %w", err)
	}
	for _, e := range pb.GetEvents() {
		fields := e.GetParameters().GetFields()
		keys := slices.Sorted(maps.Keys(fields))
		// The product of the parameters' values, the last key varying
		// fastest.
		combos := []map[string]string{{}}
		for _, k := range keys {
			list := fields[k].GetListValue()
			if list == nil {
				return nil, fmt.Errorf("event %s: parameter %s: values are not a list", e.GetLabel(), k)
			}
			var next []map[string]string
			for _, m := range combos {
				for _, v := range list.GetValues() {
					s, ok := v.GetKind().(*structpb.Value_StringValue)
					if !ok {
						return nil, fmt.Errorf("event %s: parameter %s: value %v is not a string", e.GetLabel(), k, v.AsInterface())
					}
					n := make(map[string]string, len(m)+1)
					for kk, vv := range m {
						n[kk] = vv
					}
					n[k] = s.StringValue
					next = append(next, n)
				}
			}
			combos = next
		}
		for _, args := range combos {
			c.events = append(c.events, Event{Name: e.GetLabel(), Args: args})
		}
	}
	for _, o := range pb.GetObservations() {
		c.observations = append(c.observations, o.GetName())
	}
	return c, nil
}

// Events returns the chart's alphabet: each event with each combination
// of its parameters' values, in a fixed order. The caller must not
// modify it.
func (c *Chart) Events() []Event { return c.events }

// Observations returns the names of the chart's observations.
func (c *Chart) Observations() []string { return slices.Clone(c.observations) }

// An Event is an event name and a value for each of its parameters.
type Event struct {
	Name string
	Args map[string]string
}

// String returns e as name(k=v,...), with the parameters sorted by name,
// or as name alone if e has none.
func (e Event) String() string {
	if len(e.Args) == 0 {
		return e.Name
	}
	var b strings.Builder
	b.WriteString(e.Name)
	b.WriteByte('(')
	for i, k := range slices.Sorted(maps.Keys(e.Args)) {
		if i > 0 {
			b.WriteByte(',')
		}
		b.WriteString(k + "=" + e.Args[k])
	}
	b.WriteByte(')')
	return b.String()
}

func (e Event) proto() *sc.Event {
	ev := &sc.Event{Label: e.Name}
	if len(e.Args) > 0 {
		f := make(map[string]*structpb.Value, len(e.Args))
		for k, v := range e.Args {
			f[k] = structpb.NewStringValue(v)
		}
		ev.Parameters = &structpb.Struct{Fields: f}
	}
	return ev
}

// A Model is a running instance of a chart.
type Model struct {
	m *semantics.MachineWrapper
}

// Start returns a new instance of c in its initial configuration, with
// the chart's variables as its context.
func (c *Chart) Start() (*Model, error) {
	m, err := semantics.NewMachine(c.sc, "model", nil)
	if err != nil {
		return nil, fmt.Errorf("start chart: %w", err)
	}
	if err := m.Start(); err != nil {
		return nil, fmt.Errorf("start chart: %w", err)
	}
	return &Model{m: m}, nil
}

// Step processes e as one macrostep and returns the labels of the
// transitions it fired. It is strict: an event that fires no transition
// is an error, as is a guard or action that fails to evaluate.
func (m *Model) Step(e Event) (fired []string, err error) {
	m.m.ClearErrors()
	n := len(m.m.GetStepHistory())
	ok, err := m.m.StepEvent(e.proto())
	if err != nil {
		return nil, fmt.Errorf("%v: %w", e, err)
	}
	if errs := m.m.GetErrors(); len(errs) > 0 {
		return nil, fmt.Errorf("%v: %v", e, errs)
	}
	for _, st := range m.m.GetStepHistory()[n:] {
		for _, t := range st.GetTransitions() {
			fired = append(fired, t.GetLabel())
		}
	}
	if !ok || len(fired) == 0 {
		return nil, fmt.Errorf("%v: unspecified in %v", e, m.States())
	}
	return fired, nil
}

// Observe evaluates the observation name, which must be a string.
func (m *Model) Observe(name string) (string, error) {
	v, err := m.m.Observe(name)
	if err != nil {
		return "", err
	}
	s, ok := v.(string)
	if !ok {
		return "", fmt.Errorf("observation %s: got %T, want string", name, v)
	}
	return s, nil
}

// States returns the labels of the active states, sorted.
func (m *Model) States() []string {
	var s []string
	for _, r := range m.m.GetCurrentConfiguration().GetStates() {
		s = append(s, r.GetLabel())
	}
	slices.Sort(s)
	return s
}
