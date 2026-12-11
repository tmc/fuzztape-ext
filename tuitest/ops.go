package tuitest

import (
	"fmt"
	"strings"

	"github.com/tmc/fuzztape"
)

// Key encodes a symbolic key name ("enter", "esc", "tab", "backspace", "up",
// "down", "left", "right", "space", "ctrl+a".."ctrl+z") into its terminal
// byte sequence. Unknown names are returned as literal UTF-8 bytes.
func Key(name string) []byte {
	switch strings.ToLower(name) {
	case "enter", "return":
		return []byte{'\r'}
	case "esc", "escape":
		return []byte{0x1b}
	case "tab":
		return []byte{'\t'}
	case "backspace", "bs":
		return []byte{0x7f}
	case "space":
		return []byte{' '}
	case "up":
		return []byte("\x1b[A")
	case "down":
		return []byte("\x1b[B")
	case "right":
		return []byte("\x1b[C")
	case "left":
		return []byte("\x1b[D")
	}
	lower := strings.ToLower(name)
	if strings.HasPrefix(lower, "ctrl+") && len(lower) == 6 {
		ch := lower[5]
		if ch >= 'a' && ch <= 'z' {
			return []byte{ch - 'a' + 1}
		}
	}
	return []byte(name)
}

// KeyOp returns a [fuzztape.Op] that picks a key from keys, sends it to
// term(s), and waits until the terminal settles.
func KeyOp[S any](name string, term func(S) *Term, keys ...string) fuzztape.Op[S] {
	copied := append([]string(nil), keys...)
	return fuzztape.Op[S]{
		Name: name,
		Apply: func(t *fuzztape.T, s S) {
			if len(copied) == 0 {
				t.Fatalf("tuitest: KeyOp %q has no keys", name)
			}
			k := fuzztape.Pick(t, copied)
			t.RecordArgs(k)
			if err := term(s).Send(Key(k)); err != nil {
				t.Fatalf("key %q: %v", k, err)
			}
		},
	}
}

// TypeOp returns a [fuzztape.Op] that draws a string from g, sends it to
// term(s), and waits until the terminal settles.
func TypeOp[S any](name string, term func(S) *Term, g fuzztape.Gen[string]) fuzztape.Op[S] {
	return fuzztape.Op[S]{
		Name: name,
		Apply: func(t *fuzztape.T, s S) {
			text := g(t.Tape)
			t.RecordArgs(fmt.Sprintf("%q", text))
			if err := term(s).Type(text); err != nil {
				t.Fatalf("type %q: %v", text, err)
			}
		},
	}
}

// ResizeOp returns a [fuzztape.Op] that picks a (cols, rows) geometry from
// sizes, resizes term(s), and waits until the terminal settles.
func ResizeOp[S any](name string, term func(S) *Term, sizes [][2]int) fuzztape.Op[S] {
	copied := append([][2]int(nil), sizes...)
	return fuzztape.Op[S]{
		Name: name,
		Apply: func(t *fuzztape.T, s S) {
			if len(copied) == 0 {
				t.Fatalf("tuitest: ResizeOp %q has no sizes", name)
			}
			sz := fuzztape.Pick(t, copied)
			t.RecordArgs(fmt.Sprintf("%dx%d", sz[0], sz[1]))
			if err := term(s).Resize(sz[0], sz[1]); err != nil {
				t.Fatalf("resize %dx%d: %v", sz[0], sz[1], err)
			}
		},
	}
}
