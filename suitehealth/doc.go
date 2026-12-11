// Package suitehealth measures per-test coverage stability and overlap using
// Go's -covermode=set instrumentation.
//
// It provides two checks:
//
//  1. Flake detection: runs selected or changed tests R times (default 3) in
//     -covermode=set and flags any test whose covered basic-block set differs
//     across runs.
//  2. Report-only suite summary: reports each test's covered blocks, unique
//     blocks, and overlap blocks. Coverage overlap is informational only; this
//     package never recommends deleting a test from coverage alone, because
//     retirement decisions require mutant-kill evidence.
//
// All code in this package uses the Go standard library only.
package suitehealth
