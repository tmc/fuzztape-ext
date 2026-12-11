package distribution_test

import (
	"fmt"

	"github.com/tmc/fuzztape-exp/distribution"
)

// Compare reports the fit and, for each outcome, the standard error of
// its frequency: here about 0.005 for 6000 draws of a fair die, so a
// face off by more than about 0.015 would show.
func ExampleCompare() {
	counts := map[int]int{1: 1021, 2: 987, 3: 1003, 4: 972, 5: 1010, 6: 1007}
	want := map[int]float64{1: 1. / 6, 2: 1. / 6, 3: 1. / 6, 4: 1. / 6, 5: 1. / 6, 6: 1. / 6}
	r, err := distribution.Compare(counts, want)
	if err != nil {
		fmt.Println(err)
		return
	}
	fmt.Println(r)
	// Output:
	// value           count      freq      prob    stderr       z
	// 1                1021   0.17017   0.16667   0.00481    0.73
	// 2                 987   0.16450   0.16667   0.00481   -0.45
	// 3                1003   0.16717   0.16667   0.00481    0.10
	// 4                 972   0.16200   0.16667   0.00481   -0.97
	// 5                1010   0.16833   0.16667   0.00481    0.35
	// 6                1007   0.16783   0.16667   0.00481    0.24
	// n=6000 chi2=1.552 df=5 p=0.907
}
