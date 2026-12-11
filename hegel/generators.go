package hegel

import (
	"math"

	"github.com/tmc/fuzztape"
)

// Generator produces values of type V from a [TestCase].
type Generator[V any] interface {
	draw(tc TestCase) V
}

type genFunc[V any] func(tc TestCase) V

func (f genFunc[V]) draw(tc TestCase) V { return f(tc) }

// Draw draws a value from g using tc.
func Draw[V any](tc TestCase, g Generator[V]) V {
	return g.draw(tc)
}

type integer interface {
	~int | ~int8 | ~int16 | ~int32 | ~int64 |
		~uint | ~uint8 | ~uint16 | ~uint32 | ~uint64 | ~uintptr
}

type float interface {
	~float32 | ~float64
}

// Integers returns a generator for integers in [minVal, maxVal].
func Integers[V integer](minVal, maxVal V) Generator[V] {
	if minVal > maxVal {
		panic("hegel: Integers minVal > maxVal")
	}
	return genFunc[V](func(tc TestCase) V {
		if minVal == maxVal {
			return minVal
		}
		ft := tc.ft()
		// Use IntN when the span fits in int for clean choice-level shrinking.
		if minVal >= 0 && uint64(maxVal)-uint64(minVal) < uint64(math.MaxInt) {
			span := int(uint64(maxVal)-uint64(minVal)) + 1
			return minVal + V(ft.IntN(span))
		}
		if minVal < 0 && maxVal >= 0 {
			uSpan := uint64(maxVal) + uint64(-(minVal + 1)) + 1
			if uSpan < uint64(math.MaxInt) {
				off := ft.IntN(int(uSpan) + 1)
				return minVal + V(off)
			}
		}
		if minVal < 0 && maxVal < 0 {
			uSpan := uint64(maxVal - minVal)
			if uSpan < uint64(math.MaxInt) {
				return minVal + V(ft.IntN(int(uSpan)+1))
			}
		}
		// Full-width fallback.
		raw := ft.Uint64()
		uSpan := uint64(maxVal) - uint64(minVal)
		if uSpan == math.MaxUint64 {
			return V(raw)
		}
		return minVal + V(raw%(uSpan+1))
	})
}

// Booleans returns a generator for bool values.
func Booleans() Generator[bool] {
	return genFunc[bool](func(tc TestCase) bool {
		return tc.ft().Bool()
	})
}

// WeightedBooleans returns a generator that returns true with probability p.
func WeightedBooleans(p float64) Generator[bool] {
	if p < 0 || p > 1 || math.IsNaN(p) {
		panic("hegel: WeightedBooleans p out of [0, 1]")
	}
	return genFunc[bool](func(tc TestCase) bool {
		if p == 0 {
			return false
		}
		if p == 1 {
			return true
		}
		const scale = 10000
		return tc.ft().IntN(scale) < int(p*scale)
	})
}

// FloatGenerator builds a generator for floating-point values.
type FloatGenerator[V float] struct {
	hasMin     bool
	minVal     V
	hasMax     bool
	maxVal     V
	allowNaN   bool
	allowInf   bool
	excludeMin bool
	excludeMax bool
}

// Floats returns a [FloatGenerator] with default finite bounds.
func Floats[V float]() FloatGenerator[V] {
	return FloatGenerator[V]{allowNaN: false, allowInf: false}
}

func (g FloatGenerator[V]) Min(v V) FloatGenerator[V]              { g.hasMin, g.minVal = true, v; return g }
func (g FloatGenerator[V]) Max(v V) FloatGenerator[V]              { g.hasMax, g.maxVal = true, v; return g }
func (g FloatGenerator[V]) AllowNaN(v bool) FloatGenerator[V]      { g.allowNaN = v; return g }
func (g FloatGenerator[V]) AllowInfinity(v bool) FloatGenerator[V] { g.allowInf = v; return g }
func (g FloatGenerator[V]) ExcludeMin() FloatGenerator[V]          { g.excludeMin = true; return g }
func (g FloatGenerator[V]) ExcludeMax() FloatGenerator[V]          { g.excludeMax = true; return g }

func (g FloatGenerator[V]) draw(tc TestCase) V {
	ft := tc.ft()
	lo := -1e6
	hi := 1e6
	if g.hasMin {
		lo = float64(g.minVal)
	}
	if g.hasMax {
		hi = float64(g.maxVal)
	}
	if !g.hasMin && !g.hasMax {
		v := fuzztape.Float64()(ft.Tape)
		if !g.allowNaN && math.IsNaN(v) {
			v = 0
		}
		if !g.allowInf && math.IsInf(v, 0) {
			v = 0
		}
		return V(v)
	}
	if lo > hi {
		panic("hegel: Floats Min > Max")
	}
	if lo == hi {
		return V(lo)
	}
	const steps = 1 << 20
	idx := ft.IntN(steps + 1)
	if g.excludeMin && idx == 0 {
		idx = 1
	}
	if g.excludeMax && idx == steps {
		idx = steps - 1
	}
	v := lo + (hi-lo)*(float64(idx)/float64(steps))
	return V(v)
}

