// Package scriptemit formats test scripts in the txtar archive format
// understood by rsc.io/script and its scripttest runner.
//
// A [Script] holds comments, environment settings, command [Step]s and
// fixture [File]s. [Format] renders it as a txtar archive whose comment
// section is the script and whose files are the fixtures.
//
// The package imports nothing outside the standard library, and the
// scripts it emits need no import of this module to run.
//
// # Commands
//
// Each [Step] is one script command line: either a command registered
// with the script engine (Args: {"mycli", "add", "x"}) or an exec
// (Args: {"exec", "mycli", "add", "x"}). The first word is written
// verbatim and must be a bare word; the remaining words are quoted with
// [Quote].
//
// Expected output is compared through files, because the cmp command of
// rsc.io/script compares two files (stdout and stderr name the output
// buffers). Step i (counting from 1) uses the generated files
// stepI.stdout and stepI.stderr, which must not collide with names in
// [Script.Files].
//
// Every emitted script uses only the stock commands of rsc.io/script
// (env, cmp, stdout, stderr, "!" and "?") plus the command names the
// caller supplies in [Step.Args]. There is no way to supply standard
// input.
//
// # Unrepresentable input
//
// Format never alters its input. Values that cannot be written exactly
// are rejected with an error wrapping [ErrUnrepresentable].
package scriptemit
