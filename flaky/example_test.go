package flaky_test

import (
	"fmt"

	"github.com/tmc/fuzztape"
	"github.com/tmc/fuzztape-ext/flaky"
)

func Example() {
	m := fuzztape.Machine[int]{
		MaxOps: 4,
		Init:   func(*fuzztape.T) int { return 0 },
		Ops: []fuzztape.Op[int]{
			{Name: "check", Apply: func(t *fuzztape.T, _ int) {
				if t.Byte() == 7 {
					t.Fatalf("hit 7")
				}
			}},
		},
	}
	rate := flaky.Replay(m, []byte{0, 7}, 5)
	fmt.Println(rate)
	// Output:
	// 5/5 (100%)
}

func ExampleRate_String() {
	fmt.Println(flaky.Rate{Hits: 4, Trials: 5})
	// Output:
	// 4/5 (80%)
}

func ExampleRate_Fraction() {
	fmt.Printf("%.2f\n", flaky.Rate{Hits: 3, Trials: 5}.Fraction())
	// Output:
	// 0.60
}

func ExampleDecodeToken() {
	// Token encoding 0-byte tape with seed 0.
	_, _, err := flaky.DecodeToken("invalid")
	fmt.Println(err != nil)
	// Output:
	// true
}

func ExampleReplay() {
	m := fuzztape.Machine[int]{
		MaxOps: 1,
		Init:   func(*fuzztape.T) int { return 0 },
		Ops:    []fuzztape.Op[int]{{Name: "fail", Apply: func(t *fuzztape.T, _ int) { t.Fatalf("boom") }}},
	}
	fmt.Println(flaky.Replay(m, []byte{0}, 3))
	// Output:
	// 3/3 (100%)
}

func ExampleReplayToken() {
	m := fuzztape.Machine[int]{
		MaxOps: 1,
		Init:   func(*fuzztape.T) int { return 0 },
		Ops:    []fuzztape.Op[int]{{Name: "noop", Apply: func(*fuzztape.T, int) {}}},
	}
	_, err := flaky.ReplayToken(m, "bad_token", 3)
	fmt.Println(err != nil)
	// Output:
	// true
}

func ExampleShrink() {
	m := fuzztape.Machine[int]{
		MaxOps: 8,
		Init:   func(*fuzztape.T) int { return 0 },
		Ops: []fuzztape.Op[int]{
			{Name: "draw", Apply: func(t *fuzztape.T, _ int) {
				if t.Byte() == 42 {
					t.Fatalf("found 42")
				}
			}},
		},
	}
	res := flaky.Shrink(m, []byte{0, 1, 0, 2, 0, 42, 0, 9}, flaky.ShrinkOptions{Trials: 3, MinHits: 2})
	fmt.Println(len(res.Shrunk) < len(res.Original), res.ShrunkRate.Hits >= 2)
	// Output:
	// true true
}
