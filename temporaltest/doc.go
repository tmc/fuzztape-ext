// Package temporaltest tests Temporal workflows (go.temporal.io/sdk) with
// fuzztape using a schedule-then-run architecture.
//
// Because [testsuite.TestWorkflowEnvironment.ExecuteWorkflow] runs a workflow
// to completion in one call, temporaltest draws the entire schedule of timed
// external events (signals, updates, queries, cancellation) and per-call
// activity outcomes up front from a [fuzztape.T] tape via [Draw], installs
// them on the test environment, and runs the workflow once via [Run].
//
// All randomness is drawn during [Draw]; mocks and callbacks never read from
// the tape. This keeps execution deterministic across replays and lets
// fuzztape's shrinker reduce failing schedules to minimal timelines.
//
//	sched := temporaltest.Draw(ft, spec)
//	out := temporaltest.Run(MyWorkflow, sched, opts)
package temporaltest
