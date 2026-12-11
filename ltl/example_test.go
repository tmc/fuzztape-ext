package ltl_test

import (
	"fmt"
	"time"

	"github.com/tmc/fuzztape-exp/ltl"
)

type queueState struct{ Depth int }

func Example() {
	nonEmpty := ltl.Now("non-empty", func(s queueState) bool { return s.Depth > 0 })
	drained := ltl.Now("drained", func(s queueState) bool { return s.Depth == 0 })
	m := ltl.NewMonitor(ltl.Always(
		ltl.Implies(nonEmpty, ltl.Eventually(drained).Within(2))))

	// Queue drains after one step, then stays stuck non-empty past the bound.
	for i, depth := range []int{0, 2, 0, 3, 2, 1} {
		if err := m.Observe(queueState{Depth: depth}); err != nil {
			fmt.Println(err)
			break
		}
		fmt.Println(i, "ok", m.Pending())
	}
	// Output:
	// 0 ok []
	// 1 ok [eventually(drained) by state 3]
	// 2 ok []
	// 3 ok [eventually(drained) by state 5]
	// 4 ok [eventually(drained) by state 5 eventually(drained) by state 6]
	// ltl: violated at state 5: eventually(drained) within 2 steps, started at state 3: did not hold by state 5
}

func ExampleNow() {
	ready := ltl.Now("ready", func(s string) bool { return s == "ready" })
	m := ltl.NewMonitor(ready)
	fmt.Println(m.Observe("init"))
	// Output:
	// ltl: violated at state 0: required ready
}

func ExampleAlways() {
	positive := ltl.Now("positive", func(n int) bool { return n > 0 })
	m := ltl.NewMonitor(ltl.Always(positive))
	for _, n := range []int{1, 2, 0} {
		if err := m.Observe(n); err != nil {
			fmt.Println(err)
		}
	}
	// Output:
	// ltl: violated at state 2: positive is false
}

func ExampleEventually() {
	done := ltl.Now("done", func(s string) bool { return s == "done" })
	m := ltl.NewMonitor(ltl.Eventually(done))
	fmt.Println(m.Observe("working"), m.Pending())
	fmt.Println(m.Observe("done"), m.Pending())
	// Output:
	// <nil> [eventually(done)]
	// <nil> []
}

func ExampleEventual_Within() {
	acked := ltl.Now("acked", func(b bool) bool { return b })
	m := ltl.NewMonitor(ltl.Eventually(acked).Within(1))
	fmt.Println(m.Observe(false))
	fmt.Println(m.Observe(false))
	// Output:
	// <nil>
	// ltl: violated at state 1: eventually(acked) within 1 steps, started at state 0: did not hold by state 1
}

func ExampleEventual_WithinTime() {
	settled := ltl.Now("settled", func(b bool) bool { return b })
	m := ltl.NewMonitor(ltl.Eventually(settled).WithinTime(time.Second))
	t0 := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	fmt.Println(m.ObserveAt(t0, false))
	fmt.Println(m.ObserveAt(t0.Add(500*time.Millisecond), false))
	fmt.Println(m.ObserveAt(t0.Add(2*time.Second), true))
	// Output:
	// <nil>
	// <nil>
	// ltl: violated at state 2: eventually(settled) within 1s, started at state 0: did not hold in time
}

func ExampleNext() {
	acked := ltl.Now("acked", func(s string) bool { return s == "ack" })
	m := ltl.NewMonitor(ltl.Next(acked))
	fmt.Println(m.Observe("req"), m.Pending())
	fmt.Println(m.Observe("ack"), m.Pending())
	// Output:
	// <nil> [acked]
	// <nil> []
}

func ExampleImplies() {
	req := ltl.Now("req", func(s string) bool { return s == "req" })
	ack := ltl.Now("ack", func(s string) bool { return s == "ack" })
	m := ltl.NewMonitor(ltl.Always(ltl.Implies(req, ltl.Next(ack))))
	for _, s := range []string{"idle", "req", "ack", "req", "err"} {
		if err := m.Observe(s); err != nil {
			fmt.Println(err)
			break
		}
	}
	// Output:
	// ltl: violated at state 4: required (ack and always(req implies next(ack)))
}

func ExampleNewMonitor() {
	ok := ltl.Now("ok", func(b bool) bool { return b })
	m := ltl.NewMonitor(ltl.Always(ok))
	fmt.Println(m.Observe(true))
	// Output:
	// <nil>
}

func ExampleMonitor_Observe() {
	ok := ltl.Now("ok", func(b bool) bool { return b })
	m := ltl.NewMonitor(ltl.Always(ok))
	fmt.Println(m.Observe(true))
	fmt.Println(m.Observe(false))
	// Output:
	// <nil>
	// ltl: violated at state 1: ok is false
}

func ExampleMonitor_ObserveAt() {
	done := ltl.Now("done", func(b bool) bool { return b })
	m := ltl.NewMonitor(ltl.Eventually(done).WithinTime(time.Second))
	t0 := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	fmt.Println(m.ObserveAt(t0, false))
	fmt.Println(m.ObserveAt(t0.Add(time.Second), true))
	// Output:
	// <nil>
	// <nil>
}

func ExampleMonitor_Pending() {
	done := ltl.Now("done", func(b bool) bool { return b })
	m := ltl.NewMonitor(ltl.Eventually(done).Within(2))
	_ = m.Observe(false)
	fmt.Println(m.Pending())
	_ = m.Observe(true)
	fmt.Println(m.Pending())
	// Output:
	// [eventually(done) by state 2]
	// []
}
