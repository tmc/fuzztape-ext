// Package clitest drives Go command-line programs from fuzztape machines
// and turns what they did into rsc.io/script test scripts.
//
// [Build] compiles each program with go build -cover and an overlay that
// makes counter flushing reliable. [Binaries.Install] adds the programs to a
// [script.Engine] as commands that read back, for every invocation, the
// blocks the program executed. A [Session] is the per-input handle an
// [fuzztape.Op] uses to run those commands; the blocks it sees steer
// [fuzztape.Machine.Run] through [fuzztape.T.Target].
//
// [Emit] replays one tape twice and writes the recorded session as a txtar
// script that uses only stock rsc.io/script commands and the program names.
// Output the two replays disagree on is not asserted. [Synthesize] explores
// a machine, selects a small set of tapes that covers every block it found
// stably, shrinks each tape while those blocks stay covered, and emits one
// script per tape.
//
// An op must name files relative to the session's working directory and
// run programs only through [Session.Run]; a machine that does otherwise
// produces tapes that [Emit] reports as unrepresentable.
package clitest
