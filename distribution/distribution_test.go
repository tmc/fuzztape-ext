package distribution

import (
	"math"
	"math/rand/v2"
	"runtime"
	"strings"
	"testing"
)

func TestChiSquaredSurvival(t *testing.T) {
	// Critical values from standard chi-squared tables.
	for _, tt := range []struct {
		x    float64
		df   int
		want float64
	}{
		{3.841459, 1, 0.05},
		{0.454936, 1, 0.5},
		{6.634897, 1, 0.01},
		{9.487729, 4, 0.05},
		{18.307038, 10, 0.05},
		{124.342113, 100, 0.05},
		{0, 3, 1},
	} {
		if got := chiSquaredSurvival(tt.x, tt.df); math.Abs(got-tt.want) > 1e-6 {
			t.Errorf("chiSquaredSurvival(%v, %d) = %v, want %v", tt.x, tt.df, got, tt.want)
		}
	}
}

func TestCompareRejects(t *testing.T) {
	for _, tt := range []struct {
		name   string
		counts map[string]int
		want   map[string]float64
		err    string
	}{
		{"sum", map[string]int{"a": 50, "b": 50}, map[string]float64{"a": 0.5, "b": 0.4}, "sum to"},
		{"negative", map[string]int{"a": 50}, map[string]float64{"a": 1.5, "b": -0.5}, "probability of b"},
		{"impossible", map[string]int{"a": 50, "b": 50, "c": 1}, map[string]float64{"a": 0.5, "b": 0.5}, "probability is 0"},
		{"single", map[string]int{"a": 50}, map[string]float64{"a": 1}, "fewer than two"},
		{"small", map[string]int{"a": 9, "b": 1}, map[string]float64{"a": 0.9, "b": 0.1}, "below 5; draw at least 50"},
		{"negativeCount", map[string]int{"a": 50, "b": -1}, map[string]float64{"a": 0.5, "b": 0.5}, "count of b"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			_, err := Compare(tt.counts, tt.want)
			if err == nil || !strings.Contains(err.Error(), tt.err) {
				t.Fatalf("Compare = %v, want error containing %q", err, tt.err)
			}
		})
	}
}

func roll(n int, seed uint64, faces []float64) map[int]int {
	r := rand.New(rand.NewPCG(seed, 0))
	counts := map[int]int{}
	for range n {
		u, face := r.Float64(), 0
		for u >= faces[face] && face < len(faces)-1 {
			u -= faces[face]
			face++
		}
		counts[face]++
	}
	return counts
}

// TestPower checks the check: a fair die passes and a die whose six
// comes up 1/5 of the time instead of 1/6 fails, at sample sizes where
// the standard error is small enough to tell.
func TestPower(t *testing.T) {
	fair := []float64{1. / 6, 1. / 6, 1. / 6, 1. / 6, 1. / 6, 1. / 6}
	loaded := []float64{0.16, 0.16, 0.16, 0.16, 0.16, 0.2}
	want := map[int]float64{}
	for i, p := range fair {
		want[i] = p
	}
	for seed := range uint64(5) {
		r, err := Compare(roll(60000, seed, fair), want)
		if err != nil {
			t.Fatal(err)
		}
		if r.P < 1e-3 {
			t.Errorf("seed %d: fair die rejected:\n%v", seed, r)
		}
		r, err = Compare(roll(60000, seed, loaded), want)
		if err != nil {
			t.Fatal(err)
		}
		if r.P >= 1e-3 || r.MaxZ().Value != 5 {
			t.Errorf("seed %d: loaded die not caught:\n%v", seed, r)
		}
	}
}

func TestResultString(t *testing.T) {
	r, err := Compare(map[string]int{"heads": 52, "tails": 48}, map[string]float64{"heads": 0.5, "tails": 0.5})
	if err != nil {
		t.Fatal(err)
	}
	s := r.String()
	for _, want := range []string{"heads", "0.05000", "n=100 chi2=0.160 df=1"} {
		if !strings.Contains(s, want) {
			t.Errorf("String lacks %q:\n%s", want, s)
		}
	}
}

type fakeTB struct {
	testing.TB
	failed, fatal bool
}

func (f *fakeTB) Helper()               {}
func (f *fakeTB) Logf(string, ...any)   {}
func (f *fakeTB) Errorf(string, ...any) { f.failed = true }
func (f *fakeTB) Fatal(...any)          { f.failed, f.fatal = true, true; runtime.Goexit() }
func (f *fakeTB) Fatalf(string, ...any) { f.Fatal() }

func TestCheck(t *testing.T) {
	want := map[string]float64{"a": 0.5, "b": 0.5}
	for _, tt := range []struct {
		name          string
		counts        map[string]int
		failed, fatal bool
	}{
		{"fits", map[string]int{"a": 510, "b": 490}, false, false},
		{"misfit", map[string]int{"a": 600, "b": 400}, true, false},
		{"invalid", map[string]int{"a": 1, "b": 1}, true, true},
	} {
		t.Run(tt.name, func(t *testing.T) {
			f := new(fakeTB)
			done := make(chan struct{})
			go func() {
				defer close(done)
				Check(f, tt.counts, want, 1e-3)
			}()
			<-done
			if f.failed != tt.failed || f.fatal != tt.fatal {
				t.Errorf("failed, fatal = %v, %v; want %v, %v", f.failed, f.fatal, tt.failed, tt.fatal)
			}
		})
	}
}
