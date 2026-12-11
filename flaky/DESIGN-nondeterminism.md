# Design: Nondeterminism Support (Replay Rate & Repeated-Trial Shrinking)

*Grounded in `fuzztape` (`8c1dcc1`) and `fuzztape-exp` (`222cc63`), 2026-12-11.*

## 1. What exists today (code audit)

### Core `fuzztape`
- **`machine.go:976-1128` (`confirmReplays = 4`)**: `shrink` replays the original failing input up to 4 times at the start (`machine.go:1026`), stopping early if it sees both a hit and a pass, and replays the final shrunk result up to 4 times at the end (`machine.go:1062`).
  - **Gap 1 (per-step shrinking is 1-shot):** Every candidate inside the shrinker (`attempt(d)` at `machine.go:1116`) runs `m.execT` **once**. On a flaky bug with true reproduction rate $p = 0.6$, each shrink step has a $40\%$ false-negative rate, causing the shrinker to abandon valid deletions prematurely.
  - **Gap 2 (asymmetric end gate):** If the original input was flaky (`hits < 4`), the end check drops `need` to `1` of `4` (`machine.go:1051-1056`). That can silently replace a $p = 0.75$ reproducer with a $p = 0.10$ reproducer.
  - **Gap 3 (no `-fuzztape.replay-trials=k`):** `-fuzztape.replay=ft1_...` runs once and reports pass/fail, not a reproduction rate `N/M`.
- **`token.go:30-60`:** `encodeReplayToken` / `decodeReplayToken` are unexported. External tools and drivers cannot decode `ft1_` tokens without duplicating the 30-line CRC-32C decoder.

### Drivers in `fuzztape-exp`
1. **`controllertest` Layer 2 (`controllertest/envtest_test.go:343-353`):** Real `kube-apiserver`, `etcd`, and `controller-runtime` Manager goroutines. Today it hand-rolls a `for range 5` subprocess replay loop to print `replays=5/5`.
2. **`macostest` (`macostest/calculator_darwin_test.go:130-149`, `metrics_darwin_test.go:28-38`):** Real macOS Accessibility IPC against AppKit/Calculator. Hand-rolls 1-shot token replay and 3-run fixed-seed determinism loops.
3. **`browsertest` (`browsertest/race_test.go:239-267`):** Real headless Chrome over CDP. Hand-rolls a `replay_suite` subtest loop parsing `replayTokenRe`.
4. **`temporaltest` Layer 3 (`~/tmp/fuzztape/20261211-temporaltest/SPEC.md:73-78`):** Planned worker crash/restart + `netemtest` network faults; inherently nondeterministic across trials.

## 2. Proposed Design

### (a) Replay Rate (`Replay` / `ReplayToken`)
- Run an input (raw `[]byte` or decoded `ft1_` token) `k` times and report `Rate{Hits, Trials, Failure}` formatted as `N/M (P%)`.
- **Core API proposal (for API review):**
  - Export `fuzztape.DecodeToken(tok string) (seed uint64, data []byte, err error)` (or add `-fuzztape.replay-trials=k` flag to `settings.go` so `go test -fuzztape.replay=ft1_... -fuzztape.replay-trials=10` prints `fuzztape: replay rate: 8/10 (80%)` natively).

### (b) Repeated-Trial Shrinking (`Shrink`)
- **Acceptance rule:** A smaller candidate `d` counts as "still fails" iff it reproduces the same failure phase in at least **`MinHits` of `Trials`** runs.
- **Default rate and rationale:** **`Trials = 5`, `MinHits = 3` ($\ge 60\%$, i.e. majority `(Trials+1)/2`)** with **early stopping**:
  - Stop as soon as `hits >= MinHits` (accepted) or `trials - done + hits < MinHits` (rejected — impossible to reach `MinHits`).
  - **Statistical separation:**
    - A reliable flaky bug ($p = 0.80$) passes 3-of-5 with probability **94.2%**.
    - A moderately flaky bug ($p = 0.70$) passes 3-of-5 with probability **83.7%**.
    - A nearly-unreproducible / accidental candidate ($p = 0.10$) passes 3-of-5 with probability only **0.86%**.
  - **Cost with early stopping:** Deterministic bugs ($p = 1.0$) pay only 3 runs per accepted step; clean candidates ($p = 0.0$) pay only 3 runs before fast rejection.
  - **Honest reporting:** `ShrinkResult` reports both `OriginalRate` and `ShrunkRate` (measured over full `Trials` runs, not early-stopped) so the caller sees whether shrinking degraded reproduction probability.

## 3. Core vs `fuzztape-exp` Split
- **Keep in `fuzztape-exp/flaky` now:** `Rate`, `Replay`, `ReplayToken`, `ShrinkOptions`, `ShrinkResult`, `Shrink` (stdlib + `fuzztape` only).
- **Propose for `fuzztape` core at API review:**
  1. `-fuzztape.replay-trials=k` flag in `settings.go` to report `N/M` on any replay command.
  2. Export `DecodeToken` so `fuzztape-exp` tools don't duplicate `ft1_` CRC-32C parsing.
  3. Optional `Machine.ShrinkTrials` / `ShrinkMinHits` (or `-fuzztape.shrink-trials`) to replace 1-shot `attempt(d)` inside `machine.go:1116` when testing nondeterministic systems.
