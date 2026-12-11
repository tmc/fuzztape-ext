// Package decay implements Tier-1 static suite-decay linting for Go test suites.
//
// It detects three classes of suite decay without compiling or executing tests:
//
//   - [UncheckedMachine]: a fuzztape.Machine composite literal with no Check field.
//   - [ZombieSuspect]: a Test* function with no reachable failure signal
//     (direct testing.TB failure call, local helper assertion, external TB
//     delegation, or package-level testing.T variable assertion).
//   - [DeletedTest]: a Test* function removed in a git commit whose target
//     symbol was not also removed in the same commit.
package decay
