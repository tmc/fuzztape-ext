// Package tapeview exports a fuzztape execution for interactive inspection.
// It keeps the input and operation offsets alongside the recorded outcomes.
// An execution can contain sensitive input. Review it before sharing it.
//
//	result := m.Exec(input)
//	err := tapeview.Write(w, "TestCache", input, result)
//
// The companion browser module also reads fuzztape v1 reports directly.
package tapeview
