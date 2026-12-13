package timeline_test

import (
	"fmt"
	"testing"
	"time"

	"github.com/tmc/fuzztape"
	"github.com/tmc/fuzztape-ext/timeline"
)

func Example() {
	ft := fuzztape.NewT(new(testing.T), []byte{1, 0, 0})
	s := timeline.Draw(ft, 4, timeline.Timing{Unit: 50 * time.Millisecond, MaxStep: 200 * time.Millisecond}, func(ft *fuzztape.T) (string, bool) {
		return "signal", true
	})
	fmt.Println(s.Len(), s)
	// Output:
	// 1 @50ms signal
}

func ExampleEvent_String() {
	fmt.Println(timeline.Event[string]{At: 100 * time.Millisecond, Value: "cancel"})
	fmt.Println(timeline.Event[string]{Value: "write"})
	// Output:
	// @100ms cancel
	// write
}

func ExampleSchedule_String() {
	s := timeline.Schedule[string]{
		Events: []timeline.Event[string]{
			{Value: "write"},
			{Value: "check"},
		},
	}
	fmt.Println(s)
	// Output:
	// 0: write
	// 1: check
}

func ExampleSchedule_Len() {
	s := timeline.Schedule[string]{Events: []timeline.Event[string]{{Value: "a"}}}
	fmt.Println(s.Len())
	// Output:
	// 1
}

func ExampleDraw() {
	ft := fuzztape.NewT(new(testing.T), []byte{0})
	s := timeline.Draw(ft, 4, timeline.Timing{}, func(*fuzztape.T) (string, bool) { return "op", true })
	fmt.Println(s)
	// Output:
	// (empty schedule)
}

func ExampleDrawSlice() {
	ft := fuzztape.NewT(new(testing.T), []byte{2, 0, 1})
	got := timeline.DrawSlice(ft, 4, func(ft *fuzztape.T) int { return ft.IntN(5) })
	fmt.Println(len(got) <= 4)
	// Output:
	// true
}
