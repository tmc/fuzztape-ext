package linearize_test

import (
	"context"
	"fmt"
	"sync"
	"sync/atomic"
	"testing"

	"github.com/tmc/fuzztape-exp/linearize"
)

type regIn struct {
	write bool
	val   int
}

var registerModel = linearize.Model[int, regIn, int]{
	Init: func() int { return 0 },
	Step: func(state int, in regIn, out int) (bool, int) {
		if in.write {
			return true, in.val
		}
		return out == state, state
	},
	Key: func(state int) any { return state },
}

func TestLinearizableRegister(t *testing.T) {
	// Overlapping write(1) and reads seeing 0 and 1: linearizable as R(0), W(1), R(1).
	ops := []linearize.Op[regIn, int]{
		{Client: 0, Input: regIn{write: true, val: 1}, Call: 0, Return: 10},
		{Client: 1, Input: regIn{write: false}, Output: 1, Call: 2, Return: 8},
		{Client: 2, Input: regIn{write: false}, Output: 0, Call: 3, Return: 9},
	}
	ok, order := linearize.CheckWithOrder(registerModel, ops)
	if !ok {
		t.Fatal("expected linearizable history, got false")
	}
	if len(order) != len(ops) {
		t.Fatalf("order len = %d, want %d", len(order), len(ops))
	}
	// Verify real-time precedence and sequential validity on returned order.
	pos := make([]int, len(ops))
	st := registerModel.Init()
	for p, idx := range order {
		pos[idx] = p
		valid, next := registerModel.Step(st, ops[idx].Input, ops[idx].Output)
		if !valid {
			t.Fatalf("order %v invalid at step %d (op %d)", order, p, idx)
		}
		st = next
	}
	for i := range ops {
		for j := range ops {
			if ops[i].Return < ops[j].Call && pos[i] > pos[j] {
				t.Fatalf("order %v violates real-time precedence %d before %d", order, i, j)
			}
		}
	}
}

func TestNonLinearizableStaleRead(t *testing.T) {
	// Planted bug: write(1) finishes at t=5, then read at t=6..8 returns stale 0.
	ops := []linearize.Op[regIn, int]{
		{Client: 0, Input: regIn{write: true, val: 1}, Call: 1, Return: 5},
		{Client: 1, Input: regIn{write: false}, Output: 0, Call: 6, Return: 8},
	}
	if linearize.Check(registerModel, ops) {
		t.Fatal("expected non-linearizable stale read to be rejected")
	}
}

func TestNonLinearizableConflictingReads(t *testing.T) {
	// Classic non-linearizable history:
	//   W(1) [0,10], R->1 [1,3], R->0 [4,6]
	// Once R->1 completes at t=3, W(1) must already have taken effect, so a
	// subsequent R starting at t=4 cannot observe 0.
	ops := []linearize.Op[regIn, int]{
		{Client: 0, Input: regIn{write: true, val: 1}, Call: 0, Return: 10},
		{Client: 1, Input: regIn{write: false}, Output: 1, Call: 1, Return: 3},
		{Client: 2, Input: regIn{write: false}, Output: 0, Call: 4, Return: 6},
	}
	if linearize.Check(registerModel, ops) {
		t.Fatal("expected non-linearizable conflicting reads to be rejected")
	}
}

func TestConcurrentAtomicRegisterVsBuggyRegister(t *testing.T) {
	// 1. Known-linearizable: real concurrent goroutines on atomic.Int64.
	var reg atomic.Int64
	var clk atomic.Int64
	var mu sync.Mutex
	var ops []linearize.Op[regIn, int]
	var wg sync.WaitGroup

	for c := range 4 {
		wg.Add(1)
		go func(client int) {
			defer wg.Done()
			for j := range 4 {
				call := clk.Add(1)
				if j%2 == 0 {
					v := client*10 + j + 1
					reg.Store(int64(v))
					ret := clk.Add(1)
					mu.Lock()
					ops = append(ops, linearize.Op[regIn, int]{Client: client, Input: regIn{write: true, val: v}, Call: call, Return: ret})
					mu.Unlock()
				} else {
					out := int(reg.Load())
					ret := clk.Add(1)
					mu.Lock()
					ops = append(ops, linearize.Op[regIn, int]{Client: client, Input: regIn{write: false}, Output: out, Call: call, Return: ret})
					mu.Unlock()
				}
			}
		}(c)
	}
	wg.Wait()

	if !linearize.Check(registerModel, ops) {
		t.Fatalf("atomic.Int64 history (%d ops) reported non-linearizable", len(ops))
	}

	// 2. Planted bug: append a stale read (0) strictly after all writes completed.
	after := clk.Add(1)
	buggyOps := append(append([]linearize.Op[regIn, int](nil), ops...), linearize.Op[regIn, int]{
		Client: 99,
		Input:  regIn{write: false},
		Output: 0,
		Call:   after,
		Return: after + 1,
	})
	if linearize.Check(registerModel, buggyOps) {
		t.Fatal("expected planted stale read after atomic writes to be caught")
	}
}

func TestCheckContextCancelled(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	ops := []linearize.Op[regIn, int]{{Client: 0, Input: regIn{write: true, val: 1}, Call: 0, Return: 1}}
	_, _, err := linearize.CheckContext(ctx, registerModel, ops)
	if err == nil {
		t.Fatal("expected context.Canceled error")
	}
}

func BenchmarkCheck(b *testing.B) {
	for _, n := range []int{8, 12, 16, 20, 24} {
		// Staggered concurrent history with overlap window of 4 ops.
		ops := make([]linearize.Op[regIn, int], n)
		cur := 0
		for i := range n {
			call := int64(i * 2)
			ret := int64(i*2 + 6)
			if i%3 == 0 {
				cur = i + 1
				ops[i] = linearize.Op[regIn, int]{Client: i % 4, Input: regIn{write: true, val: cur}, Call: call, Return: ret}
			} else {
				ops[i] = linearize.Op[regIn, int]{Client: i % 4, Input: regIn{write: false}, Output: cur, Call: call, Return: ret}
			}
		}
		b.Run(fmt.Sprintf("ops=%d", n), func(b *testing.B) {
			for range b.N {
				if !linearize.Check(registerModel, ops) {
					b.Fatal("expected linearizable")
				}
			}
		})
	}
}
