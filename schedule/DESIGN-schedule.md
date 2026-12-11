# Design: Shared Schedule Primitive (`schedule`)

## 1. Survey of Existing Drivers in `fuzztape-exp`

Four drivers independently implemented up-front schedule drawing (and one re-implemented tape shrinking):

| Driver | File:Lines | Shape | Timing | Auxiliary pre-drawn state | Shrinking |
|---|---|---|---|---|---|
| `temporaltest` | `temporaltest/schedule.go:167-255` | `Draw(t, Spec) Schedule{Events []Event, Activities map[string][]ActivityOutcome}` | Monotonic virtual `At` in `50ms` units (`1+IntN(maxUnits)`, avoiding `t=0` startup race) | Per-activity `[]ActivityOutcome` slices (`schedule.go:236-253`) | `fuzztape.Prop` |
| `controllertest` | `controllertest/schedule.go:200-265` | `Draw(t, Spec) Schedule{Steps []Step, Faults []Fault}` | Untimed sequence with explicit `KindAdvanceClock` steps (`1+IntN(10)` seconds) | `[]Fault` slice (`schedule.go:241-262`) | `fuzztape.Prop` |
| `authztest` | `authztest/schedule.go:103-173` | `Draw(t, DrawSpec) Schedule{Ops []Op}` | Untimed sequence; weighted op selection (`2/6` write) + stateful `written` pool for deletes | None (schema drawn separately by `DrawSchema`) | `fuzztape.Prop` |
| `clitest` | `clitest/cleanup.go:115-172`, `clitest/synth.go:289-305` | Byte-level `minimizeTape` + `CleanupTape` on passing tapes | Untimed CLI invocations | Coverage bitset predicate (`recKeep`) | Custom ddmin + byte lowering (shrinking *passing* coverage witnesses, not failures) |

### Common Pattern Across All Schedule-Then-Run Drivers

1. **All randomness is drawn up front** before the SUT runs (`temporaltest`, `controllertest`, `authztest`). Mocks, interceptors, and delayed callbacks never touch `*fuzztape.T`.
2. **Shrink-friendly layout:** length `0..max` is drawn first (`t.IntN(max+1)`), then each item in order, with optional monotonic virtual timestamps (`At`) in discrete units so fuzztape's choice-aware shrinker deletes trailing/interior events and lowers delays toward the minimum step.
3. **Auxiliary fault/outcome slices:** `temporaltest` (`Activities`) and `controllertest` (`Faults`) both draw bounded slices of pre-determined outcomes/faults indexed by call count during execution.
4. **Readable timeline formatting:** Every driver implements `String() string` rendering one event per line (`@50ms ...` or `0: ...`) for failure output.

### Why `clitest`'s `minimizeTape` Is Different

`fuzztape.Prop` already shrinks failing schedules drawn with `schedule.Draw` using fuzztape's choice-aware shrinker (prefix/span deletion, byte lowering, `deleteAndRaise`). `clitest/cleanup.go:115` exists only because `clitest.Synthesize` shrinks *passing* tapes while preserving a coverage bitset (`keep(Result) bool`), which is a general-purpose predicate-guided tape minimizer rather than a schedule primitive.

## 2. Proposed API (`fuzztape-exp/schedule`)

Keep the shared primitive minimal, generic, and stdlib + `fuzztape` only:

```go
type Event[E any] struct {
    At    time.Duration
    Value E
}

type Schedule[E any] struct {
    Events []Event[E]
}

type Timing struct {
    Unit    time.Duration // 0 => untimed (At stays 0); >0 => monotonic steps of 1..MaxStep/Unit
    MaxStep time.Duration
}

// Draw draws up to maxEvents events up front from t.
// If draw returns ok=false (e.g. a second Cancel), the event is skipped.
func Draw[E any](t *fuzztape.T, maxEvents int, timing Timing, draw func(*fuzztape.T) (E, bool)) Schedule[E]

// DrawSlice draws 0..maxLen auxiliary items (such as activity outcomes or API faults).
func DrawSlice[A any](t *fuzztape.T, maxLen int, draw func(*fuzztape.T) A) []A
```

## 3. Core vs `fuzztape-exp` Boundary (for API Review)

- **Stays in `fuzztape-exp/schedule` (now):** `Event[E]`, `Schedule[E]`, `Timing`, `Draw`, `DrawSlice`. Drivers differ in domain event types, stateful draw pools (`authztest`'s `written` slice), and execution semantics (`ExecuteWorkflow` vs `Reconcile` vs `Verify`), so keeping execution out of `schedule` avoids an over-abstracted framework.
- **Candidate for `fuzztape` core (later, after API review):**
  1. `schedule.Draw` / `schedule.DrawSlice` only if 3+ drivers adopt it cleanly without fighting the abstraction.
  2. A core predicate-guided minimizer (replacing `clitest/cleanup.go:115`'s `minimizeTape`) only if a second consumer besides `clitest` needs shrinking *passing* tapes against an arbitrary `keep(Result) bool` predicate.
