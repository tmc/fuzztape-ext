package difftest_test

import (
	"fmt"
	"strconv"
	"strings"

	"github.com/tmc/fuzztape"
	"github.com/tmc/fuzztape-ext/difftest"
	"github.com/tmc/fuzztape-ext/mutant"
)

func Example() {
	c := difftest.Case[string, string]{
		Name:      "upper",
		Gen:       fuzztape.StringASCII(16),
		Describe:  strconv.Quote,
		Reference: func(s string) (string, error) { return strings.ToUpper(s), nil },
		// The candidate loses every 'q'.
		Candidate: func(s string) (string, error) {
			return strings.ToUpper(strings.ReplaceAll(s, "q", "")), nil
		},
		Compare: difftest.Equal[string],
	}
	m := c.Machine()
	data, _, ok := mutant.Catch(m, 1000, 1)
	if !ok {
		fmt.Println("no failing input")
		return
	}
	r := m.Exec(m.Shrink(data, difftest.Fails(difftest.Mismatch)))
	k, _ := difftest.KindOf(r)
	fmt.Printf("%v on input %s\n", k, r.Records[0].Args)
	// Output:
	// mismatch on input "q"
}
