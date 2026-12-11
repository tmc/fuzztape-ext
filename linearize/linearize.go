package linearize

import (
	"context"
	"fmt"
	"math"
)

// Op records one completed operation in a concurrent history with monotonic
// Call and Return timestamps (Call <= Return).
type Op[In, Out any] struct {
	Client int
	Input  In
	Output Out
	Call   int64
	Return int64
}

// Model defines the sequential specification checked by [Check],
// [CheckWithOrder], and [CheckContext].
type Model[S, In, Out any] struct {
	// Init returns the initial sequential state.
	Init func() S
	// Step checks whether executing input in state can legally produce output,
	// returning (true, nextState) if so.
	Step func(state S, input In, output Out) (ok bool, next S)
	// Key optionally maps state to a comparable value for memoization.
	// If nil, fmt.Sprint(state) is used.
	Key func(state S) any
}

// Check reports whether ops is linearizable with respect to model.
func Check[S, In, Out any](model Model[S, In, Out], ops []Op[In, Out]) bool {
	ok, _ := CheckWithOrder(model, ops)
	return ok
}

// CheckWithOrder reports whether ops is linearizable with respect to model.
// When ok is true, order contains a valid linearization permutation of indices
// into ops.
func CheckWithOrder[S, In, Out any](model Model[S, In, Out], ops []Op[In, Out]) (ok bool, order []int) {
	ok, order, _ = CheckContext(context.Background(), model, ops)
	return ok, order
}

// CheckContext is like [CheckWithOrder] but stops early with ctx.Err() if ctx
// is cancelled or times out.
func CheckContext[S, In, Out any](ctx context.Context, model Model[S, In, Out], ops []Op[In, Out]) (ok bool, order []int, err error) {
	n := len(ops)
	if n == 0 {
		return true, nil, nil
	}
	if model.Init == nil || model.Step == nil {
		return false, nil, fmt.Errorf("linearize: Model.Init and Model.Step must be non-nil")
	}

	keyFn := model.Key
	if keyFn == nil {
		keyFn = func(s S) any { return fmt.Sprint(s) }
	}

	if n <= 64 {
		return checkFast64(ctx, model, keyFn, ops)
	}
	return checkGeneral(ctx, model, keyFn, ops)
}

type memoKey64 struct {
	mask  uint64
	state any
}

func checkFast64[S, In, Out any](
	ctx context.Context,
	model Model[S, In, Out],
	keyFn func(S) any,
	ops []Op[In, Out],
) (bool, []int, error) {
	n := len(ops)
	all := uint64(1)<<uint(n) - 1
	if n == 64 {
		all = ^uint64(0)
	}
	visited := make(map[memoKey64]struct{})
	order := make([]int, 0, n)

	var dfs func(mask uint64, state S) (bool, error)
	dfs = func(mask uint64, state S) (bool, error) {
		if mask == all {
			return true, nil
		}
		if err := ctx.Err(); err != nil {
			return false, err
		}
		mk := memoKey64{mask: mask, state: keyFn(state)}
		if _, seen := visited[mk]; seen {
			return false, nil
		}

		// Earliest Return among un-linearized operations.
		var minRet int64 = math.MaxInt64
		for i := range n {
			if mask&(uint64(1)<<uint(i)) == 0 && ops[i].Return < minRet {
				minRet = ops[i].Return
			}
		}

		// Any un-linearized op whose Call <= minRet can be linearized next.
		for i := range n {
			bit := uint64(1) << uint(i)
			if mask&bit != 0 || ops[i].Call > minRet {
				continue
			}
			valid, next := model.Step(state, ops[i].Input, ops[i].Output)
			if !valid {
				continue
			}
			order = append(order, i)
			ok, err := dfs(mask|bit, next)
			if err != nil {
				return false, err
			}
			if ok {
				return true, nil
			}
			order = order[:len(order)-1]
		}

		visited[mk] = struct{}{}
		return false, nil
	}

	ok, err := dfs(0, model.Init())
	if !ok || err != nil {
		return false, nil, err
	}
	return true, order, nil
}

type memoKeyGen struct {
	mask  string
	state any
}

func checkGeneral[S, In, Out any](
	ctx context.Context,
	model Model[S, In, Out],
	keyFn func(S) any,
	ops []Op[In, Out],
) (bool, []int, error) {
	n := len(ops)
	done := make([]byte, n)
	for i := range done {
		done[i] = '0'
	}
	visited := make(map[memoKeyGen]struct{})
	order := make([]int, 0, n)

	var dfs func(rem int, state S) (bool, error)
	dfs = func(rem int, state S) (bool, error) {
		if rem == 0 {
			return true, nil
		}
		if err := ctx.Err(); err != nil {
			return false, err
		}
		mk := memoKeyGen{mask: string(done), state: keyFn(state)}
		if _, seen := visited[mk]; seen {
			return false, nil
		}

		var minRet int64 = math.MaxInt64
		for i := range n {
			if done[i] == '0' && ops[i].Return < minRet {
				minRet = ops[i].Return
			}
		}

		for i := range n {
			if done[i] != '0' || ops[i].Call > minRet {
				continue
			}
			valid, next := model.Step(state, ops[i].Input, ops[i].Output)
			if !valid {
				continue
			}
			done[i] = '1'
			order = append(order, i)
			ok, err := dfs(rem-1, next)
			if err != nil {
				return false, err
			}
			if ok {
				return true, nil
			}
			order = order[:len(order)-1]
			done[i] = '0'
		}

		visited[mk] = struct{}{}
		return false, nil
	}

	ok, err := dfs(n, model.Init())
	if !ok || err != nil {
		return false, nil, err
	}
	return true, order, nil
}
