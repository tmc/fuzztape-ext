package difftest

import (
	"errors"
	"strconv"
	"strings"
	"testing"

	"github.com/tmc/fuzztape"
	"github.com/tmc/fuzztape-ext/mutant"
)

// upper returns a Case comparing strings.ToUpper with candidate.
func upper(candidate func(string) (string, error)) Case[string, string] {
	return Case[string, string]{
		Name:      "upper",
		Gen:       fuzztape.StringASCII(16),
		Describe:  strconv.Quote,
		Reference: func(s string) (string, error) { return strings.ToUpper(s), nil },
		Candidate: candidate,
		Compare:   Equal[string],
	}
}

func correct(s string) (string, error) { return strings.ToUpper(s), nil }

// dropsZ is a candidate that loses every 'z'.
func dropsZ(s string) (string, error) {
	return strings.ToUpper(strings.ReplaceAll(s, "z", "")), nil
}

// failing runs c's machine on pseudo-random inputs until one fails and
// returns its result.
func failing(t *testing.T, m fuzztape.Machine[struct{}]) ([]byte, fuzztape.Result) {
	t.Helper()
	data, r, ok := mutant.Catch(m, 5000, 1)
	if !ok {
		t.Fatal("no input failed")
	}
	return data, r
}

func TestKinds(t *testing.T) {
	calls := 0
	tests := []struct {
		name string
		c    Case[string, string]
		want Kind
	}{
		{"mismatch", upper(dropsZ), Mismatch},
		{"candidate error", upper(func(string) (string, error) { return "", errors.New("exec failed") }), CandidateError},
		{"reference error", func() Case[string, string] {
			c := upper(correct)
			c.Reference = func(string) (string, error) { return "", errors.New("fixture") }
			return c
		}(), ReferenceError},
		{"unstable", func() Case[string, string] {
			c := upper(correct)
			c.Runs = 2
			c.Reference = func(s string) (string, error) { calls++; return strconv.Itoa(calls), nil }
			return c
		}(), Unstable},
		{"model mismatch", func() Case[string, string] {
			c := upper(correct)
			c.Model = func(s string) (string, bool) { return strings.ToLower(s), true }
			return c
		}(), ModelMismatch},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			_, r := failing(t, tt.c.Machine())
			if k, ok := KindOf(r); !ok || k != tt.want {
				t.Fatalf("KindOf = %v, %v; want %v (message %q)", k, ok, tt.want, r.Failure.Message)
			}
		})
	}
}

func TestAgreeingSidesPass(t *testing.T) {
	c := upper(correct)
	c.Runs = 3
	c.Model = func(s string) (string, bool) { return strings.ToUpper(s), true }
	if _, r, ok := mutant.Catch(c.Machine(), 2000, 1); ok {
		t.Fatalf("agreeing sides failed: %s", r.Failure.Message)
	}
}

func TestKindOfOtherFailures(t *testing.T) {
	for _, r := range []fuzztape.Result{
		{},
		{Failure: &fuzztape.Failure{Phase: fuzztape.PhaseApply, Message: "index out of range"}},
		{Failure: &fuzztape.Failure{Phase: fuzztape.PhaseCheck, Message: prefixes[Mismatch] + "x"}},
	} {
		if k, ok := KindOf(r); ok {
			t.Errorf("KindOf(%+v) = %v, want no kind", r.Failure, k)
		}
	}
}

// TestShrinkKeepsKind shrinks a mismatch with Fails and checks the
// witness against the correct candidate as control, which also compares
// the recorded input the two runs drew.
func TestShrinkKeepsKind(t *testing.T) {
	bad, good := upper(dropsZ).Machine(), upper(correct).Machine()
	data, _ := failing(t, bad)
	w, err := mutant.Confirm("TestShrinkKeepsKind", good, bad, data, Fails(Mismatch), 3)
	if err != nil {
		t.Fatal(err)
	}
	if got := w.Plant.Records[0].Args; got != strconv.Quote("z") {
		t.Errorf("shrunk input = %s, want %q", got, "z")
	}
}
