package seedcover_test

import (
	"fmt"
	"os"

	"github.com/tmc/covutil"
	"github.com/tmc/fuzztape-ext/seedcover"
	"github.com/tmc/fuzztape/exp/extcoverage"
)

func ExampleCapture() {
	layout := extcoverage.Layout{Counters: 2, Digest: "build-1"}
	p, err := seedcover.Capture(layout, []byte{0, 42})
	fmt.Println(len(p.Profile.Counters), err)
	// Output: 2 <nil>
}

func Example() {
	dir, err := os.MkdirTemp("", "corpus")
	if err != nil {
		panic(err)
	}
	defer os.RemoveAll(dir)
	layout := extcoverage.Layout{Counters: 2, Digest: "build-1"}
	for name, data := range map[string][]byte{"a": {1, 0}, "b": {1, 1}} {
		p, err := seedcover.Capture(layout, data)
		if err != nil {
			panic(err)
		}
		p.ID = name
		if err := covutil.WritePodToDirectory(dir, p); err != nil {
			panic(err)
		}
	}
	c, err := seedcover.LoadCorpus(dir)
	if err != nil {
		panic(err)
	}
	for _, b := range c.Blocks() {
		fmt.Println(b.Span.StartLine, c.WhoHits(b))
	}
	fmt.Println("keep", c.Distill())
	// Output:
	// 1 [a b]
	// 2 [b]
	// keep [b]
}
