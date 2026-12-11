// Package distribution checks that sampled outcomes follow an exact
// probability distribution, and says how precisely the sample could
// tell.
//
// A sampler can be wrong in ways no single draw shows: a token sampler
// that never picks its least likely token, a weighted choice off by
// one, a generator that skews to a boundary twice as often as it
// claims. [Compare] tests observed counts against the exact
// probabilities with Pearson's chi-squared test, and reports for each
// outcome its observed frequency, its probability, and the standard
// error of a frequency over that many draws, so a passing check states
// the size of difference it could have seen. [Check] fails a test when
// the fit is worse than chance allows.
//
// The chi-squared approximation needs enough draws: Compare refuses a
// sample in which any outcome's expected count is below 5, rather than
// return a p-value it cannot stand behind.
package distribution

import (
	"cmp"
	"errors"
	"fmt"
	"math"
	"slices"
	"strings"
	"testing"
)

// An Outcome is one value's row in a [Result].
type Outcome[K comparable] struct {
	Value  K
	Count  int     // draws that produced Value
	Prob   float64 // its exact probability
	Freq   float64 // Count / N
	StdErr float64 // standard error of Freq: sqrt(Prob(1-Prob)/N)
	Z      float64 // (Freq - Prob) / StdErr, or 0 when StdErr is 0
}

// A Result is the outcome of comparing a sample with a distribution.
type Result[K comparable] struct {
	N        int          // total draws
	Outcomes []Outcome[K] // one per value with nonzero probability, most probable first
	ChiSq    float64      // Pearson's statistic
	DF       int          // degrees of freedom: outcomes minus one
	P        float64      // probability of a statistic at least ChiSq by chance
}

// MaxZ returns the outcome whose frequency is furthest from its
// probability, in standard errors.
func (r Result[K]) MaxZ() Outcome[K] {
	var worst Outcome[K]
	for _, o := range r.Outcomes {
		if math.Abs(o.Z) >= math.Abs(worst.Z) {
			worst = o
		}
	}
	return worst
}

// String formats r as a table, one outcome per line, followed by the
// test's summary.
func (r Result[K]) String() string {
	var b strings.Builder
	fmt.Fprintf(&b, "%-12s %8s %9s %9s %9s %7s\n", "value", "count", "freq", "prob", "stderr", "z")
	for _, o := range r.Outcomes {
		fmt.Fprintf(&b, "%-12v %8d %9.5f %9.5f %9.5f %7.2f\n", o.Value, o.Count, o.Freq, o.Prob, o.StdErr, o.Z)
	}
	fmt.Fprintf(&b, "n=%d chi2=%.3f df=%d p=%.4g", r.N, r.ChiSq, r.DF, r.P)
	return b.String()
}

