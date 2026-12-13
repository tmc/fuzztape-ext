# autoproj

Package autoproj learns a statechart for a Bubble Tea model with no
hand-written mapper. It reads the model's modes (bools and Stringer enums)
and numeric context by reflection, finds the keys from its key.Binding
fields, explores with fuzztape, and refines integer guards until 2000 fresh
random cases agree with the chart. Every edge carries a fuzztape replay
token that reproduces it.

It is a separate module because it depends on Bubble Tea.

    cd autoproj
    go test -v -run Paginator

## Example: bubbles/paginator with 4 pages

```go
chart := autoproj.LearnAndVerify(t, autoproj.LearnConfig[paginator.Model]{
	Init: func() paginator.Model {
		p := paginator.New()
		p.SetTotalPages(4)
		return p
	},
	Update: func(m paginator.Model, msg tea.Msg) (paginator.Model, tea.Cmd) {
		return m.Update(msg)
	},
})
fmt.Println(chart.RenderMermaid())
```

The learned chart, unedited. Pages are 0 to 3, so from a middle page,
going back reaches the first page only when Page ≤ 1.

```mermaid
stateDiagram-v2
    state "OnFirstPage=false,OnLastPage=false" as M0
    state "OnFirstPage=false,OnLastPage=true" as M1
    state "OnFirstPage=true,OnLastPage=false" as M2
    M0 --> M0 : h [Page > 1]
    M0 --> M2 : h [Page <= 1]
    M0 --> M0 : l [Page <= 1]
    M0 --> M1 : l [Page > 1]
    M0 --> M0 : left [Page > 1]
    M0 --> M2 : left [Page <= 1]
    M0 --> M0 : pgdown [Page <= 1]
    M0 --> M1 : pgdown [Page > 1]
    M0 --> M0 : pgup [Page > 1]
    M0 --> M2 : pgup [Page <= 1]
    M0 --> M0 : right [Page <= 1]
    M0 --> M1 : right [Page > 1]
    M1 --> M0 : h
    M1 --> M0 : left
    M1 --> M0 : pgup
    M2 --> M0 : l
    M2 --> M0 : pgdown
    M2 --> M0 : right
```

The same test learns bubbles/list and bubbles/viewport.
TestFailFirstDetectsBrokenGuard checks that a chart with a wrong guard is
rejected.

## Orthogonal regions, living oracle, and SCJSON export

- `FactorRegions(chart)` groups simultaneously changing attributes into coupled
  regions and factors independent attributes (such as `FilterState` × `Help.ShowAll`)
  into parallel orthogonal regions with synthesized cross-region guards
  (`!in(...)` / `in(...)`), rendered via `OrthoChart.Mermaid()`.
- `VerifyOracle(t, baseline, sutInit, cfg)` and `DiffCharts(baseline, candidate)`
  run a learned `Statechart` as a living mutation oracle against candidate
  `tea.Model` implementations, shrinking counterexamples to `ft1_` replay tokens
  and printing PR-style transition diffs.
- `(*Statechart).SCJSON()` and `(*OrthoChart).SCJSON()` emit strict
  `github.com/tmc/sc/gen/statecharts/v1` protojson (including sorted top-level
  `events` declarations) compatible with `sc validate`.
