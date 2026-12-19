# Changelog

## v0.1.0 (2026-12-19)

First release of `fuzztape-ext`, experimental packages and drivers built on
`github.com/tmc/fuzztape` (`v0.7.1`).

### Core packages (`github.com/tmc/fuzztape-ext`)

- `decay`: static lint for zombie tests, unchecked `Machine`s, and deleted
  tests.
- `difftest`: differential comparison against a reference implementation on
  generated inputs.
- `distribution`: check that generator outcomes match expected distributions.
- `flaky`: measure replay reproduction rates (`N/M`) and shrink
  nondeterministic failures.
- `linearize`: linearizability checking for concurrent histories.
- `ltl`: linear temporal logic property checks over execution traces.
- `mutant`: mutation testing requiring `Machine`s to catch planted bugs with
  minimized witnesses.
- `pipenet`: in-memory network with tape-drawn faults.
- `runreport`: typed reader and health summary for `-fuzztape.report` files.
- `shims/hegel`: drop-in compatibility shim for `hegel.dev/go/hegel`.
- `suitehealth`: per-test coverage stability (`R=3` flake detection) and
  overlap summary.
- `tapeview`: execution recording with byte offsets and operation outcomes.
- `timeline`: timed event schedule generator for schedule-then-run drivers.
- `cmd/fuzztape-view`: report viewer and offline HTML generator.

### Independent driver submodules

Separate modules in this repository (`autoproj`, `authztest`, `browsertest`,
`clitest`, `controllertest`, `cudatest`, `machinegen`, `macostest`,
`netemtest`, `nvbitcover`, `rafttest`, `seedcover`, `statechart`,
`temporaltest`, `tuitest`, `webcover`) carry their own `go.mod` files and are
not included in the root `v0.1.0` tag.
