// Package flaky measures replay reproduction rates (N/M) and shrinks
// nondeterministic failing inputs using repeated trials.
//
// [Replay] and [ReplayToken] execute a failing input or ft1_ replay token
// multiple times and report the reproduction [Rate]. [Shrink] reduces a
// failing input by accepting a smaller candidate only when it reproduces the
// failure at a stated minimum hit rate (default 3 of 5 trials, with early
// stopping).
//
//	rate := flaky.Replay(m, input, 5)
//	res := flaky.Shrink(m, input, flaky.ShrinkOptions{Trials: 5, MinHits: 3})
package flaky
