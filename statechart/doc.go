// Package statechart tests a system against an sc statechart with
// fuzztape.
//
// A [Chart] is a statechart with data, in the github.com/tmc/sc format.
// Its events declare a finite list of values for each parameter, and
// the chart's alphabet, [Chart.Events], is every combination of them.
// Its observations are CEL expressions over the active states and the
// context that evaluate to strings.
//
// [Machine] returns a [fuzztape.Machine] that runs the chart beside a
// system under test, reached through an [Adapter]. Each op draws one
// event, from the adapter's [Adapter.Events] or else from the chart's
// alphabet, steps the chart and applies the event to the system. After
// every op the machine compares each of the chart's observations with
// the system's.
//
// The chart is strict: an event that fires no transition, or a guard or
// action that fails to evaluate, is a failure. A behaviour such as
// "ignore this request" must be a named transition, so the chart cannot
// pass by saying nothing about an event the system accepts.
//
// Usage:
//
//	c, err := statechart.Parse(chartText)
//	...
//	m := statechart.Machine(c, adapter)
//	m.Name = "FuzzNotes"
//	m.Run(t, 1000)
package statechart
