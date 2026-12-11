package temporal

import (
	"slices"
	"strings"
	"testing"
	"time"
)

// A state is the set of letters that hold in it: "ab" means a and b.
func has(letter string) Formula[string] {
	return Now(letter, func(s string) bool { return strings.Contains(s, letter) })
}

var (
	a = has("a")
	b = has("b")
)

func TestMonitor(t *testing.T) {
	tests := []struct {
		name    string
		f       Formula[string]
		trace   []string
		fail    int // index of the state that violates f, or -1
		pending []string
	}{
		{"always/holds", Always(a), []string{"a", "ab", "a"}, -1, nil},
		{"always/fails", Always(a), []string{"a", "b", "a"}, 1, nil},

		{"eventually/holds", Eventually(a), []string{"", "", "a"}, -1, nil},
		{"eventually/unbounded-never-fails", Eventually(a), []string{"", "", "", ""}, -1, []string{"eventually(a)"}},

		{"within/holds-at-bound", Eventually(a).Within(2), []string{"", "", "a"}, -1, nil},
		{"within/fails-at-bound", Eventually(a).Within(2), []string{"", "", "", "a"}, 2, nil},
		{"within/pending-when-trace-ends-first", Eventually(a).Within(2), []string{"", ""}, -1, []string{"eventually(a) by state 2"}},
		{"within/zero-is-now", Eventually(a).Within(0), []string{"", "a"}, 0, nil},
		{"within/negative-is-zero", Eventually(a).Within(-3), []string{"", "a"}, 0, nil},

		{"next/holds", Next(a), []string{"", "a"}, -1, nil},
		{"next/fails", Next(a), []string{"a", ""}, 1, nil},
		{"next/pending-at-end", Next(a), []string{""}, -1, []string{"a"}},

		{"implies/vacuous", Implies(a, b), []string{""}, -1, nil},
		{"implies/fails", Implies(a, b), []string{"a"}, 0, nil},
		{"implies/next", Always(Implies(a, Next(b))), []string{"a", "b", "", "a", ""}, 4, nil},

		// Response property: whenever a holds, b must follow within two states.
		{"response/holds", Always(Implies(a, Eventually(b).Within(2))), []string{"", "a", "a", "b", "a", "b"}, -1, nil},
		{"response/fails", Always(Implies(a, Eventually(b).Within(2))), []string{"", "a", "a", "a", "b"}, 3, nil},
		{"response/pending-at-end", Always(Implies(a, Eventually(b).Within(2))), []string{"", "a", "a"}, -1, []string{"eventually(b) by state 3", "eventually(b) by state 4"}},
		{"response/unbounded-never-fails", Always(Implies(a, Eventually(b))), []string{"a", "a", "a", "a"}, -1, []string{"eventually(b)"}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			m := NewMonitor(tt.f)
			fail := -1
			for i, s := range tt.trace {
				if err := m.Observe(s); err != nil {
					fail = i
					t.Logf("state %d: %v", i, err)
					break
				}
			}
			if fail != tt.fail {
				t.Errorf("violation at state %d, want %d", fail, tt.fail)
			}
			if got := m.Pending(); !slices.Equal(got, tt.pending) {
				t.Errorf("Pending() = %q, want %q", got, tt.pending)
			}
		})
	}
}

func TestWithinTime(t *testing.T) {
	t0 := time.Date(2026, 12, 8, 0, 0, 0, 0, time.UTC)
	f := Always(Implies(a, Eventually(b).WithinTime(time.Second)))
	tests := []struct {
		name  string
		at    []time.Duration
		trace []string
		fail  int
	}{
		{"holds-inside", []time.Duration{0, 500 * time.Millisecond, time.Second}, []string{"a", "", "b"}, -1},
		{"fails-after", []time.Duration{0, 500 * time.Millisecond, 1500 * time.Millisecond}, []string{"a", "", "b"}, 2},
		{"pending-no-late-state", []time.Duration{0, 500 * time.Millisecond}, []string{"a", ""}, -1},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			m := NewMonitor(f)
			fail := -1
			for i, s := range tt.trace {
				if err := m.ObserveAt(t0.Add(tt.at[i]), s); err != nil {
					fail = i
					t.Logf("state %d: %v", i, err)
					break
				}
			}
			if fail != tt.fail {
				t.Errorf("violation at state %d, want %d", fail, tt.fail)
			}
		})
	}
}

func TestViolationSticks(t *testing.T) {
	m := NewMonitor(Always(a))
	err := m.Observe("")
	if err == nil {
		t.Fatal("no violation")
	}
	if err2 := m.Observe("a"); err2 != err {
		t.Fatalf("second Observe = %v, want %v", err2, err)
	}
}

func TestViolationMessage(t *testing.T) {
	m := NewMonitor(Always(Implies(a, Eventually(b).Within(1))))
	var err error
	for _, s := range []string{"", "a", ""} {
		err = m.Observe(s)
	}
	want := "temporal: violated at state 2: eventually(b) within 1 steps, started at state 1: did not hold by state 2"
	if err == nil || err.Error() != want {
		t.Fatalf("err = %v, want %s", err, want)
	}
}
