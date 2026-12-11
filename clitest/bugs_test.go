package clitest

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	rscscripttest "rsc.io/script/scripttest"

	"github.com/tmc/fuzztape"
	"github.com/tmc/fuzztape-exp/clitest/internal/scriptemit"
)

const bugsMain = `package main

import (
	"fmt"
	"os"
)

func main() {
	switch os.Args[1] {
	case "tick":
		fmt.Fprintln(os.Stderr, "took (12ms)")
		fmt.Println("tick done")
	case "token":
		fmt.Println("token=abc123")
	default:
		fmt.Println("hello")
	}
}
`

// oneOp returns a machine whose single op runs f.
func oneOp(b *Binaries, f func(s *Session)) fuzztape.Machine[*Session] {
	return fuzztape.Machine[*Session]{
		Init: func(t *fuzztape.T) *Session { return b.NewSession(t) },
		Ops: []fuzztape.Op[*Session]{{
			Name:  "op",
			Apply: func(t *fuzztape.T, s *Session) { f(s) },
		}},
		Check:  func(t *fuzztape.T, s *Session) {},
		MaxOps: 1,
	}
}

func TestEmitRejectsLateWriteFile(t *testing.T) {
	b := buildFixtureSource(t, bugsMain)
	m := oneOp(b, func(s *Session) {
		s.Run("mycli", "hello")
		s.WriteFile("late.txt", []byte("x\n"))
		s.Run("mycli", "hello")
	})
	_, err := Emit(m, b, []byte{1})
	if !errors.Is(err, scriptemit.ErrUnrepresentable) {
		t.Fatalf("Emit = %v; want ErrUnrepresentable", err)
	}

	// A file written before the first command is fine.
	m = oneOp(b, func(s *Session) {
		s.WriteFile("early.txt", []byte("x\n"))
		s.Run("mycli", "hello")
	})
	if _, err := Emit(m, b, []byte{1}); err != nil {
		t.Fatalf("Emit with early file: %v", err)
	}
}

func TestEmitDropsVolatileTiming(t *testing.T) {
	b := buildFixtureSource(t, bugsMain)
	m := oneOp(b, func(s *Session) {
		s.Run("mycli", "tick")
		s.Run("mycli", "hello")
	})
	text, err := Emit(m, b, []byte{1})
	if err != nil {
		t.Fatal(err)
	}
	got := string(text)
	if strings.Contains(got, "12ms") {
		t.Errorf("script freezes a duration:\n%s", got)
	}
	if !strings.Contains(got, "tick done") || !strings.Contains(got, "hello") {
		t.Errorf("script lost stable stdout:\n%s", got)
	}

	t.Run("Scrub", func(t *testing.T) {
		m := oneOp(b, func(s *Session) { s.Run("mycli", "token") })
		text, err := Emit(m, b, []byte{1})
		if err != nil || !strings.Contains(string(text), "token=abc123") {
			t.Fatalf("without Scrub: %v\n%s", err, text)
		}
		b.Scrub = func(s string) string { return strings.ReplaceAll(s, "abc123", "<token>") }
		defer func() { b.Scrub = nil }()
		text, err = Emit(m, b, []byte{1})
		if err != nil {
			t.Fatal(err)
		}
		if strings.Contains(string(text), "abc123") {
			t.Errorf("Scrub did not suppress the assertion:\n%s", text)
		}
	})
}

func TestHasVolatileOutput(t *testing.T) {
	for _, tt := range []struct {
		in   string
		want bool
	}{
		{"took (12ms)\n", true},
		{"in 1.5s\n", true},
		{"at 2026-01-02T03:04:05Z\n", true},
		{"at 2026-01-02 03:04:05\n", true},
		{"/var/folders/xx/T/a\n", true},
		{"ptr 0xc000123456\n", true},
		{"mycli 1.0\n", false},
		{"3 items\n", false},
	} {
		if got := hasVolatileOutput(tt.in); got != tt.want {
			t.Errorf("hasVolatileOutput(%q) = %v, want %v", tt.in, got, tt.want)
		}
	}
}

func TestStockEngineParallelNoCoverWarning(t *testing.T) {
	b := buildFixtureSource(t, bugsMain)
	t.Setenv("GOCOVERDIR", "")
	dir := t.TempDir()
	script := "mycli hello\nstdout '^hello$'\n! stderr 'GOCOVERDIR'\n! stderr .\n"
	for i := range 6 {
		name := filepath.Join(dir, fmt.Sprintf("p%d.txt", i))
		if err := os.WriteFile(name, []byte(script), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	env := []string{"PATH=" + os.Getenv("PATH")}
	for i := range 6 {
		t.Run(fmt.Sprint(i), func(t *testing.T) {
			t.Parallel()
			rscscripttest.Test(t, context.Background(), b.StockEngine(), env, filepath.Join(dir, fmt.Sprintf("p%d.txt", i)))
		})
	}
}
