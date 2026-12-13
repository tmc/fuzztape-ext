package statechart_test

import (
	"fmt"
	"log"

	"github.com/tmc/fuzztape"
	"github.com/tmc/fuzztape-ext/statechart"
)

// turnstileChart is a coin-operated turnstile. Every event is handled
// in every state: a push while locked and a coin while unlocked are
// named transitions that change nothing.
const turnstileChart = `
name: "Turnstile"
events { label: "coin" }
events { label: "push" }
observations {
  name: "door"
  expression { source: "in_state('Unlocked') ? 'unlocked' : 'locked'" }
}
root_state {
  label: "__root__"
  type: STATE_TYPE_OR
  children { label: "Locked" type: STATE_TYPE_BASIC is_initial: true }
  children { label: "Unlocked" type: STATE_TYPE_BASIC }
}
transitions { label: "unlock" from: "Locked" to: "Unlocked" event: "coin" }
transitions { label: "push-locked" from: "Locked" event: "push" }
transitions { label: "pass" from: "Unlocked" to: "Locked" event: "push" }
transitions { label: "coin-unlocked" from: "Unlocked" event: "coin" }
`

// turnstile is the system under test. It has a bug: a coin while
// unlocked locks it again.
type turnstile struct{ unlocked bool }

type turnstileAdapter struct{}

func (turnstileAdapter) Init(*fuzztape.T) *turnstile          { return new(turnstile) }
func (turnstileAdapter) Events(*turnstile) []statechart.Event { return nil }

func (turnstileAdapter) Apply(t *fuzztape.T, s *turnstile, e statechart.Event) {
	switch e.Name {
	case "coin":
		s.unlocked = !s.unlocked
	case "push":
		s.unlocked = false
	}
}

func (turnstileAdapter) Observe(t *fuzztape.T, s *turnstile, name string) string {
	if s.unlocked {
		return "unlocked"
	}
	return "locked"
}

func Example() {
	c, err := statechart.Parse([]byte(turnstileChart))
	if err != nil {
		log.Fatal(err)
	}
	m := statechart.Machine(c, turnstileAdapter{})
	// Under go test, m.Run(t, 1000) searches for and shrinks a failing
	// input. Exec runs one input: here, coin then coin.
	res := m.Exec([]byte{0, 0, 0, 0})
	fmt.Println(res.Failure)
	// Output:
	// check (op 1): door: system "locked", chart "unlocked" in [Unlocked __root__]
}

func ExampleModel_Step() {
	c, err := statechart.Parse([]byte(turnstileChart))
	if err != nil {
		log.Fatal(err)
	}
	m, err := c.Start()
	if err != nil {
		log.Fatal(err)
	}
	for _, e := range []statechart.Event{{Name: "coin"}, {Name: "coin"}, {Name: "push"}, {Name: "kick"}} {
		fired, err := m.Step(e)
		if err != nil {
			fmt.Println("error:", err)
			continue
		}
		door, err := m.Observe("door")
		if err != nil {
			log.Fatal(err)
		}
		fmt.Println(e, fired, door)
	}
	// Output:
	// coin [unlock] unlocked
	// coin [coin-unlocked] unlocked
	// push [pass] locked
	// error: kick: unspecified in [Locked __root__]
}

func ExamplePair_String() {
	c, err := statechart.Parse([]byte(turnstileChart))
	if err != nil {
		log.Fatal(err)
	}
	m, err := c.Start()
	if err != nil {
		log.Fatal(err)
	}
	p := &statechart.Pair[*turnstile]{Model: m, System: new(turnstile)}
	fmt.Println(p)
	if _, err := m.Step(statechart.Event{Name: "coin"}); err != nil {
		log.Fatal(err)
	}
	fmt.Println(p)
	// Output:
	// [Locked __root__]
	// [Unlocked __root__]
}
