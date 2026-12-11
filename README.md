# fuzztape-exp

Experimental packages for [fuzztape](https://github.com/tmc/fuzztape).

These packages carry no compatibility promise: their APIs may change or
disappear in any commit. A package that proves useful graduates into
fuzztape itself.

| Package | Purpose |
|---|---|
| [decay](decay) | Static lint for zombie tests, unchecked Machines, and deleted tests |
| [distribution](distribution) | Check that a generator's outcomes match an expected distribution |
| [flaky](flaky) | Measure replay reproduction rates (N/M) and shrink nondeterministic failures |
| [mutant](mutant) | Require that a Machine catches planted bugs |
| [pipenet](pipenet) | An in-memory network with tape-drawn faults |
| [shims/hegel](shims/hegel) | Drop-in for hegel.dev/go/hegel: change the import path and hegel-go tests run on fuzztape |
| [suitehealth](suitehealth) | Per-test coverage stability (R=3 flake detection) and overlap summary |

Drivers with heavier dependencies are separate modules in this
repository, so importing one package does not pull in the others'
dependencies.

| Driver | Purpose |
|---|---|
| [controllertest](controllertest) | Kubernetes controller-runtime driver (fake client + envtest) |
| [machinegen](machinegen) | Generate a fuzztape.Machine skeleton from a Go type's exported methods |
| [macostest](macostest) | Native macOS Accessibility (AX) driver (darwin-only) |
| [tuitest](tuitest) | Headless PTY and VT100 terminal driver |
