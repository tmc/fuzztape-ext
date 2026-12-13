package hegel_test

import (
	"fmt"
	"sync/atomic"
	"testing"

	"github.com/tmc/fuzztape-ext/shims/hegel"
)

func TestStatelessProperty(t *testing.T) {
	hegel.Test(t, func(ht *hegel.T) {
		a := hegel.Draw(ht, hegel.Integers(-100, 100))
		b := hegel.Draw(ht, hegel.Integers(-100, 100))
		if a+b != b+a {
			ht.Errorf("addition not commutative: %d + %d", a, b)
		}
	}, hegel.WithTestCases(100))
}

func TestGeneratorsAndCombinators(t *testing.T) {
	hegel.Test(t, func(ht *hegel.T) {
		_ = hegel.Draw(ht, hegel.Booleans())
		_ = hegel.Draw(ht, hegel.WeightedBooleans(0.5))
		f := hegel.Draw(ht, hegel.Floats[float64]().Min(-10).Max(10))
		if f < -10 || f > 10 {
			ht.Errorf("float out of bounds: %v", f)
		}
		s := hegel.Draw(ht, hegel.Text().MinSize(2).MaxSize(6).Alphabet("abc"))
		if len(s) < 2 || len(s) > 6 {
			ht.Errorf("text length out of bounds: %q", s)
		}
		b := hegel.Draw(ht, hegel.Binary(1, 5))
		if len(b) < 1 || len(b) > 5 {
			ht.Errorf("binary length out of bounds: %d", len(b))
		}
		xs := hegel.Draw(ht, hegel.Lists(hegel.Integers(0, 10)).MinSize(1).MaxSize(5))
		if len(xs) < 1 || len(xs) > 5 {
			ht.Errorf("list length out of bounds: %d", len(xs))
		}
		us := hegel.Draw(ht, hegel.UniqueLists(hegel.Integers(0, 50)).MinSize(1).MaxSize(4))
		seen := map[int]bool{}
		for _, v := range us {
			if seen[v] {
				ht.Errorf("duplicate in unique list: %v", us)
			}
			seen[v] = true
		}
		mp := hegel.Draw(ht, hegel.Maps(hegel.Integers(0, 20), hegel.Just("ok")).MaxSize(4))
		if len(mp) > 4 {
			ht.Errorf("map too large: %d", len(mp))
		}
		ev := hegel.Draw(ht, hegel.Filter(hegel.Integers(0, 20), func(x int) bool { return x%2 == 0 }))
		if ev%2 != 0 {
			ht.Errorf("filter returned odd: %d", ev)
		}
		_ = hegel.Draw(ht, hegel.Optional(hegel.SampledFrom([]string{"x", "y"})))
		_ = hegel.Draw(ht, hegel.OneOf(hegel.Just(1), hegel.Map(hegel.Just(2), func(x int) int { return x * 2 })))
		_ = hegel.Draw(ht, hegel.FlatMap(hegel.Integers(1, 3), func(n int) hegel.Generator[int] {
			return hegel.Integers(0, n)
		}))
	}, hegel.WithTestCases(50))
}

type counter struct {
	n int
}

func (c *counter) RuleInc(hegel.TestCase) { c.n++ }

func (c *counter) RuleDec(tc hegel.TestCase) {
	tc.Assume(c.n > 0)
	c.n--
}

func (c *counter) InvariantNonNegative(tc hegel.TestCase) {
	if c.n < 0 {
		tc.Errorf("counter went negative: %d", c.n)
	}
}

func TestRunStatefulCounter(t *testing.T) {
	hegel.Test(t, func(ht *hegel.T) {
		var c counter
		hegel.RunStateful(ht, &c, hegel.WithStatefulStepCount(30))
	}, hegel.WithTestCases(50))
}

func TestMachineBridge(t *testing.T) {
	m := hegel.Machine("Counter", func() *counter { return &counter{} }, hegel.WithStatefulStepCount(30))
	m.Run(t, 50)
}

