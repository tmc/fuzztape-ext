package mutant_test

import (
	"fmt"

	"github.com/tmc/fuzztape"
	"github.com/tmc/fuzztape-exp/mutant"
)

type stack struct {
	xs  []byte
	bug bool // Pop returns the bottom element instead of the top
}

func (s *stack) push(b byte) { s.xs = append(s.xs, b) }

func (s *stack) pop() byte {
	i := len(s.xs) - 1
	if s.bug {
		i = 0
	}
	b := s.xs[i]
	s.xs = append(s.xs[:i], s.xs[i+1:]...)
	return b
}

// stackMachine checks a stack against a slice model.
func stackMachine(bug bool) fuzztape.Machine[*stack] {
	var model []byte
	return fuzztape.Machine[*stack]{
		Init: func(*fuzztape.T) *stack { model = nil; return &stack{bug: bug} },
		Ops: []fuzztape.Op[*stack]{
			{Name: "push", Apply: func(t *fuzztape.T, s *stack) {
				b := t.Byte()
				s.push(b)
				model = append(model, b)
			}},
			{Name: "pop", When: func(s *stack) bool { return len(s.xs) > 0 },
				Apply: func(t *fuzztape.T, s *stack) {
					want := model[len(model)-1]
					model = model[:len(model)-1]
					if got := s.pop(); got != want {
						t.Fatalf("pop = %d, want %d", got, want)
					}
				}},
		},
	}
}

// Catch finds an input on which the planted bug fails the property. In
// a test, mutant.Require runs this for each plant, and first checks
// that the unplanted machine passes the same inputs.
func ExampleCatch() {
	_, _, ok := mutant.Catch(stackMachine(false), 100, 1)
	fmt.Println("correct stack fails:", ok)
	_, r, ok := mutant.Catch(stackMachine(true), 100, 1)
	fmt.Println("buggy stack fails:", ok, r.Failure.Phase)
	// Output:
	// correct stack fails: false
	// buggy stack fails: true apply
}

// Score reports how many planted bugs the property catches.
func ExampleScore() {
	rep := mutant.Score(stackMachine(false), 100, 1,
		mutant.Plant[*stack]{Name: "pop returns the bottom", Machine: stackMachine(true)},
	)
	fmt.Printf("kill rate %.0f%%, survivors %q\n", 100*rep.KillRate(), rep.Survivors())
	// Output:
	// kill rate 100%, survivors []
}

func ExampleReport_KillRate() {
	rep := mutant.Score(stackMachine(false), 100, 1,
		mutant.Plant[*stack]{Name: "pop returns the bottom", Machine: stackMachine(true)},
		mutant.Plant[*stack]{Name: "no-op plant", Machine: stackMachine(false)},
	)
	fmt.Printf("%.1f\n", rep.KillRate())
	// Output:
	// 0.5
}

func ExampleReport_Survivors() {
	rep := mutant.Score(stackMachine(false), 100, 1,
		mutant.Plant[*stack]{Name: "pop returns the bottom", Machine: stackMachine(true)},
		mutant.Plant[*stack]{Name: "no-op plant", Machine: stackMachine(false)},
	)
	fmt.Println(rep.Survivors())
	// Output:
	// [no-op plant]
}
