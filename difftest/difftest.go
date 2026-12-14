// Package difftest tests a candidate implementation against a reference
// on generated inputs.
//
// A [Case] draws one input, runs the reference and the candidate on it,
// and fails when their observations differ. Each failure says which
// comparison failed, so a mismatch in the candidate is not confused with
// a reference that disagrees with itself, with an independent model, or
// with an error running either side. [KindOf] reads that back from a
// result, and [Fails] turns it into a predicate for
// [fuzztape.Machine.Shrink], so shrinking keeps the kind of failure it
// started from.
//
// Case.Machine returns an ordinary one-op machine: Run searches, shrinks
// and saves failing inputs with their replay tokens as usual.
//
//	c := difftest.Case[string, string]{
//		Name:      "upper",
//		Gen:       fuzztape.StringASCII(8),
//		Describe:  strconv.Quote,
//		Reference: reference,
//		Candidate: candidate,
//		Compare:   difftest.Equal[string],
//	}
//	c.Machine().Run(t, 100)
//
// Running the two sides in isolation, such as in separate processes or
// fresh fixtures, is the caller's job.
package difftest

import (
	"fmt"
	"reflect"
	"strings"

	"github.com/tmc/fuzztape"
)

// A Kind is the comparison a failure came from.
type Kind int

const (
	// Mismatch: the candidate's observation differs from the
	// reference's.
	Mismatch Kind = iota + 1
	// Unstable: two runs of the reference on the same input differ, so
	// the reference is no oracle for that input.
	Unstable
	// ModelMismatch: the reference differs from the independent model.
	ModelMismatch
	// ReferenceError: running the reference returned an error.
	ReferenceError
	// CandidateError: running the candidate returned an error.
	CandidateError
)

// prefixes are the failure message prefixes, one per Kind. They are the
// failure's identity: KindOf matches them, so they must not change.
var prefixes = map[Kind]string{
	Mismatch:       "difftest: candidate differs from reference: ",
	Unstable:       "difftest: reference unstable: ",
	ModelMismatch:  "difftest: reference differs from model: ",
	ReferenceError: "difftest: reference: ",
	CandidateError: "difftest: candidate: ",
}

func (k Kind) String() string {
	switch k {
	case Mismatch:
		return "mismatch"
	case Unstable:
		return "unstable"
	case ModelMismatch:
		return "model mismatch"
	case ReferenceError:
		return "reference error"
	case CandidateError:
		return "candidate error"
	}
	return fmt.Sprintf("Kind(%d)", int(k))
}

// A Case compares a candidate with a reference on inputs of type I,
// observed as values of type O.
type Case[I, O any] struct {
	// Name names the op in records, reports and replay tokens.
	Name string

	// Gen draws one input.
	Gen fuzztape.Gen[I]

	// Describe renders an input for the op's recorded arguments, so a
	// failure report shows the input and a replay can be checked to
	// have drawn the same one. Nil records none.
	Describe func(I) string

	// Reference and Candidate run one side on an input.
	Reference func(I) (O, error)
	Candidate func(I) (O, error)

	// Model, if non-nil, computes the expected observation
	// independently of both sides; the reference must match it. ok is
	// false for inputs the model does not cover.
	Model func(I) (want O, ok bool)

	// Compare returns an error describing how got differs from want,
	// or nil if they agree.
	Compare func(want, got O) error

	// Runs is how many times the reference runs on each input; every
	// run must agree with the first. Zero or one means once, with no
	// stability check.
	Runs int
}

// Machine returns a one-op machine that draws an input and runs the
// comparisons, in this order: each reference run, the stability check,
// the model, then the candidate.
func (c Case[I, O]) Machine() fuzztape.Machine[struct{}] {
	apply := func(t *fuzztape.T, _ struct{}, in I) {
		ref, err := c.Reference(in)
		if err != nil {
			t.Fatalf(prefixes[ReferenceError]+"%v", err)
		}
		for i := 1; i < c.Runs; i++ {
			again, err := c.Reference(in)
			if err != nil {
				t.Fatalf(prefixes[ReferenceError]+"run %d: %v", i+1, err)
			}
			if err := c.Compare(ref, again); err != nil {
				t.Fatalf(prefixes[Unstable]+"run %d: %v", i+1, err)
			}
		}
		if c.Model != nil {
			if want, ok := c.Model(in); ok {
				if err := c.Compare(want, ref); err != nil {
					t.Fatalf(prefixes[ModelMismatch]+"%v", err)
				}
			}
		}
		got, err := c.Candidate(in)
		if err != nil {
			t.Fatalf(prefixes[CandidateError]+"%v", err)
		}
		if err := c.Compare(ref, got); err != nil {
			t.Fatalf(prefixes[Mismatch]+"%v", err)
		}
	}
	op := fuzztape.NewOp(c.Name, c.Gen, apply)
	if c.Describe != nil {
		op = fuzztape.NewRecordedOp(c.Name, c.Gen, c.Describe, apply)
	}
	return fuzztape.Machine[struct{}]{
		Init:   func(*fuzztape.T) struct{} { return struct{}{} },
		Ops:    []fuzztape.Op[struct{}]{op},
		MaxOps: 1,
	}
}

// KindOf returns the kind of r's failure, and false if r passed or
// failed for a reason other than a comparison of a Case.
func KindOf(r fuzztape.Result) (Kind, bool) {
	if r.Failure == nil || r.Failure.Phase != fuzztape.PhaseApply {
		return 0, false
	}
	for k := Mismatch; k <= CandidateError; k++ {
		if strings.HasPrefix(r.Failure.Message, prefixes[k]) {
			return k, true
		}
	}
	return 0, false
}

// Fails returns a predicate reporting whether a result failed with kind
// k, for [fuzztape.Machine.Shrink] and [mutant.Plant].
//
// [mutant.Plant]: https://pkg.go.dev/github.com/tmc/fuzztape-ext/mutant#Plant
func Fails(k Kind) func(fuzztape.Result) bool {
	return func(r fuzztape.Result) bool {
		got, ok := KindOf(r)
		return ok && got == k
	}
}

// Equal is a Compare function for comparable observations.
func Equal[O comparable](want, got O) error {
	if want != got {
		return fmt.Errorf("got %v, want %v", got, want)
	}
	return nil
}

// DeepEqual is a Compare function using [reflect.DeepEqual].
func DeepEqual[O any](want, got O) error {
	if !reflect.DeepEqual(want, got) {
		return fmt.Errorf("got %+v, want %+v", got, want)
	}
	return nil
}
