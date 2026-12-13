// Package autoproj automatically discovers finite control modes, numeric
// context guards, and key alphabets from Bubble Tea models via Go reflection
// and learns verified statecharts with fuzztape CEGIS.
//
// No hand-written Mode mapper, context extractor, or key alphabet is required:
//
//   - [Project] walks struct fields to extract discrete control state (bools
//     and fmt.Stringer enums) and numeric context variables.
//   - [ExtractKeyAlphabet] walks key.Binding and KeyMap fields to recover the
//     model's input events.
//   - [LearnBubbleTea] runs fuzztape feature-guided exploration and CEGIS
//     counterexample refinement against fresh model instances.
package autoproj
