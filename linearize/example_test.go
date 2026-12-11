package linearize_test

import (
	"context"
	"fmt"

	"github.com/tmc/fuzztape-exp/linearize"
)

func Example() {
	type in struct {
		write bool
		val   int
	}
	model := linearize.Model[int, in, int]{
		Init: func() int { return 0 },
		Step: func(st int, req in, resp int) (bool, int) {
			if req.write {
				return true, req.val
			}
			return resp == st, st
		},
	}
	ops := []linearize.Op[in, int]{
		{Client: 0, Input: in{write: true, val: 7}, Call: 0, Return: 5},
		{Client: 1, Input: in{write: false}, Output: 7, Call: 2, Return: 6},
	}
	fmt.Println(linearize.Check(model, ops))
	// Output:
	// true
}

func ExampleCheck() {
	model := linearize.Model[int, int, int]{
		Init: func() int { return 0 },
		Step: func(st, add, out int) (bool, int) {
			return out == st+add, st + add
		},
	}
	fmt.Println(linearize.Check(model, []linearize.Op[int, int]{
		{Client: 0, Input: 1, Output: 1, Call: 0, Return: 2},
		{Client: 1, Input: 2, Output: 3, Call: 1, Return: 4},
	}))
	// Output:
	// true
}

func ExampleCheckWithOrder() {
	model := linearize.Model[int, int, int]{
		Init: func() int { return 0 },
		Step: func(st, add, out int) (bool, int) {
			return out == st+add, st + add
		},
	}
	ok, order := linearize.CheckWithOrder(model, []linearize.Op[int, int]{
		{Client: 0, Input: 2, Output: 3, Call: 0, Return: 5},
		{Client: 1, Input: 1, Output: 1, Call: 0, Return: 5},
	})
	fmt.Println(ok, order)
	// Output:
	// true [1 0]
}

func ExampleCheckContext() {
	model := linearize.Model[int, int, int]{
		Init: func() int { return 0 },
		Step: func(st, add, out int) (bool, int) {
			return out == st+add, st + add
		},
	}
	ok, order, err := linearize.CheckContext(context.Background(), model, []linearize.Op[int, int]{
		{Client: 0, Input: 5, Output: 5, Call: 0, Return: 1},
	})
	fmt.Println(ok, order, err)
	// Output:
	// true [0] <nil>
}
