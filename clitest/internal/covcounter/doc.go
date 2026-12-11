// Package covcounter decodes Go coverage counter files into bit sets.
//
// Decode reads the binary covcounters format (magic "\x00cwm", version 1)
// written by -cover binaries under GOCOVERDIR and by
// runtime/coverage.WriteCounters. Each executed counter becomes one bit in
// a BitSet, indexed densely through a Universe.
//
// ReadDir decodes every covcounters.* file in a directory. If any file has
// an unknown magic or version, ReadDir falls back to
// "go tool covdata textfmt" and reports that it did so, so that coverage is
// never silently dropped.
//
// Bit indices from the fast path and from the fallback path name blocks
// differently; do not compare bit sets across paths within one Universe
// unless both were produced by the same path.
package covcounter
