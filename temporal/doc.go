// Package temporal checks linear temporal properties over the sequence of
// states a test observes, such as snapshots extracted after every op of a
// fuzztape machine.
//
// A property is a [Formula] built from state predicates ([Now]) and the
// operators [Always], [Eventually], [Next], and [Implies]. A [Monitor]
// steps the formula through each observed state by formula progression and
// returns an error as soon as the observed trace violates it:
//
//	busy := temporal.Now("busy", func(s state) bool { return s.Busy })
//	idle := temporal.Now("idle", func(s state) bool { return !s.Busy })
//	m := temporal.NewMonitor(temporal.Always(
//		temporal.Implies(busy, temporal.Eventually(idle).Within(2))))
//	// in Machine.Check:
//	if err := m.Observe(extract(s)); err != nil {
//		t.Fatalf("%v", err)
//	}
//
// # Finite traces
//
// A fuzz case observes a finite prefix of a run that the shrinker is free to
// cut shorter. A Monitor therefore reports a violation only when the
// observed prefix is a bad prefix: no continuation of it could satisfy the
// formula. Everything else is pending, not failed:
//
//   - [Always] p fails at the first state where p fails.
//   - [Eventually] p with no bound never fails: every finite trace can
//     still be extended to one where p holds. It is useful only nested
//     under a bound or to describe what is pending.
//   - Eventually(p).Within(n) fails at the n-th observation after the one
//     that started it if p held at none of them (Within(0) is p now).
//     WithinTime(d) fails at the first observation more than d after the
//     start if p held at none before it.
//   - [Next] p at the last observed state is pending.
//
// So an obligation still open when the case ends — a spinner or job started
// one op before the end — is not a failure; [Monitor.Pending] lists it. A
// bound turns "eventually" into a property a finite run can refute, which is
// the form a fuzz test can shrink: if trailing obligations failed at the
// end, "trigger it, then stop" would be a counterexample to every
// Eventually, and shrinking would converge on it.
//
// # Time bounds and determinism
//
// [Monitor.Observe] stamps observations with [time.Now], so
// [Eventual.WithinTime] depends on wall-clock time and is nondeterministic
// across replays unless paired with [Monitor.ObserveAt] (passing a synthetic
// clock) or run inside [testing/synctest]. Prefer [Eventual.Within] for
// step-bounded properties when wall time is not part of the specification.
//
// A Monitor sees only the states it is given. A predicate that held briefly
// between two observations is invisible to it, so a bound in steps counts
// observations, not internal transitions.
package temporal