// TextGenerator builds a generator for strings.
type TextGenerator struct {
	minSize  int
	maxSize  int
	alphabet []rune
}

// Text returns a [TextGenerator] producing ASCII strings of length [0, 32].
func Text() TextGenerator {
	return TextGenerator{minSize: 0, maxSize: 32}
}

func (g TextGenerator) MinSize(n int) TextGenerator { g.minSize = n; return g }
func (g TextGenerator) MaxSize(n int) TextGenerator { g.maxSize = n; return g }
func (g TextGenerator) Alphabet(chars string) TextGenerator {
	g.alphabet = []rune(chars)
	return g
}

func (g TextGenerator) draw(tc TestCase) string {
	ft := tc.ft()
	maxN := g.maxSize
	if maxN < g.minSize {
		maxN = g.minSize
	}
	n := g.minSize
	if maxN > g.minSize {
		n += ft.IntN(maxN - g.minSize + 1)
	}
	if n == 0 {
		return ""
	}
	out := make([]rune, n)
	if len(g.alphabet) > 0 {
		for i := range out {
			out[i] = g.alphabet[ft.IntN(len(g.alphabet))]
		}
		return string(out)
	}
	for i := range out {
		out[i] = rune(0x20 + ft.IntN(0x7f-0x20))
	}
	return string(out)
}

// Binary returns a generator for byte slices of length [minSize, maxSize].
func Binary(minSize, maxSize int) Generator[[]byte] {
	if minSize < 0 || maxSize < minSize {
		panic("hegel: invalid Binary size bounds")
	}
	return genFunc[[]byte](func(tc TestCase) []byte {
		ft := tc.ft()
		n := minSize
		if maxSize > minSize {
			n += ft.IntN(maxSize - minSize + 1)
		}
		b := make([]byte, n)
		for i := range b {
			b[i] = ft.Byte()
		}
		return b
	})
}

// Just returns a generator that always produces value.
func Just[V any](value V) Generator[V] {
	return genFunc[V](func(TestCase) V { return value })
}

// SampledFrom returns a generator that picks an element from values.
func SampledFrom[V any](values []V) Generator[V] {
	if len(values) == 0 {
		panic("hegel: SampledFrom called with empty slice")
	}
	cp := append([]V(nil), values...)
	return genFunc[V](func(tc TestCase) V {
		return cp[tc.ft().IntN(len(cp))]
	})
}

// ListGenerator builds a generator for slices.
type ListGenerator[V any] struct {
	elem    Generator[V]
	minSize int
	maxSize int
}

// Lists returns a [ListGenerator] producing slices of length [0, 16].
func Lists[V any](elements Generator[V]) ListGenerator[V] {
	return ListGenerator[V]{elem: elements, minSize: 0, maxSize: 16}
}

func (g ListGenerator[V]) MinSize(n int) ListGenerator[V] { g.minSize = n; return g }
func (g ListGenerator[V]) MaxSize(n int) ListGenerator[V] { g.maxSize = n; return g }

func (g ListGenerator[V]) draw(tc TestCase) []V {
	ft := tc.ft()
	maxN := g.maxSize
	if maxN < g.minSize {
		maxN = g.minSize
	}
	n := g.minSize
	if maxN > g.minSize {
		n += ft.IntN(maxN - g.minSize + 1)
	}
	out := make([]V, n)
	for i := range out {
		out[i] = g.elem.draw(tc)
	}
	return out
}

// UniqueListGenerator builds a generator for slices with unique elements.
type UniqueListGenerator[V any, K comparable] struct {
	elem    Generator[V]
	key     func(V) K
	minSize int
	maxSize int
}

// UniqueLists returns a generator for slices of unique comparable values.
func UniqueLists[V comparable](elements Generator[V]) UniqueListGenerator[V, V] {
	return UniqueListGenerator[V, V]{
		elem:    elements,
		key:     func(v V) V { return v },
		minSize: 0,
		maxSize: 16,
	}
}

func (g UniqueListGenerator[V, K]) MinSize(n int) UniqueListGenerator[V, K] { g.minSize = n; return g }
func (g UniqueListGenerator[V, K]) MaxSize(n int) UniqueListGenerator[V, K] { g.maxSize = n; return g }

func (g UniqueListGenerator[V, K]) draw(tc TestCase) []V {
	ft := tc.ft()
	maxN := g.maxSize
	if maxN < g.minSize {
		maxN = g.minSize
	}
	target := g.minSize
	if maxN > g.minSize {
		target += ft.IntN(maxN - g.minSize + 1)
	}
	out := make([]V, 0, target)
	seen := make(map[K]struct{}, target)
	for attempts := 0; len(out) < target && attempts < target*4+8; attempts++ {
		v := g.elem.draw(tc)
		k := g.key(v)
		if _, dup := seen[k]; dup {
			continue
		}
		seen[k] = struct{}{}
		out = append(out, v)
	}
	if len(out) < g.minSize {
		tc.Assume(false)
	}
	return out
}

