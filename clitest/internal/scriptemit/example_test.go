package scriptemit_test

import (
	"fmt"

	"github.com/tmc/fuzztape-ext/clitest/internal/scriptemit"
)

func ExampleQuote() {
	for _, arg := range []string{"add", "two words", "it's", "$WORK"} {
		q, _ := scriptemit.Quote(arg)
		fmt.Println(q)
	}
	_, ok := scriptemit.Quote("a\nb")
	fmt.Println(ok)
	// Output:
	// add
	// 'two words'
	// 'it''s'
	// '$WORK'
	// false
}

func ExampleFormat() {
	out, err := scriptemit.Format(&scriptemit.Script{
		Comments: []string{"adding twice fails"},
		Steps: []scriptemit.Step{
			{Args: []string{"mycli", "add", "x"}, Stdout: "added x\n"},
			{Args: []string{"mycli", "list"}, Stdout: "x\ny\n", Stderr: "warning: slow\n"},
			{Args: []string{"mycli", "add", "x"}, Status: scriptemit.StatusFail, NoPanic: true},
		},
	})
	if err != nil {
		fmt.Println(err)
		return
	}
	fmt.Printf("%s", out)
	// Output:
	// # adding twice fails
	// mycli add x
	// stdout '^added x$'
	// mycli list
	// cmp stdout list.stdout
	// stderr '^warning: slow$'
	// ! mycli add x
	// ! stderr '^(panic: |fatal error: )'
	// -- list.stdout --
	// x
	// y
}
