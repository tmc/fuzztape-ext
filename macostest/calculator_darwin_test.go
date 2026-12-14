//go:build darwin

package macostest_test

import (
	"context"
	"os"
	"os/exec"
	"strings"
	"testing"
	"time"

	"github.com/tmc/fuzztape"
	"github.com/tmc/fuzztape-ext/macostest"
)

var calcDigits = []macostest.Selector{
	{Role: "AXButton", Identifier: "Zero"},
	{Role: "AXButton", Identifier: "One"},
	{Role: "AXButton", Identifier: "Two"},
	{Role: "AXButton", Identifier: "Three"},
	{Role: "AXButton", Identifier: "Four"},
	{Role: "AXButton", Identifier: "Five"},
	{Role: "AXButton", Identifier: "Six"},
	{Role: "AXButton", Identifier: "Seven"},
	{Role: "AXButton", Identifier: "Eight"},
	{Role: "AXButton", Identifier: "Nine"},
}

var calcOps = []macostest.Selector{
	{Role: "AXButton", Identifier: "Add"},
	{Role: "AXButton", Identifier: "Subtract"},
	{Role: "AXButton", Identifier: "Multiply"},
	{Role: "AXButton", Identifier: "Divide"},
}

var (
	selCalcDisplay  = macostest.Selector{Role: "AXStaticText", Description: "Edit field"}
	selCalcClear    = macostest.Selector{Role: "AXButton", Identifier: "Clear"}
	selCalcAllClear = macostest.Selector{Role: "AXButton", Identifier: "AllClear"}
)

type calcState struct {
	app *macostest.App
}

func resetCalculator(app *macostest.App) {
	// Calculator swaps Clear and AllClear depending on input state; press
	// Clear/AllClear until the display returns to "0".
	for range 2 {
		if v, err := app.Value(selCalcDisplay); err == nil && v == "0" {
			return
		}
		if err := app.Press(selCalcClear); err != nil {
			_ = app.Press(selCalcAllClear)
		}
	}
}

func TestCalculatorCommaChild(t *testing.T) {
	if os.Getenv("MACOSTEST_RUN_CALC") != "1" {
		t.Skip("child helper for TestCalculatorCommaBug")
	}
	if !macostest.Trusted() {
		t.Skip("macOS Accessibility permission not granted")
	}
	t.Chdir(t.TempDir())

	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	app, err := macostest.Launch(ctx, macostest.Config{
		BundleID: "com.apple.calculator",
		Timeout:  15 * time.Second,
		Settle:   25 * time.Millisecond,
	})
	if err != nil {
		t.Fatalf("launch Calculator: %v", err)
	}
	t.Cleanup(func() { _ = app.Close() })

	m := fuzztape.Machine[*calcState]{
		MaxOps: 10,
		Init: func(t *fuzztape.T) *calcState {
			resetCalculator(app)
			return &calcState{app: app}
		},
		Ops: []fuzztape.Op[*calcState]{
			macostest.PressOp("digit", func(s *calcState) *macostest.App { return s.app }, calcDigits...),
			macostest.PressOp("op", func(s *calcState) *macostest.App { return s.app }, calcOps...),
		},
		Check: func(t *fuzztape.T, s *calcState) {
			val, err := s.app.Value(selCalcDisplay)
			if err != nil {
				t.Fatalf("read calculator display: %v", err)
			}
			// Real macOS Calculator AX bug: after a 4+ digit grouped number
			// followed by a binary operator, AXValue contains a stray trailing
			// comma before the operator (e.g. "9,999, +"), whereas the visual
			// display shows "9,999+".
			if strings.Contains(val, ", ") {
				t.Fatalf("stray comma in Calculator AX display value: %q", val)
			}
		},
	}
	m.Run(t, 40)
}

func TestCalculatorCommaBug(t *testing.T) {
	if testing.Short() {
		t.Skip("skipping live Calculator.app GUI test in short mode")
	}
	if os.Getenv("MACOSTEST_GUI") != "1" {
		t.Skip("set MACOSTEST_GUI=1 to run live Calculator.app GUI tests")
	}
	if !macostest.Trusted() {
		t.Skip("macOS Accessibility permission not granted")
	}
	exe, err := os.Executable()
	if err != nil {
		t.Fatalf("os.Executable: %v", err)
	}
	cmd := exec.Command(exe, "-test.v", "-test.run=^TestCalculatorCommaChild$", "-fuzztape.seed=7")
	cmd.Env = append(os.Environ(), "MACOSTEST_RUN_CALC=1")
	out, err := cmd.CombinedOutput()
	s := string(out)
	if err == nil {
		t.Fatalf("expected Calculator stray-comma AX bug to reproduce, but test passed:\n%s", s)
	}
	if !strings.Contains(s, "stray comma in Calculator AX display value:") {
		t.Fatalf("unexpected failure:\n%s", s)
	}
	if !strings.Contains(s, "fuzztape: replay:") {
		t.Fatalf("missing ft1_ replay token:\n%s", s)
	}

	// Extract the ft1_ replay token and verify deterministic replay.
	var token string
	for _, line := range strings.Split(s, "\n") {
		if idx := strings.Index(line, "-fuzztape.replay="); idx >= 0 {
			token = strings.TrimSpace(line[idx+len("-fuzztape.replay="):])
			break
		}
	}
	if token == "" {
		t.Fatalf("could not parse replay token from:\n%s", s)
	}
	t.Logf("caught Calculator comma bug:\n%s", extractSummary(s))

	replayCmd := exec.Command(exe, "-test.v", "-test.run=^TestCalculatorCommaChild$", "-fuzztape.replay="+token)
	replayCmd.Env = append(os.Environ(), "MACOSTEST_RUN_CALC=1")
	replayOut, replayErr := replayCmd.CombinedOutput()
	if replayErr == nil || !strings.Contains(string(replayOut), "stray comma in Calculator AX display value:") {
		t.Fatalf("replay of %s did not reproduce:\n%s", token, replayOut)
	}
	t.Logf("verified deterministic replay of %s", token)
}
