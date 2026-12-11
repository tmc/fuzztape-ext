// Command machinegen generates a fuzztape.Machine test skeleton from a Go
// type's exported methods.
package main

import (
	"flag"
	"fmt"
	"os"

	"github.com/tmc/fuzztape-exp/machinegen"
)

func main() {
	pkg := flag.String("pkg", "", "Go package import path or directory (required)")
	typ := flag.String("type", "", "exported type name inside -pkg (required)")
	out := flag.String("out", "", "output file path (default stdout)")
	outPkg := flag.String("outpkg", "", "package name for generated test file")
	testName := flag.String("test", "", "generated test function name")
	iters := flag.Int("iters", 100, "default Machine.Run iteration count")
	maxOps := flag.Int("max-ops", 24, "default Machine.MaxOps")
	raceDiff := flag.Bool("race-diff", false, "include a concurrent -race differential test")
	noPanic := flag.Bool("no-panic", false, "annotate Check with no-panic mode")
	flag.Parse()

	res, err := machinegen.Generate(machinegen.Config{
		Package:    *pkg,
		TypeName:   *typ,
		OutPkg:     *outPkg,
		TestName:   *testName,
		Iterations: *iters,
		MaxOps:     *maxOps,
		RaceDiff:   *raceDiff,
		NoPanic:    *noPanic,
	})
	if err != nil {
		fmt.Fprintf(os.Stderr, "machinegen: %v\n", err)
		os.Exit(1)
	}
	if *out == "" {
		_, _ = os.Stdout.Write(res.Source)
		return
	}
	if err := os.WriteFile(*out, res.Source, 0o644); err != nil {
		fmt.Fprintf(os.Stderr, "machinegen: write %s: %v\n", *out, err)
		os.Exit(1)
	}
}
