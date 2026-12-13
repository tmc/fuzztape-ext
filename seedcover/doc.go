// Package seedcover indexes coverage by fuzz seed.
//
// Record each seed in a fresh subdirectory of one corpus directory.
// Use GOCOVERDIR with a Go binary built with -cover, or write the
// result of [Capture] with covutil.WritePodToDirectory, setting the
// pod ID to the seed name. Use [LoadCorpus] to query the saved runs.
package seedcover
