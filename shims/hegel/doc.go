// Package hegel is a pure-Go compatibility and benchmarking shim for hegel-go,
// backed by [github.com/tmc/fuzztape].
//
// It lets existing hegel-go property and stateful tests run on fuzztape's
// pure-Go engine (with choice-level shrinking, corpus persistence, and zero
// native FFI) by swapping a single import path:
//
//	import "github.com/tmc/fuzztape-ext/shims/hegel"
//
// Supported surface: [Test], [Workload], [T], [TestCase], [Draw], [RunStateful],
// [WithConcurrency], [WithBoundedConcurrency], [SuppressHealthCheck], [Pool],
// core generators ([Integers], [Booleans], [WeightedBooleans], [Floats],
// [Text], [Binary], [Just], [SampledFrom], [Lists], [UniqueLists], [Maps]),
// and combinators ([Map], [FlatMap], [Filter], [OneOf], [Optional]).
//
// Not mirrored: regex/IP/temporal/UUID generators, AST-based draw reporting,
// libhegel's statistical nondeterminism mode, and T.Failed, T.Event and
// T.EventValue, which are no-ops (Failed always reports false). For idiomatic Go tests with
// compile-time typed ops, [fuzztape.Op.When] guards, synctest bubbles, and
// DPOR scheduling, use package [github.com/tmc/fuzztape] directly.
//
// The shim is experimental. Its API mirrors hegel-go v0.10.x and changes
// when hegel-go's does, independently of fuzztape's own API. It is a
// separate module, github.com/tmc/fuzztape-ext/shims/hegel, so fuzztape itself
// gains nothing from it.
package hegel
