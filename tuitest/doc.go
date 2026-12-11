// Package tuitest drives interactive terminal applications over a headless PTY
// and VT100 emulator for [fuzztape.Machine] stateful property tests.
//
// Start launches a process in a fresh PTY with a deterministic environment
// (TERM=xterm-256color, NO_COLOR=1) and settles its initial draw. Op helpers
// (KeyOp, TypeOp, ResizeOp) send user inputs and wait until the terminal
// stream goes quiet. Term.String dumps the normalized screen so fuzztape
// prints the visible terminal state after each shrunk step.
package tuitest
