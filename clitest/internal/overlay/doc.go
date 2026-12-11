// Package overlay generates a go build -overlay file that adds a
// signal-safe coverage flusher to binaries built with go build -cover.
//
// A -cover binary writes its counters to GOCOVERDIR only on normal exit.
// Generate returns an overlay that adds an init function to the
// standard library's coverage writer (internal/coverage/cfile). The
// function handles SIGTERM and SIGINT: it writes the metadata and
// counters to GOCOVERDIR, then exits with status 128+signal. If
// FUZZTAPE_COV_FD is set, the counter data is written to that file
// descriptor instead. Any covermode works.
//
// When Options.FlushOnPanic is true, Generate also overlays
// runtime/panic.go so an unhandled panic runs registered exit hooks
// (flushing coverage to GOCOVERDIR) immediately before fatalpanic
// terminates the process with exit status 2.
//
// The hook is not placed in package main because cmd/cover reads the
// original path of every instrumented file and ignores its overlay
// replacement, and because go build rejects an overlay that adds a file
// to an instrumented package. Standard library packages are not
// instrumented, so a replacement there takes effect. Counts, line
// numbers and the main package are untouched.
//
// All injected identifiers begin with _fuzztape_. Generate composes
// with a user overlay: entries are preserved, and if the user already
// replaces the target file, that replacement is the input to the
// injection.
package overlay
