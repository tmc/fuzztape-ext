package runreport_test

import (
	"fmt"
	"log"
	"strings"

	"github.com/tmc/fuzztape-ext/runreport"
)

func Example() {
	// A report line as fuzztape v0.5.0 writes it.
	const report = `{"v":1,"kind":"health","package":"probe","test":"TestProbe","summary":"200 cases: 200 valid, 0 rejected (0 with no op enabled), 0 overrun; ops: 11870 selected, 4914 rejected","failed":false}`
	recs, err := runreport.Read(strings.NewReader(report))
	if err != nil {
		log.Fatal(err)
	}
	c, err := recs[0].Counts()
	if err != nil {
		log.Fatal(err)
	}
	fmt.Printf("%s: %d of %d cases valid, %d of %d op selections rejected\n",
		recs[0].Test, c.Valid, c.Cases, c.OpsRejected, c.OpsSelected)
	// Output:
	// TestProbe: 200 of 200 cases valid, 4914 of 11870 op selections rejected
}
