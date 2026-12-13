package learn

import (
	"fmt"
	"math/rand/v2"

	"github.com/tmc/fuzztape-ext/statechart"
	miningv1 "github.com/tmc/sc/gen/mining/v1"
	"google.golang.org/protobuf/encoding/prototext"
	"google.golang.org/protobuf/types/known/structpb"
)

// A Trace is an input word and the system's output after each input.
type Trace struct {
	Events  []statechart.Event
	Outputs []string
}

// Record returns n traces of the systems from newSys on random words
// over inputs, of lengths minLen to maxLen, drawn from r.
func Record(newSys func() System, inputs []statechart.Event, n, minLen, maxLen int, r *rand.Rand) []Trace {
	traces := make([]Trace, n)
	for i := range traces {
		sys := newSys()
		k := minLen + r.IntN(maxLen-minLen+1)
		for range k {
			e := inputs[r.IntN(len(inputs))]
			traces[i].Events = append(traces[i].Events, e)
			traces[i].Outputs = append(traces[i].Outputs, sys.Step(e))
		}
	}
	return traces
}

// EventLog returns traces as a mining.v1 EventLog in protobuf text
// format, for sc conform: each a pinned trace named prefix-i whose
// every step records the observation out.
func EventLog(prefix string, traces []Trace) ([]byte, error) {
	log := new(miningv1.EventLog)
	for i, tr := range traces {
		ot := new(miningv1.ObservationTrace)
		for j, e := range tr.Events {
			attrs := map[string]*structpb.Value{
				"observe": structpb.NewStructValue(&structpb.Struct{Fields: map[string]*structpb.Value{
					Out: structpb.NewStringValue(tr.Outputs[j]),
				}}),
			}
			if len(e.Args) > 0 {
				p := map[string]*structpb.Value{}
				for k, v := range e.Args {
					p[k] = structpb.NewStringValue(v)
				}
				attrs["event"] = structpb.NewStructValue(&structpb.Struct{Fields: p})
			}
			ot.Observations = append(ot.Observations, &miningv1.Observation{
				Sequence:      uint64(j + 1),
				ObservedEvent: e.Name,
				Attributes:    &structpb.Struct{Fields: attrs},
			})
		}
		log.Traces = append(log.Traces, &miningv1.TraceReference{
			Id:       fmt.Sprintf("%s-%d", prefix, i),
			Trace:    &miningv1.TraceReference_ObservationTrace{ObservationTrace: ot},
			Metadata: &structpb.Struct{Fields: map[string]*structpb.Value{"status": structpb.NewStringValue("pinned")}},
		})
	}
	return prototext.MarshalOptions{Multiline: true}.Marshal(log)
}

// Agreement returns how many of traces h reproduces exactly.
func (h *Mealy) Agreement(traces []Trace) int {
	idx := map[string]int{}
	for i, e := range h.Inputs {
		idx[e.String()] = i
	}
	n := 0
outer:
	for _, tr := range traces {
		s := 0
		for j, e := range tr.Events {
			t := h.Trans[s][idx[e.String()]]
			if t.Output != tr.Outputs[j] {
				continue outer
			}
			s = t.Target
		}
		n++
	}
	return n
}
