package netemtest_test

import (
	"fmt"
	"time"

	"github.com/tmc/fuzztape"
	"github.com/tmc/fuzztape-exp/netemtest"
)

func Example() {
	type state struct{ link *netemtest.Link }
	op := netemtest.Op("netem", func(s *state) *netemtest.Link { return s.link }, netemtest.Menu)
	fmt.Println(op.Name, len(netemtest.Menu), netemtest.Menu[0])
	// Output:
	// netem 10 none
}

func ExampleImpairment_String() {
	fmt.Println(netemtest.Impairment{})
	fmt.Println(netemtest.Impairment{Delay: 50 * time.Millisecond, Loss: 10})
	// Output:
	// none
	// delay 50ms loss 10%
}

func ExampleLink_Current() {
	l := &netemtest.Link{Dev: "lo", Seed: 1}
	fmt.Println(l.Current())
	// Output:
	// none
}

func ExampleOp() {
	type state struct{ link *netemtest.Link }
	var op fuzztape.Op[*state] = netemtest.Op(
		"impair",
		func(s *state) *netemtest.Link { return s.link },
		[]netemtest.Impairment{{}, {Loss: 25}},
	)
	fmt.Println(op.Name)
	// Output:
	// impair
}

func ExampleAvailable() {
	// Run only inside an isolated network namespace or container.
	if err := netemtest.Available("lo"); err != nil {
		fmt.Println("unavailable:", err)
	}
}

func ExampleLink_Setup() {
	l := &netemtest.Link{Dev: "lo", Seed: 1}
	if err := l.Setup(); err != nil {
		fmt.Println(err)
	}
}

func ExampleLink_Set() {
	l := &netemtest.Link{Dev: "lo", Seed: 1}
	if err := l.Set(netemtest.Impairment{Delay: 50 * time.Millisecond}); err != nil {
		fmt.Println(err)
	}
}

func ExampleLink_Clear() {
	l := &netemtest.Link{Dev: "lo", Seed: 1}
	if err := l.Clear(); err != nil {
		fmt.Println(err)
	}
}

func ExampleLink_Stats() {
	l := &netemtest.Link{Dev: "lo", Seed: 1}
	sent, dropped, err := l.Stats()
	if err == nil {
		fmt.Println(sent, dropped)
	}
}
