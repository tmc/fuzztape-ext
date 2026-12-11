// Package mutant checks that a fuzztape machine's property can fail.
//
// A property that passes may be passing because the system is correct
// or because the property cannot see what is wrong with it: an
// invariant too weak to be violated, a model compared on the wrong
// field, an op that never reaches the code it was written for. Every
// green run looks the same. The way to tell them apart is to plant a
// small bug of the kind the property exists to catch and require that
// it is caught.
//
// [Require] runs the machine as written and a copy with each planted
// bug over the same pseudo-random inputs. It fails the test if the
// machine as written fails on any of them, since a property that fails
// everything catches every bug, and for each planted bug that survives
// them all.
package mutant

import (
	"math/rand/v2"
	"testing"

	"github.com/tmc/fuzztape"
)

// A Plant is a machine with a planted bug.
type Plant[S any] struct {
	// Name says what the bug is, such as "evict drops the dirty bit".
	Name string

	// Machine is the machine under test with the bug in its system,
	// typically the same machine with a different Init.
	Machine fuzztape.Machine[S]
}

// Catch runs m on up to n pseudo-random inputs drawn from seed, through
// [fuzztape.Machine.Exec], and returns the first input that fails and
// its result. It reports false if none fails. Inputs are drawn as
// [fuzztape.Machine.Run] draws them: 16 to 511 random bytes.
//
// Like Exec, Catch fails at PhaseInit if m sets Bubble outside a bubble; [Require] runs such a
// machine in a bubble when given a *testing.T.
func Catch[S any](m fuzztape.Machine[S], n int, seed uint64) (input []byte, r fuzztape.Result, ok bool) {
	_, input, r, ok = catch(nil, m, n, seed)
	return input, r, ok
}

// catch is Catch, also returning how many inputs it ran. With a non-nil
// t it runs each input through ExecTest, in a bubble if m sets Bubble.
func catch[S any](t *testing.T, m fuzztape.Machine[S], n int, seed uint64) (tried int, input []byte, r fuzztape.Result, ok bool) {
	exec := m.Exec
	if t != nil {
		exec = func(data []byte) fuzztape.Result { return m.ExecTest(t, data) }
	}
	for data := range inputs(n, seed) {
		tried++
		if r := exec(data); r.Failure != nil {
			return tried, data, r, true
		}
	}
	return tried, nil, fuzztape.Result{}, false
}

// inputs yields n pseudo-random inputs from seed.
func inputs(n int, seed uint64) func(func([]byte) bool) {
	return func(yield func([]byte) bool) {
		rng := rand.New(rand.NewPCG(seed, 0))
		for range n {
			data := make([]byte, 16+rng.IntN(496))
			for i := range data {
				data[i] = byte(rng.Uint32())
			}
			if !yield(data) {
				return
			}
		}
	}
}

// Require fails t unless m passes n pseudo-random inputs drawn from
// seed and every plant fails one of the same inputs. It logs, for each
// plant caught, how many inputs it took, which is the property's power
// against that bug at this budget.
//
// Require does not shrink. When t is a *testing.T it runs each input
// through [fuzztape.Machine.ExecTest], so a machine that sets Bubble runs
// in a bubble; otherwise it runs inputs through Exec, which fails
// outside a bubble for such a machine.
func Require[S any](t testing.TB, m fuzztape.Machine[S], n int, seed uint64, plants ...Plant[S]) {
	t.Helper()
	tt, _ := t.(*testing.T)
	if _, data, r, ok := catch(tt, m, n, seed); ok {
		t.Fatalf("mutant: the machine as written fails (%s, op %d: %s) on input %x; a property that fails without a planted bug catches every bug", r.Failure.Phase, r.Failure.Op, r.Failure.Message, data)
	}
	for _, p := range plants {
		tried, _, r, ok := catch(tt, p.Machine, n, seed)
		if !ok {
			t.Errorf("mutant: planted bug %q survived %d inputs; the property cannot see it", p.Name, n)
			continue
		}
		t.Logf("mutant: %q caught after %d inputs: %s", p.Name, tried, r.Failure.Message)
	}
}
