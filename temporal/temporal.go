package temporal

import (
	"fmt"
	"strings"
	"time"
)

// A Formula is a temporal property of a sequence of states of type S.
// Build one with [Now], [Always], [Eventually], [Next], and [Implies].
type Formula[S any] interface {
	String() string
	// step progresses the formula through one state: it returns the
	// formula the rest of the trace must satisfy.
	step(s S, c *stepCtx) Formula[S]
}

// stepCtx is the position of the state being stepped, and collects the
// reasons for a violation.
type stepCtx struct {
	n   int
	at  time.Time
	why []string
}

// Now returns the formula that holds in a state when p(state) is true.
// The name labels it in failure messages.
func Now[S any](name string, p func(S) bool) Formula[S] {
	return now[S]{name, p}
}

// Always returns the formula that holds when f holds in this and every
// later state.
func Always[S any](f Formula[S]) Formula[S] {
	return always[S]{f}
}

// Eventually returns the formula that holds when f holds in this or some
// later state. Unbounded, it never fails on a finite trace; see the package
// documentation. Use [Eventual.Within] or [Eventual.WithinTime] to bound it.
func Eventually[S any](f Formula[S]) Eventual[S] {
	return Eventual[S]{f}
}

// Next returns the formula that holds when f holds in the next state.
func Next[S any](f Formula[S]) Formula[S] {
	return next[S]{f}
}

// Implies returns the formula that holds when a does not hold or b holds.
func Implies[S any](a, b Formula[S]) Formula[S] {
	return implies[S]{a, b}
}

// An Eventual is the formula Eventually(f), which can be given a bound.
type Eventual[S any] struct {
	f Formula[S]
}

func (e Eventual[S]) String() string { return "eventually(" + e.f.String() + ")" }

func (e Eventual[S]) step(s S, c *stepCtx) Formula[S] {
	return or(e.f.step(s, c), Formula[S](e))
}

// Within returns the formula that holds when f holds in this state or one
// of the next n states. A negative n means 0.
func (e Eventual[S]) Within(n int) Formula[S] {
	return within[S]{f: e.f, steps: max(n, 0), d: -1}
}

// WithinTime returns the formula that holds when f holds in some state
// observed no more than d after this one. A negative d means 0.
//
// Because [Monitor.Observe] stamps states with [time.Now], WithinTime is
// nondeterministic across replays unless observations are supplied with
// [Monitor.ObserveAt] or run under [testing/synctest].
func (e Eventual[S]) WithinTime(d time.Duration) Formula[S] {
	return within[S]{f: e.f, steps: -1, d: max(d, 0)}
}

// A Monitor checks a formula against states observed one at a time.
// The zero value is not usable; construct one with [NewMonitor].
// A Monitor is not safe for concurrent use.
type Monitor[S any] struct {
	f   Formula[S]
	n   int
	err error
}

// NewMonitor returns a monitor for f that has observed no states.
func NewMonitor[S any](f Formula[S]) *Monitor[S] {
	return &Monitor[S]{f: f}
}

// Observe is ObserveAt(time.Now(), s).
func (m *Monitor[S]) Observe(s S) error {
	return m.ObserveAt(time.Now(), s)
}

// ObserveAt steps the formula through state s, observed at time at, and
// returns an error if the states observed so far violate it. Once a monitor
// reports a violation, it reports the same error for every later state.
func (m *Monitor[S]) ObserveAt(at time.Time, s S) error {
	if m.err != nil {
		return m.err
	}
	c := &stepCtx{n: m.n, at: at}
	before := m.f
	m.f = m.f.step(s, c)
	m.n++
	if isFalse(m.f) {
		why := strings.Join(c.why, "; ")
		if why == "" {
			why = "required " + before.String()
		}
		m.err = fmt.Errorf("temporal: violated at state %d: %s", c.n, why)
	}
	return m.err
}

// Pending returns the obligations the observed states leave open, such as
// an eventuality whose bound has not been reached. It omits the standing
// Always formulas, which are open on every finite trace. Pending obligations
// are not failures; see the package documentation.
func (m *Monitor[S]) Pending() []string {
	if m.err != nil {
		return nil
	}
	var out []string
	for _, f := range conjuncts(m.f) {
		if _, ok := f.(always[S]); ok {
			continue
		}
		if _, ok := f.(truth[S]); ok {
			continue
		}
		out = append(out, f.String())
	}
	return out
}

type truth[S any] bool

func (t truth[S]) String() string              { return fmt.Sprint(bool(t)) }
func (t truth[S]) step(S, *stepCtx) Formula[S] { return t }
func isFalse[S any](f Formula[S]) bool         { t, ok := f.(truth[S]); return ok && !bool(t) }
func isTrue[S any](f Formula[S]) bool          { t, ok := f.(truth[S]); return ok && bool(t) }

type now[S any] struct {
	name string
	p    func(S) bool
}

func (f now[S]) String() string { return f.name }

func (f now[S]) step(s S, _ *stepCtx) Formula[S] { return truth[S](f.p(s)) }

type always[S any] struct{ f Formula[S] }

func (f always[S]) String() string { return "always(" + f.f.String() + ")" }

func (f always[S]) step(s S, c *stepCtx) Formula[S] {
	r := f.f.step(s, c)
	if isFalse(r) && len(c.why) == 0 {
		c.why = append(c.why, f.f.String()+" is false")
	}
	return and(r, Formula[S](f))
}

type next[S any] struct{ f Formula[S] }

