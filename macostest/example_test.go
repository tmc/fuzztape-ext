package macostest_test

import (
	"fmt"

	"github.com/tmc/fuzztape"
	"github.com/tmc/fuzztape-ext/macostest"
)

func Example() {
	sel := macostest.Selector{Role: "AXButton", Title: "+1"}
	fmt.Println(sel)
	// Output:
	// role=AXButton title="+1"
}

func ExampleTrusted() {
	// Trusted reports whether the test host has Accessibility permission.
	_ = macostest.Trusted()
	fmt.Println("checked")
	// Output:
	// checked
}

func ExampleSelector_String() {
	fmt.Println(macostest.Selector{Role: "AXButton", Identifier: "Nine"})
	fmt.Println(macostest.Selector{Role: "AXStaticText", Description: "Edit field"})
	// Output:
	// role=AXButton id=Nine
	// role=AXStaticText desc="Edit field"
}

func ExamplePressOp() {
	type state struct{ app *macostest.App }
	op := macostest.PressOp("press", func(s *state) *macostest.App { return s.app },
		macostest.Selector{Role: "AXButton", Title: "+1"},
		macostest.Selector{Role: "AXButton", Title: "Reset"},
	)
	fmt.Println(op.Name)
	// Output:
	// press
}

func ExampleSetValueOp() {
	type state struct{ app *macostest.App }
	op := macostest.SetValueOp("set", func(s *state) *macostest.App { return s.app },
		macostest.Selector{Role: "AXTextField", Identifier: "name"},
		fuzztape.Const("alice"),
	)
	fmt.Println(op.Name)
	// Output:
	// set
}

func ExampleKeyOp() {
	type state struct{ app *macostest.App }
	op := macostest.KeyOp("key", func(s *state) *macostest.App { return s.app }, "return", "escape")
	fmt.Println(op.Name)
	// Output:
	// key
}
