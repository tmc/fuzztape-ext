package autoproj_test

import (
	"fmt"
	"sort"

	"github.com/charmbracelet/bubbles/paginator"
	"github.com/tmc/fuzztape-ext/autoproj"
)

// Project reads a model's discrete mode and numeric context by reflection,
// with no hand-written mapper.
func ExampleProject() {
	p := paginator.New()
	p.SetTotalPages(3)
	mode, ctx := autoproj.Project(p)
	fmt.Println("mode:", mode)
	keys := make([]string, 0, len(ctx))
	for k := range ctx {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	for _, k := range keys {
		fmt.Printf("%s=%d\n", k, ctx[k])
	}
	// Output:
	// mode: OnFirstPage=true,OnLastPage=false,UseHLKeys=false,UseJKKeys=false,UseLeftRightKeys=false,UsePgUpPgDownKeys=false,UseUpDownKeys=false
	// ActiveDot.len=3
	// ArabicFormat.len=5
	// InactiveDot.len=3
	// Page=0
	// PerPage=1
	// TotalPages=3
	// Type=0
}

// ExtractKeyAlphabet recovers the inputs a model responds to from its
// key.Binding and KeyMap fields.
func ExampleExtractKeyAlphabet() {
	for _, k := range autoproj.ExtractKeyAlphabet(paginator.New()) {
		fmt.Println(k.Name)
	}
	// Output:
	// pgup
	// left
	// h
	// pgdown
	// right
	// l
}

// FactorRegions decomposes independent attributes of a flat Statechart into
// orthogonal regions with synthesized cross-region guards and exports SCJSON.
func ExampleFactorRegions() {
	chart := &autoproj.Statechart{
		Modes: []string{
			"Filter=filtering,Help=false",
			"Filter=filtering,Help=true",
			"Filter=unfiltered,Help=false",
			"Filter=unfiltered,Help=true",
			"Quit",
		},
		Edges: []autoproj.LearnedEdge{
			{From: "Filter=unfiltered,Help=false", Key: "/", To: "Filter=filtering,Help=false", Guard: "true"},
			{From: "Filter=unfiltered,Help=true", Key: "/", To: "Filter=filtering,Help=true", Guard: "true"},
			{From: "Filter=filtering,Help=false", Key: "esc", To: "Filter=unfiltered,Help=false", Guard: "true"},
			{From: "Filter=filtering,Help=true", Key: "esc", To: "Filter=unfiltered,Help=true", Guard: "true"},
			{From: "Filter=unfiltered,Help=false", Key: "?", To: "Filter=unfiltered,Help=true", Guard: "true"},
			{From: "Filter=unfiltered,Help=true", Key: "?", To: "Filter=unfiltered,Help=false", Guard: "true"},
			{From: "Filter=unfiltered,Help=false", Key: "q", To: "Quit", Guard: "true"},
			{From: "Filter=unfiltered,Help=true", Key: "q", To: "Quit", Guard: "true"},
		},
	}

	oc := autoproj.FactorRegions(chart)
	fmt.Println(oc.String())
	// Output:
	// OrthoChart(2 regions, 1 terminals, modes 5->5, edges 8->5)
	//   region Filter (2 states, 2 transitions): Filter=filtering | Filter=unfiltered
	//   region Help (2 states, 2 transitions): Help=false | Help=true
	//   super Active --> Quit : q [in(Filter=unfiltered)]
}

// SCJSON emits strict github.com/tmc/sc/gen/statecharts/v1 protojson with
// sorted top-level event declarations.
func ExampleStatechart_SCJSON() {
	chart := &autoproj.Statechart{
		Modes: []string{"On=false", "On=true"},
		Edges: []autoproj.LearnedEdge{
			{From: "On=false", Key: "space", To: "On=true", Guard: "true"},
			{From: "On=true", Key: "space", To: "On=false", Guard: "true"},
		},
	}
	data, err := chart.SCJSON()
	if err != nil {
		panic(err)
	}
	fmt.Print(string(data))
	// Output:
	// {
	//   "name": "autoproj_statechart",
	//   "rootState": {
	//     "label": "root",
	//     "type": "STATE_TYPE_OR",
	//     "children": [
	//       {
	//         "label": "On=false",
	//         "type": "STATE_TYPE_BASIC",
	//         "isInitial": true
	//       },
	//       {
	//         "label": "On=true",
	//         "type": "STATE_TYPE_BASIC"
	//       }
	//     ]
	//   },
	//   "transitions": [
	//     {
	//       "label": "t_0_space",
	//       "from": [
	//         "On=false"
	//       ],
	//       "to": [
	//         "On=true"
	//       ],
	//       "event": "space"
	//     },
	//     {
	//       "label": "t_1_space",
	//       "from": [
	//         "On=true"
	//       ],
	//       "to": [
	//         "On=false"
	//       ],
	//       "event": "space"
	//     }
	//   ],
	//   "events": [
	//     {
	//       "label": "space"
	//     }
	//   ]
	// }
}