func (f next[S]) String() string { return "next(" + f.f.String() + ")" }

// step defers f to the next state: progression of next(f) is f itself.
func (f next[S]) step(S, *stepCtx) Formula[S] { return f.f }

type implies[S any] struct{ a, b Formula[S] }

func (f implies[S]) String() string { return f.a.String() + " implies " + f.b.String() }

func (f implies[S]) step(s S, c *stepCtx) Formula[S] {
	a := f.a.step(s, c)
	if isFalse(a) {
		return truth[S](true)
	}
	b := f.b.step(s, c)
	if isTrue(a) {
		return b
	}
	return or(not(a), b)
}

type negation[S any] struct{ f Formula[S] }

func (f negation[S]) String() string { return "not(" + f.f.String() + ")" }

func (f negation[S]) step(s S, c *stepCtx) Formula[S] { return not(f.f.step(s, c)) }

func not[S any](f Formula[S]) Formula[S] {
	switch f := f.(type) {
	case truth[S]:
		return !f
	case negation[S]:
		return f.f
	}
	return negation[S]{f}
}

// within is Eventually(f) bounded by steps observations (if steps >= 0) or
// by duration d (if d >= 0). Stepping it starts a deadline.
type within[S any] struct {
	f     Formula[S]
	steps int
	d     time.Duration
}

func (f within[S]) String() string {
	if f.steps >= 0 {
		return fmt.Sprintf("eventually(%s) within %d steps", f.f, f.steps)
	}
	return fmt.Sprintf("eventually(%s) within %v", f.f, f.d)
}

func (f within[S]) step(s S, c *stepCtx) Formula[S] {
	dl := deadline[S]{f: f.f, start: c.n, last: -1, bound: f.String()}
	if f.steps >= 0 {
		dl.last = c.n + f.steps
	} else {
		dl.until = c.at.Add(f.d)
	}
	return dl.step(s, c)
}

// deadline is a started bounded eventuality: f must hold at some state up
// to state number last (if last >= 0) or observed no later than until.
type deadline[S any] struct {
	f     Formula[S]
	start int
	last  int
	until time.Time
	bound string
}

func (f deadline[S]) String() string {
	if f.last >= 0 {
		return fmt.Sprintf("eventually(%s) by state %d", f.f, f.last)
	}
	return fmt.Sprintf("eventually(%s) by %s", f.f, f.until.Format(time.RFC3339Nano))
}

func (f deadline[S]) step(s S, c *stepCtx) Formula[S] {
	if f.last < 0 && c.at.After(f.until) {
		c.why = append(c.why, fmt.Sprintf("%s, started at state %d: did not hold in time", f.bound, f.start))
		return truth[S](false)
	}
	r := f.f.step(s, c)
	if isTrue(r) {
		return r
	}
	if f.last >= 0 && c.n >= f.last {
		if isFalse(r) {
			c.why = append(c.why, fmt.Sprintf("%s, started at state %d: did not hold by state %d", f.bound, f.start, c.n))
		}
		return r
	}
	return or(r, Formula[S](f))
}

type conj[S any] []Formula[S]

func (f conj[S]) String() string { return join(f, " and ") }

func (f conj[S]) step(s S, c *stepCtx) Formula[S] {
	var r Formula[S] = truth[S](true)
	for _, g := range f {
		r = and(r, g.step(s, c))
	}
	return r
}

type disj[S any] []Formula[S]

func (f disj[S]) String() string { return join(f, " or ") }

func (f disj[S]) step(s S, c *stepCtx) Formula[S] {
	var r Formula[S] = truth[S](false)
	for _, g := range f {
		r = or(r, g.step(s, c))
	}
	return r
}

func join[S any](fs []Formula[S], sep string) string {
	parts := make([]string, len(fs))
	for i, f := range fs {
		parts[i] = f.String()
	}
	return "(" + strings.Join(parts, sep) + ")"
}

func conjuncts[S any](f Formula[S]) []Formula[S] {
	if c, ok := f.(conj[S]); ok {
		return c
	}
	return []Formula[S]{f}
}

func disjuncts[S any](f Formula[S]) []Formula[S] {
	if d, ok := f.(disj[S]); ok {
		return d
	}
	return []Formula[S]{f}
}

// and returns a and b, simplified: constants are folded, nested
// conjunctions flattened and duplicate conjuncts dropped.
func and[S any](a, b Formula[S]) Formula[S] {
	switch {
	case isFalse(a) || isFalse(b):
		return truth[S](false)
	case isTrue(a):
		return b
	case isTrue(b):
		return a
	}
	return merge(conjuncts(a), conjuncts(b), func(fs []Formula[S]) Formula[S] { return conj[S](fs) })
}

// or returns a or b, simplified like [and].
func or[S any](a, b Formula[S]) Formula[S] {
	switch {
	case isTrue(a) || isTrue(b):
		return truth[S](true)
	case isFalse(a):
		return b
	case isFalse(b):
		return a
	}
	return merge(disjuncts(a), disjuncts(b), func(fs []Formula[S]) Formula[S] { return disj[S](fs) })
}

func merge[S any](a, b []Formula[S], build func([]Formula[S]) Formula[S]) Formula[S] {
	seen := make(map[string]bool)
	var out []Formula[S]
	for _, f := range append(append([]Formula[S](nil), a...), b...) {
		if k := f.String(); !seen[k] {
			seen[k] = true
			out = append(out, f)
		}
	}
	if len(out) == 1 {
		return out[0]
	}
	return build(out)
}
