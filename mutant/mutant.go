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
// [Score] evaluates the machine as written and each planted bug over
// the same pseudo-random inputs, returning a [Report] with kill rate,
// surviving plant names, and the shortest failing prefix tape for each
// kill. [Require] is the test helper built on Score.
package mutant

import (
	"fmt"
	"math/rand/v2"
	"testing"
	"testing/synctest"

	"github.com/tmc/fuzztape"
)

// A Plant is a machine with a planted bug.
type Plant[S any] struct {
	// Name says what the bug is, such as "evict drops the dirty bit".
	Name string

	// Machine is the machine under test with the bug in its system,
	// typically the same machine with a different Init.
	Machine fuzztape.Machine[S]

	// Fails reports whether a result is the failure the bug should
	// cause, such as a check naming the column the bug blanks. If Fails
	// is nil, any failure kills the plant. If it is set, a different
	// failure does not count as a kill, and the kill's tape is shrunk
	// with [fuzztape.Machine.Shrink] keeping Fails true, so shrinking
	// cannot trade the intended failure for an unrelated one.
	Fails func(fuzztape.Result) bool
}

// A Kill describes how one plant fared.
type Kill struct {
	// Name is the plant's name.
	Name string

	// Killed reports whether some input failed the plant.
	Killed bool

	// Tried is the number of inputs run before the first failure, or
	// the number run in all if the plant survived.
	Tried int

	// Tape is the shortest failing prefix of the failing input found,
	// or, for a plant with Fails set, that input shrunk keeping Fails
	// true; nil if the plant survived.
	Tape []byte

	// Failure is the failure Tape causes, nil if the plant survived.
	Failure *fuzztape.Failure
}

// A Report is the result of [Score].
type Report struct {
	// Inputs is the number of inputs per machine and Seed the seed
	// they were drawn from.
	Inputs int
	Seed   uint64

	// Base is the failure of the machine as written, nil if it
	// passed. If Base is non-nil, Plants is empty: the property fails
	// without a planted bug, so its kill rate says nothing.
	Base *fuzztape.Failure

	// BaseTape is the input that caused Base.
	BaseTape []byte

	// Plants has one entry per plant, in the order given to Score.
	Plants []Kill
}

// KillRate returns the fraction of plants killed, in [0, 1]. It is 0
// for a report with no plants or with a failing Base.
func (r Report) KillRate() float64 {
	if len(r.Plants) == 0 {
		return 0
	}
	n := 0
	for _, k := range r.Plants {
		if k.Killed {
			n++
		}
	}
	return float64(n) / float64(len(r.Plants))
}

// Survivors returns the names of the plants no input killed, in order.
func (r Report) Survivors() []string {
	var names []string
	for _, k := range r.Plants {
		if !k.Killed {
			names = append(names, k.Name)
		}
	}
	return names
}

// Score runs m on n pseudo-random inputs drawn from seed, then does the
// same for each plant, and reports which plants some input failed.
// Each killed plant carries the shortest failing prefix tape.
//
// Like Exec, Score fails at PhaseInit if m sets Bubble outside a bubble;
// [Require] runs such a machine in a bubble when given a *testing.T.
func Score[S any](m fuzztape.Machine[S], n int, seed uint64, plants ...Plant[S]) Report {
	return score(nil, m, n, seed, plants, true)
}

func score[S any](t *testing.T, m fuzztape.Machine[S], n int, seed uint64, plants []Plant[S], shrinkPrefix bool) Report {
	rep := Report{Inputs: n, Seed: seed}
	if _, data, r, ok := catch(t, m, n, seed, nil); ok {
		rep.Base, rep.BaseTape = r.Failure, data
		return rep
	}
	for _, p := range plants {
		k := Kill{Name: p.Name}
		tried, data, r, ok := catch(t, p.Machine, n, seed, p.Fails)
		k.Tried = tried
		if ok {
			k.Killed = true
			if shrinkPrefix && p.Fails != nil {
				k.Tape = p.Machine.Shrink(data, p.Fails)
				k.Failure = p.Machine.Exec(k.Tape).Failure
			} else if shrinkPrefix {
				k.Tape, k.Failure = shortest(t, p.Machine, data, r)
			} else {
				k.Tape, k.Failure = data, r.Failure
			}
		}
		rep.Plants = append(rep.Plants, k)
	}
	return rep
}

// shortest returns the shortest prefix of data that fails m, with its
// failure. r is data's failing result, used if no prefix fails.
func shortest[S any](t *testing.T, m fuzztape.Machine[S], data []byte, r fuzztape.Result) ([]byte, *fuzztape.Failure) {
	for i := range data {
		if pr := execOne(t, m, data[:i]); pr.Failure != nil {
			return append([]byte(nil), data[:i]...), pr.Failure
		}
	}
	return data, r.Failure
}

// Catch runs m on up to n pseudo-random inputs drawn from seed, through
// [fuzztape.Machine.Exec], and returns the first input that fails and
// its result. It reports false if none fails. Inputs are drawn as
// [fuzztape.Machine.Run] draws them: 16 to 511 random bytes.
//
// Like Exec, Catch fails at PhaseInit if m sets Bubble outside a bubble; [Require] runs such a
// machine in a bubble when given a *testing.T.
func Catch[S any](m fuzztape.Machine[S], n int, seed uint64) (input []byte, r fuzztape.Result, ok bool) {
	_, input, r, ok = catch(nil, m, n, seed, nil)
	return input, r, ok
}

// catch is Catch, also returning how many inputs it ran. With a non-nil
// t it runs each input through Exec, in a bubble if m sets Bubble. A
// non-nil fails narrows which failures count.
func catch[S any](t *testing.T, m fuzztape.Machine[S], n int, seed uint64, fails func(fuzztape.Result) bool) (tried int, input []byte, r fuzztape.Result, ok bool) {
	for data := range inputs(n, seed) {
		tried++
		if r := execOne(t, m, data); r.Failure != nil && (fails == nil || fails(r)) {
			return tried, data, r, true
		}
	}
	return tried, nil, fuzztape.Result{}, false
}

func execOne[S any](t *testing.T, m fuzztape.Machine[S], data []byte) (r fuzztape.Result) {
	if t == nil || !m.Bubble {
		return m.Exec(data)
	}
	// A panic on bubble exit belongs to cleanup. Keep the first failure.
	defer func() {
		if p := recover(); p != nil && r.Failure == nil {
			r.Failure = &fuzztape.Failure{Phase: fuzztape.PhaseCleanup, Op: len(r.Records) - 1, Message: fmt.Sprint(p)}
		}
	}()
	synctest.Test(t, func(*testing.T) { r = m.Exec(data) })
	return r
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
// through [fuzztape.Machine.Exec], so a machine that sets Bubble runs
// in a bubble; otherwise it runs inputs through Exec, which fails
// outside a bubble for such a machine.
func Require[S any](t testing.TB, m fuzztape.Machine[S], n int, seed uint64, plants ...Plant[S]) {
	t.Helper()
	tt, _ := t.(*testing.T)
	rep := score(tt, m, n, seed, plants, false)
	if f := rep.Base; f != nil {
		t.Fatalf("mutant: the machine as written fails (%s, op %d: %s) on input %x; a property that fails without a planted bug catches every bug", f.Phase, f.Op, f.Message, rep.BaseTape)
	}
	for _, k := range rep.Plants {
		if !k.Killed {
			t.Errorf("mutant: planted bug %q survived %d inputs; the property cannot see it", k.Name, n)
			continue
		}
		t.Logf("mutant: %q caught after %d inputs: %s", k.Name, k.Tried, k.Failure.Message)
	}
}
