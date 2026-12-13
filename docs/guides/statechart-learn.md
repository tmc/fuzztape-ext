---
title: "Learning Statecharts with Mealy L* and the Strict sc Bridge"
description: "Recover a minimal statechart from a Go system using fuzztape-ext/statechart/learn, check it with Machine.Run, and verify sensitivity against planted mutants."
---

`fuzztape-ext/statechart` bridges `github.com/tmc/sc` statecharts to `fuzztape.Machine`, and `fuzztape-ext/statechart/learn` learns a candidate statechart of a system using Mealy L* with `Machine.Run` on that strict bridge as the equivalence oracle.

> A learned chart is a suggestion for review, never an accepted model.

## How the loop works

1. **Mapper (`System`)**: wraps the target system so `Step` applies a concrete event from the chart alphabet and returns an abstract observation.
2. **Membership queries (`Learn`)**: queries fresh system instances to fill the L* observation table until it is closed and consistent.
3. **Equivalence oracle (`RunOracle`)**: emits each hypothesis as an `sc` chart (`Mealy.Chart`) and runs it beside the system using `fuzztape.Machine.Run` in a child test process, starting cases from the hypothesis's access words.
4. **Refinement**: any divergence yields a counterexample prefix that splits a state and repeats until `Machine.Run` finds no counterexample.

## Pinned verification commands

Build the `sc` CLI from the refreshed `sc` worktree, then run `statechart/learn` with `SC` pointing at that binary:

```sh
# 1. Build the sc CLI (requires sc branch work/sc-phase0-refreshed)
go build -o "$TMPDIR/sc" ./cmd/sc

# 2. Run the Mealy L* lock, comma-guidance, and wrong-model control tests
SC="$TMPDIR/sc" go test -v -count=1 -run 'TestLearnLock|TestCalcCommaGuidance|TestCalcControl' ./learn
```

## Observed results

Recorded on `darwin/arm64` (Go `1.27.0`, `fuzztape` `v0.6.0` `080e686fa`, `statechart` `45023fb2`, `sc` `f83c2841`):

### 1. Four-state lock (`TestLearnLock`)

```text
states 4 rounds 3 counterexamples [[a a b a] [a a b a]] mq words 26 steps 102; eq steps 7875
PASS (0.09s)
```

### 2. Feature-guided vs. unguided L* (`TestCalcCommaGuidance`)

On a 9-minimal-state calculator comma-formatting target (10 states reached, 9 minimal):

| Mode | Seed | Equivalent | States | Rounds | Counterexamples | MQ words / steps | Oracle steps | Wall time |
| --- | ---: | --- | ---: | ---: | ---: | --- | ---: | ---: |
| `guided=true` | 1 | `true` | 9 | 4 | 3 | `232 / 1196` | `32,913` | `335ms` |
| `guided=false` | 1 | `true` | 9 | 5 | 4 | `260 / 1360` | `37,782` | `390ms` |

*(Wall time varies by machine; state counts, round counts, and counterexamples are deterministic for seed 1.)*

### 3. Wrong-model & mutant control (`TestCalcControl`)

`TestCalcControl` checks both positive conformance and negative mutant sensitivity on seed 1:

```text
seed 1: converged=true states=11 iso=true heldout=2000/2000 conform=true (2000 traces, 0 failed)
  leaf-multi=8 leaves=6/6 replay-stopped=108 mutants=4/4(+null)
  rounds=1 mq=402/1446 eq-steps=12918 eq-wall=143.6ms
```

- **Held-out conformance**: `2000 / 2000` traces passed (`0` failed) under `sc conform`.
- **Planted mutants**: `4 / 4` behavioral mutants plus the **null mutant** were caught (`mutants=4/4(+null)`).
- **Real SUT comparison**: running the unabstracted `calcSUT` through the same mapper agreed on `967 / 2000` traces (`13,295 / 15,995` steps), illustrating where register-dependent control diverges from a pure finite abstraction.

## Known limits

- **Finite abstraction ceiling**: L* learns the abstract system exactly only when it is finite and small under the mapper (`statechart/learn/doc.go`). When data feeds control — for example, calculator arithmetic deciding whether the display is zero — abstract states must carry data and no small chart exists without registers or guards.
- **Mapper quality**: observations come from the caller-supplied `System` mapper; unobserved internal state cannot be split by L*.

## Public vs. local dependencies

| Dependency | Current status | Notes |
| --- | --- | --- |
| `github.com/tmc/fuzztape` (`v0.5.0` / `v0.6.0`) | Public `v0.5.0` (`c33d307`); `v0.6.0` (`080e686fa`) is owner-local, unreleased | `statechart/go.mod` currently targets `v0.6.0` (unreleased). |
| `github.com/tmc/fuzztape-ext/statechart` | Local (`fuzztape-ext` `main` `97eb8fa` / rebased `work/statechart-v3` `45023fb2`) | Lives in `fuzztape-ext` as its own sub-module. |
| `github.com/tmc/sc` | Local (`work/sc-phase0-refreshed` `f83c2841`) | Uses unpushed `work/fuzztape-bridge` + `work/sc-phase0` APIs (event parameters, typed variables, `sc conform`, `sc review-packet`) rebased onto `sc` `main` `c79191ca`. |
