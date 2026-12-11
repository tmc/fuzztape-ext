// Package macostest drives native macOS applications through the Accessibility
// (AX) API for [fuzztape.Machine] stateful fuzzing.
//
// It requires macOS (darwin) with Accessibility permission granted to the test
// host; callers should skip tests when [Trusted] returns false. On non-darwin
// platforms the package compiles and [Launch] returns [ErrUnsupported].
//
// Basic usage:
//
//	if !macostest.Trusted() {
//		t.Skip("accessibility permission not granted")
//	}
//	app, err := macostest.Launch(ctx, macostest.Config{Path: binaryPath})
//	defer app.Close()
//	_ = app.Press(macostest.Selector{Role: "AXButton", Title: "+1"})
package macostest
