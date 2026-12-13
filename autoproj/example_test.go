package autoproj_test

import (
	"fmt"
	"sort"

	"github.com/charmbracelet/bubbles/paginator"
	"github.com/tmc/fuzztape-exp/autoproj"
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
