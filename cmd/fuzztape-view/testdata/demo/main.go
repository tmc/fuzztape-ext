// Command demo records three small, intentionally broken machines.
// It emits the input and the result of Machine.Shrink for each one.
package main

import (
	"bytes"
	"encoding/json"
	"fmt"
	"log"
	"os"

	ft "github.com/tmc/fuzztape"
	"github.com/tmc/fuzztape-exp/tapeview"
)

type study struct {
	Label       string          `json:"label"`
	Title       string          `json:"title"`
	Description string          `json:"description"`
	Original    json.RawMessage `json:"original"`
	Reduced     json.RawMessage `json:"reduced"`
}

// Each example provides printable state separately. Exec does not collect it.
func record[S any](name string, m ft.Machine[S], data []byte, states *[]string) json.RawMessage {
	*states = nil
	r := m.Exec(data)
	if r.Failure == nil || len(*states) != len(r.Records) {
		log.Fatalf("%s: unexpected execution: %+v", name, r)
	}
	for i, s := range *states {
		r.Records[i].State = s
	}
	var buf bytes.Buffer
	if err := tapeview.Write(&buf, name, data, r); err != nil {
		log.Fatal(err)
	}
	return buf.Bytes()
}

func run[S any](name string, c study, m ft.Machine[S], data []byte, states *[]string) study {
	c.Original = record(name, m, data, states)
	small := m.Shrink(data, nil)
	c.Reduced = record(name, m, small, states)
	return c
}

func cache() study {
	type cache struct {
		now, timer, expires int
		present             bool
	}
	var states []string
	snapshot := func(s *cache) {
		value := "absent"
		if s.present {
			value = "present"
		}
		state := fmt.Sprintf("Tick %d · Key %s", s.now, value)
		if s.expires > 0 {
			state += fmt.Sprintf("\nTimer %d · Expires at %d", s.timer, s.expires)
		}
		states = append(states, state)
	}
	m := ft.Machine[*cache]{
		Init: func(*ft.T) *cache { return new(cache) },
		Ops: []ft.Op[*cache]{
			{Name: "put", Apply: func(t *ft.T, s *cache) {
				ttl := int(t.Byte()%8) + 1
				t.RecordArgs(fmt.Sprintf("ttl = %d", ttl))
				if !s.present {
					s.timer = s.now + ttl
				} // Bug: a refresh leaves the old timer armed.
				s.expires = s.now + ttl
				s.present = true
				snapshot(s)
			}},
			{Name: "tick", Apply: func(t *ft.T, s *cache) {
				s.now++
				if s.now >= s.timer {
					s.present = false
				}
				snapshot(s)
			}},
			{Name: "read", Apply: func(t *ft.T, s *cache) {
				snapshot(s)
				if !s.present {
					t.Rejectf("the cache is empty")
				}
			}},
		},
		Check: func(t *ft.T, s *cache) {
			if !s.present && s.now < s.expires {
				t.Fatalf("Key disappeared at tick %d. It should live until tick %d.", s.now, s.expires)
			}
		},
	}
	return run("TestCache", study{Label: "Cache expiry", Title: "A stale timer", Description: "Refreshing a key extends its life. Step through the writes to see when the timer and the expiry time diverge."}, m, []byte{2, 0, 0x31, 2, 1, 1, 0, 0x68, 0, 0x55, 2, 1}, &states)
}

func stack() study {
	type stack struct {
		values []byte
		size   int
	}
	var states []string
	snapshot := func(s *stack) {
		states = append(states, fmt.Sprintf("Stack %v   ·   Size %d", s.values, s.size))
	}
	m := ft.Machine[*stack]{
		Init: func(*ft.T) *stack { return new(stack) },
		Ops: []ft.Op[*stack]{
			{Name: "push", Apply: func(t *ft.T, s *stack) {
				v := t.Byte()
				t.RecordArgs(fmt.Sprint(v))
				s.values = append(s.values, v)
				s.size++
				snapshot(s)
			}},
			{Name: "pop", Apply: func(t *ft.T, s *stack) {
				defer snapshot(s)
				if len(s.values) == 0 {
					t.Rejectf("the stack is empty")
				}
				s.values = s.values[:len(s.values)-1]
				s.size--
			}},
			{Name: "clear", Apply: func(t *ft.T, s *stack) {
				s.values = nil // Bug: size isn't reset.
				snapshot(s)
			}},
		},
		Check: func(t *ft.T, s *stack) {
			if len(s.values) != s.size {
				t.Fatalf("Size is %d, but the stack is empty.", s.size)
			}
		},
	}
	return run("TestStack", study{Label: "Stack reset", Title: "An empty stack", Description: "Clearing the stack removes every value but leaves its size unchanged. Watch the count drift away from the contents."}, m, []byte{1, 0, 0x19, 0, 0x33, 1, 0, 0x7d, 1, 2}, &states)
}

func counter() study {
	var states []string
	m := ft.Machine[*byte]{
		Init: func(*ft.T) *byte { return new(byte) },
		Ops: []ft.Op[*byte]{
			{Name: "add", Apply: func(t *ft.T, s *byte) {
				v := t.Byte()
				t.RecordArgs(fmt.Sprint(v))
				before := *s
				*s += v
				states = append(states, fmt.Sprintf("%d + %d → %d", before, v, *s))
				if *s < before {
					t.Fatalf("Counter fell from %d to %d after adding %d.", before, *s, v)
				}
			}},
			{Name: "reset", Apply: func(t *ft.T, s *byte) {
				*s = 0
				states = append(states, "Counter reset to 0")
			}},
		},
	}
	return run("TestCounter", study{Label: "Byte overflow", Title: "Back to zero", Description: "An eight-bit counter wraps after 255. Find the two additions that still break the rule that the counter can only grow."}, m, []byte{0, 0x1a, 1, 0, 0x35, 1, 0, 0xc0, 0, 0x40}, &states)
}

func main() {
	b, err := json.MarshalIndent([]study{cache(), stack(), counter()}, "", "  ")
	if err != nil {
		log.Fatal(err)
	}
	if err := os.WriteFile("assets/demos.json", append(b, '\n'), 0644); err != nil {
		log.Fatal(err)
	}
}
