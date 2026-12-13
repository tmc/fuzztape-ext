---
title: "fuzztape-ext Documentation"
description: "Experimental testing, verification, and statechart auto-discovery packages for fuzztape."
---

`fuzztape-ext` collects experimental packages and drivers for `fuzztape`. Packages carry no compatibility promise: their APIs may change or graduate into `fuzztape` once proven.

## Statechart auto-discovery guides

- [Learning Statecharts with Mealy L*](guides/statechart-learn.md) — `statechart` and `statechart/learn` strict `sc` bridge, `Machine.Run` equivalence oracle, and planted-mutant controls.
- [Recovering a Statechart from bubbles/list](guides/bubbles-list-recovery.md) — orthogonal statechart recovery, `sc validate`, and zero-mapper reflection via `autoproj` on published `fuzztape v0.5.0`.

## Running the docs gate locally

```sh
bash docs/check.sh
```

The gate runs `mdvet docs`, renders static HTML with `md2html -nav -llms -html`, and rejects accidental local machine paths.
