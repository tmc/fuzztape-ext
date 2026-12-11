package macostest

import (
	"fmt"

	"github.com/tmc/fuzztape"
)

// PressOp returns a [fuzztape.Op] that picks a [Selector] from selectors and
// performs AXPress on app(s).
func PressOp[S any](name string, app func(S) *App, selectors ...Selector) fuzztape.Op[S] {
	copied := append([]Selector(nil), selectors...)
	return fuzztape.Op[S]{
		Name: name,
		Apply: func(t *fuzztape.T, s S) {
			if len(copied) == 0 {
				t.Fatalf("macostest: PressOp %q has no selectors", name)
			}
			sel := fuzztape.Pick(t, copied)
			t.RecordArgs(sel.String())
			if err := app(s).Press(sel); err != nil {
				t.Fatalf("press %s: %v", sel, err)
			}
		},
	}
}

// SetValueOp returns a [fuzztape.Op] that draws a string from g and sets
// AXValue on sel in app(s).
func SetValueOp[S any](name string, app func(S) *App, sel Selector, g fuzztape.Gen[string]) fuzztape.Op[S] {
	return fuzztape.Op[S]{
		Name: name,
		Apply: func(t *fuzztape.T, s S) {
			val := g(t.Tape)
			t.RecordArgs(fmt.Sprintf("%s=%q", sel, val))
			if err := app(s).SetValue(sel, val); err != nil {
				t.Fatalf("set value %s=%q: %v", sel, val, err)
			}
		},
	}
}

// KeyOp returns a [fuzztape.Op] that picks a key name from keys and sends it
// via AX action to the focused element in app(s).
func KeyOp[S any](name string, app func(S) *App, keys ...string) fuzztape.Op[S] {
	copied := append([]string(nil), keys...)
	return fuzztape.Op[S]{
		Name: name,
		Apply: func(t *fuzztape.T, s S) {
			if len(copied) == 0 {
				t.Fatalf("macostest: KeyOp %q has no keys", name)
			}
			k := fuzztape.Pick(t, copied)
			t.RecordArgs(k)
			if err := app(s).Key(k); err != nil {
				t.Fatalf("key %q: %v", k, err)
			}
		},
	}
}