// MapGenerator builds a generator for maps.
type MapGenerator[K comparable, V any] struct {
	keys    Generator[K]
	vals    Generator[V]
	minSize int
	maxSize int
}

// Maps returns a [MapGenerator] producing maps of size [0, 16].
func Maps[K comparable, V any](keys Generator[K], values Generator[V]) MapGenerator[K, V] {
	return MapGenerator[K, V]{keys: keys, vals: values, minSize: 0, maxSize: 16}
}

func (g MapGenerator[K, V]) MinSize(n int) MapGenerator[K, V] { g.minSize = n; return g }
func (g MapGenerator[K, V]) MaxSize(n int) MapGenerator[K, V] { g.maxSize = n; return g }

func (g MapGenerator[K, V]) draw(tc TestCase) map[K]V {
	ft := tc.ft()
	maxN := g.maxSize
	if maxN < g.minSize {
		maxN = g.minSize
	}
	target := g.minSize
	if maxN > g.minSize {
		target += ft.IntN(maxN - g.minSize + 1)
	}
	out := make(map[K]V, target)
	for attempts := 0; len(out) < target && attempts < target*4+8; attempts++ {
		k := g.keys.draw(tc)
		if _, dup := out[k]; dup {
			continue
		}
		out[k] = g.vals.draw(tc)
	}
	if len(out) < g.minSize {
		tc.Assume(false)
	}
	return out
}

// Map transforms values drawn from g using fn.
func Map[A, B any](g Generator[A], fn func(A) B) Generator[B] {
	return genFunc[B](func(tc TestCase) B { return fn(g.draw(tc)) })
}

// FlatMap draws from g and feeds the value to f to obtain the next generator.
func FlatMap[A, B any](g Generator[A], f func(A) Generator[B]) Generator[B] {
	return genFunc[B](func(tc TestCase) B { return f(g.draw(tc)).draw(tc) })
}

// Filter retries drawing from g up to 3 times until pred returns true, then
// rejects via tc.Assume(false).
func Filter[V any](g Generator[V], pred func(V) bool) Generator[V] {
	return genFunc[V](func(tc TestCase) V {
		for range 3 {
			v := g.draw(tc)
			if pred(v) {
				return v
			}
		}
		tc.Assume(false)
		var zero V
		return zero
	})
}

// OneOf chooses uniformly among generators.
func OneOf[V any](generators ...Generator[V]) Generator[V] {
	if len(generators) == 0 {
		panic("hegel: OneOf called with no generators")
	}
	cp := append([]Generator[V](nil), generators...)
	return genFunc[V](func(tc TestCase) V {
		return cp[tc.ft().IntN(len(cp))].draw(tc)
	})
}

// Optional produces either nil or a pointer to a value drawn from element.
func Optional[V any](element Generator[V]) Generator[*V] {
	return genFunc[*V](func(tc TestCase) *V {
		if !tc.ft().Bool() {
			return nil
		}
		v := element.draw(tc)
		return &v
	})
}

// Pool holds values created during stateful tests for later reuse or
// consumption, matching hegel-go's Pool[T].
type Pool[V any] struct {
	items []V
}

// NewPool creates an empty Pool.
func NewPool[V any](_ TestCase) *Pool[V] {
	return &Pool[V]{}
}

// Add inserts value into the pool.
func (p *Pool[V]) Add(_ TestCase, value V) {
	p.items = append(p.items, value)
}

// Len reports the number of items in the pool.
func (p *Pool[V]) Len() int { return len(p.items) }

// IsEmpty reports whether the pool is empty.
func (p *Pool[V]) IsEmpty() bool { return len(p.items) == 0 }

// ValuesReusable returns a generator that picks an item without removing it.
// Drawing from an empty pool calls tc.Assume(false).
func (p *Pool[V]) ValuesReusable() Generator[V] {
	return genFunc[V](func(tc TestCase) V {
		if len(p.items) == 0 {
			tc.Assume(false)
		}
		return p.items[tc.ft().IntN(len(p.items))]
	})
}

// ValuesConsumed returns a generator that picks and removes an item.
// Drawing from an empty pool calls tc.Assume(false).
func (p *Pool[V]) ValuesConsumed() Generator[V] {
	return genFunc[V](func(tc TestCase) V {
		if len(p.items) == 0 {
			tc.Assume(false)
		}
		i := tc.ft().IntN(len(p.items))
		v := p.items[i]
		p.items = append(p.items[:i], p.items[i+1:]...)
		return v
	})
}
