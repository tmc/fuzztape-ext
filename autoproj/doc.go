// Package autoproj automatically discovers finite control modes, numeric
// context guards, and key alphabets from Bubble Tea models via Go reflection
// and learns verified statecharts by exploring with fuzztape and refining
// the chart from counterexamples (CEGIS).
//
// No hand-written Mode mapper, context extractor, or key alphabet is required:
//
//   - [Project] walks struct fields to extract discrete control state (bools
//     and fmt.Stringer enums) and numeric context variables.
//   - [ExtractKeyAlphabet] walks key.Binding and KeyMap fields to recover the
//     model's input events.
//   - [LearnAndVerify] explores with random fuzztape inputs and applies CEGIS
//     counterexample refinement against fresh model instances.
//   - [FactorRegions] decomposes independent mode attributes into parallel
//     orthogonal regions with synthesized cross-region guards (!in(...)/in(...)).
//   - [VerifyOracle] and [DiffCharts] run a learned [Statechart] as a living
//     mutation oracle against candidate models and format PR-style diffs.
//   - [Statechart.SCJSON] and [OrthoChart.SCJSON] emit strict
//     github.com/tmc/sc/gen/statecharts/v1 protojson with declared events.
package autoproj
