// Package schedule provides a small, generic schedule-drawing primitive for
// schedule-then-run fuzztape drivers (such as temporaltest, controllertest,
// and authztest).
//
// All randomness is drawn up front from a [*fuzztape.T] via [Draw] and
// [DrawSlice], producing shrink-friendly [Schedule] values with optional
// monotonic virtual timestamps and readable timeline formatting.
package schedule