type poolMachine struct {
	p   *hegel.Pool[int]
	sum int
}

func (m *poolMachine) RuleAdd(tc hegel.TestCase) {
	if m.p == nil {
		m.p = hegel.NewPool[int](tc)
	}
	v := hegel.Draw(tc, hegel.Integers(1, 10))
	m.p.Add(tc, v)
	m.sum += v
}

func (m *poolMachine) RuleConsume(tc hegel.TestCase) {
	tc.Assume(m.p != nil && !m.p.IsEmpty())
	v := hegel.Draw(tc, m.p.ValuesConsumed())
	m.sum -= v
}

func (m *poolMachine) InvariantSumNonNegative(tc hegel.TestCase) {
	if m.sum < 0 {
		tc.Errorf("sum went negative: %d", m.sum)
	}
}

func TestPoolStateful(t *testing.T) {
	hegel.Test(t, func(ht *hegel.T) {
		var pm poolMachine
		hegel.RunStateful(ht, &pm, hegel.WithStatefulStepCount(25))
	}, hegel.WithTestCases(50))
}

type buggyCounter struct {
	n int
}

func (c *buggyCounter) RuleInc(hegel.TestCase) { c.n++ }
func (c *buggyCounter) InvariantUnderThree(tc hegel.TestCase) {
	if c.n >= 3 {
		tc.Errorf("counter reached %d", c.n)
	}
}

func TestMachineCatchesBug(t *testing.T) {
	m := hegel.Machine("BuggyCounter", func() *buggyCounter { return &buggyCounter{} }, hegel.WithStatefulStepCount(10))
	res := m.Exec([]byte{0, 0, 0, 0})
	if res.Failure == nil {
		t.Fatal("expected BuggyCounter to fail after 3 increments")
	}
}

func ExampleMachine() {
	m := hegel.Machine("Counter", func() *counter { return &counter{} }, hegel.WithStatefulStepCount(10))
	res := m.Exec([]byte{0, 0, 1})
	fmt.Println(res.Failure == nil, len(res.Records) > 0)
	// Output: true true
}

type atomicBank struct {
	total     atomic.Int64
	inRule    atomic.Int64
	overlapOk atomic.Bool
}

func (b *atomicBank) RuleTransfer(tc hegel.TestCase) {
	if b.inRule.Add(1) > 1 {
		b.overlapOk.Store(true)
	}
	defer b.inRule.Add(-1)
	delta := hegel.Draw(tc, hegel.Integers(int64(1), int64(50)))
	b.total.Add(delta)
	b.total.Add(-delta)
}

func (b *atomicBank) RuleAddZero(tc hegel.TestCase) {
	b.inRule.Add(1)
	defer b.inRule.Add(-1)
	_ = hegel.Draw(tc, hegel.Booleans())
	tc.Note("added zero")
}

func (b *atomicBank) InvariantJoinPointAndBalance(tc hegel.TestCase) {
	if active := b.inRule.Load(); active != 0 {
		tc.Errorf("invariant ran while %d rules still active", active)
	}
	if got := b.total.Load(); got != 0 {
		tc.Errorf("total drifted to %d", got)
	}
}

func TestRunStatefulConcurrent(t *testing.T) {
	hegel.Test(t, func(ht *hegel.T) {
		var b atomicBank
		hegel.RunStateful(ht, &b,
			hegel.WithConcurrency(),
			hegel.WithStatefulStepCount(20),
		)
	}, hegel.WithTestCases(25), hegel.SuppressHealthCheck(hegel.TooSlow))
}

func TestRunStatefulBoundedConcurrency(t *testing.T) {
	hegel.Test(t, func(ht *hegel.T) {
		var b atomicBank
		hegel.RunStateful(ht, &b,
			hegel.WithBoundedConcurrency(4),
			hegel.WithStatefulStepCount(15),
		)
	}, hegel.WithTestCases(20))
}