// Compare tests counts, the number of draws that produced each value,
// against want, each value's exact probability. Values absent from
// counts were never drawn.
//
// It returns an error if want's probabilities are negative or do not
// sum to 1, if a value was drawn that want gives probability 0, if
// fewer than two values have nonzero probability, or if any value's
// expected count is below 5.
func Compare[K comparable](counts map[K]int, want map[K]float64) (Result[K], error) {
	var r Result[K]
	sum := 0.0
	for v, p := range want {
		if p < 0 || math.IsNaN(p) {
			return r, fmt.Errorf("distribution: probability of %v is %v", v, p)
		}
		sum += p
	}
	if math.Abs(sum-1) > 1e-9 {
		return r, fmt.Errorf("distribution: probabilities sum to %v, not 1", sum)
	}
	for v, c := range counts {
		if c < 0 {
			return r, fmt.Errorf("distribution: count of %v is %d", v, c)
		}
		if c > 0 && want[v] == 0 {
			return r, fmt.Errorf("distribution: drew %v %d times, but its probability is 0", v, c)
		}
		r.N += c
	}
	for v, p := range want {
		if p == 0 {
			continue
		}
		r.Outcomes = append(r.Outcomes, Outcome[K]{Value: v, Count: counts[v], Prob: p})
	}
	if len(r.Outcomes) < 2 {
		return r, errors.New("distribution: fewer than two outcomes have nonzero probability")
	}
	slices.SortFunc(r.Outcomes, func(a, b Outcome[K]) int {
		if c := cmp.Compare(b.Prob, a.Prob); c != 0 {
			return c
		}
		return cmp.Compare(fmt.Sprint(a.Value), fmt.Sprint(b.Value))
	})
	n := float64(r.N)
	for i := range r.Outcomes {
		o := &r.Outcomes[i]
		if e := n * o.Prob; e < 5 {
			return r, fmt.Errorf("distribution: expected count of %v is %.3g, below 5; draw at least %d samples", o.Value, e, int(math.Ceil(5/o.Prob)))
		}
		o.Freq = float64(o.Count) / n
		o.StdErr = math.Sqrt(o.Prob * (1 - o.Prob) / n)
		if o.StdErr > 0 {
			o.Z = (o.Freq - o.Prob) / o.StdErr
		}
		d := float64(o.Count) - n*o.Prob
		r.ChiSq += d * d / (n * o.Prob)
	}
	r.DF = len(r.Outcomes) - 1
	r.P = chiSquaredSurvival(r.ChiSq, r.DF)
	return r, nil
}

// Check compares counts with want and fails t if the comparison is
// invalid or the fit's p-value is below alpha. It logs the result
// table either way, so a passing test records the standard error it
// achieved.
//
// A correct sampler still fails with probability alpha, so pick alpha
// small enough for the number of checks a suite runs, and a fixed
// random seed so that a failure reproduces.
func Check[K comparable](t testing.TB, counts map[K]int, want map[K]float64, alpha float64) Result[K] {
	t.Helper()
	r, err := Compare(counts, want)
	if err != nil {
		t.Fatal(err)
	}
	t.Logf("distribution:\n%v", r)
	if r.P < alpha {
		w := r.MaxZ()
		t.Errorf("distribution: sample does not fit (p=%.3g < %g); worst outcome %v: freq %.5f, prob %.5f, %.1f standard errors off", r.P, alpha, w.Value, w.Freq, w.Prob, w.Z)
	}
	return r
}

// chiSquaredSurvival returns P(X >= x) for X chi-squared with df
// degrees of freedom: the regularized upper incomplete gamma function
// Q(df/2, x/2).
func chiSquaredSurvival(x float64, df int) float64 {
	if x <= 0 {
		return 1
	}
	return gammaQ(float64(df)/2, x/2)
}

// gammaQ returns the regularized upper incomplete gamma function
// Q(a, x), by its series below a+1 and its continued fraction above,
// as in Numerical Recipes §6.2.
func gammaQ(a, x float64) float64 {
	lg, _ := math.Lgamma(a)
	front := math.Exp(-x + a*math.Log(x) - lg)
	if x < a+1 {
		sum, term := 1/a, 1/a
		for n := 1; n < 1000; n++ {
			term *= x / (a + float64(n))
			sum += term
			if math.Abs(term) < math.Abs(sum)*1e-15 {
				break
			}
		}
		return max(0, 1-sum*front)
	}
	// Lentz's method for the continued fraction.
	const tiny = 1e-300
	b := x + 1 - a
	c := 1 / tiny
	d := 1 / b
	h := d
	for i := 1; i < 1000; i++ {
		an := -float64(i) * (float64(i) - a)
		b += 2
		d = an*d + b
		if math.Abs(d) < tiny {
			d = tiny
		}
		c = b + an/c
		if math.Abs(c) < tiny {
			c = tiny
		}
		d = 1 / d
		del := d * c
		h *= del
		if math.Abs(del-1) < 1e-15 {
			break
		}
	}
	return front * h
}
