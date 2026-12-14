# fuzztape-ext

Experimental packages for [fuzztape](https://github.com/tmc/fuzztape).

These packages carry no compatibility promise: their APIs may change or
disappear in any commit. A package that proves useful graduates into
fuzztape itself.

| Package | Purpose |
|---|---|
| [decay](decay) | Static lint for zombie tests, unchecked Machines, and deleted tests |
| [difftest](difftest) | Compare a candidate with a reference on generated inputs, telling a mismatch from an unstable reference |
| [distribution](distribution) | Check that a generator's outcomes match an expected distribution |
| [flaky](flaky) | Measure replay reproduction rates (N/M) and shrink nondeterministic failures |
| [mutant](mutant) | Require that a Machine catches planted bugs, and confirm a minimized witness for each |
| [pipenet](pipenet) | An in-memory network with tape-drawn faults |
| [runreport](runreport) | Read the -fuzztape.report file, with typed records and health counts |
| [shims/hegel](shims/hegel) | Drop-in for hegel.dev/go/hegel: change the import path and hegel-go tests run on fuzztape |
| [suitehealth](suitehealth) | Per-test coverage stability (R=3 flake detection) and overlap summary |
| [tapeview](tapeview) | Record executions with byte offsets and operation outcomes |
| [timeline](timeline) | Draw timed event schedules for schedule-then-run drivers |

[**fuzztape-view**](cmd/fuzztape-view) opens reports, compares recorded
executions and writes offline HTML. Try the examples with
`go run ./cmd/fuzztape-view`.

Drivers with heavier dependencies are separate modules in this
repository, so importing one package does not pull in the others'
dependencies.

| Driver | Purpose |
|---|---|
| [autoproj](autoproj) | Zero-mapper reflection statechart & guard learner for Bubble Tea models |
| [controllertest](controllertest) | Kubernetes controller-runtime driver (fake client + envtest) |
| [seedcover](seedcover) | Capture foreign coverage and find or select seeds by covered block |
| [machinegen](machinegen) | Generate a fuzztape.Machine skeleton from a Go type's exported methods |
| [macostest](macostest) | Native macOS Accessibility (AX) driver (darwin-only) |
| [statechart](statechart) | Strict `sc` statechart bridge and Mealy L* statechart synthesis (`statechart/learn`) |
| [tuitest](tuitest) | Headless PTY and VT100 terminal driver |
| [webcover](webcover) | Join browser script commands with JavaScript, CSS, HTTP and Go coverage |
