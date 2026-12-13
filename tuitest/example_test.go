package tuitest_test

import (
	"context"
	"fmt"
	"strings"

	"github.com/tmc/fuzztape"
	"github.com/tmc/fuzztape-ext/tuitest"
)

func Example() {
	tm, err := tuitest.Start(context.Background(), tuitest.Config{Cols: 40, Rows: 10}, "/bin/sh", "-c", "printf 'hello tui\\r\\n'")
	if err != nil {
		panic(err)
	}
	defer tm.Close()
	fmt.Println(tm.Screen())
	// Output:
	// hello tui
}

func ExampleStart() {
	cfg := tuitest.Config{Cols: 40, Rows: 10}
	tm, err := tuitest.Start(context.Background(), cfg, "/bin/sh", "-c", "printf 'ready\\r\\n'")
	if err != nil {
		panic(err)
	}
	defer tm.Close()
	fmt.Println(tm.String())
	// Output:
	// ready
}

func ExampleKey() {
	fmt.Printf("%q %q %q\n", tuitest.Key("up"), tuitest.Key("enter"), tuitest.Key("ctrl+c"))
	// Output:
	// "\x1b[A" "\r" "\x03"
}

func ExampleTerm_Send() {
	ctx := context.Background()
	tm, err := tuitest.Start(ctx, tuitest.Config{Cols: 40, Rows: 10}, "/bin/sh", "-c", "printf 'ready\\r\\n'; read line; printf 'got:%s\\r\\n' \"$line\"")
	if err != nil {
		panic(err)
	}
	defer tm.Close()
	if err := tm.Send([]byte("hi\r")); err != nil {
		panic(err)
	}
	_ = tm.WaitQuiet(ctx)
	_ = tm.Quit(ctx, nil)
	done, _ := tm.Exited()
	fmt.Println(done, strings.Contains(tm.Screen(), "got:hi"))
	// Output:
	// true true
}

func ExampleTerm_Type() {
	ctx := context.Background()
	tm, err := tuitest.Start(ctx, tuitest.Config{Cols: 40, Rows: 10}, "/bin/sh", "-c", "printf 'ready\\r\\n'; read line; printf 'echo:%s\\r\\n' \"$line\"")
	if err != nil {
		panic(err)
	}
	defer tm.Close()
	if err := tm.Type("abc\r"); err != nil {
		panic(err)
	}
	fmt.Println(strings.Contains(tm.Screen(), "echo:abc"))
	// Output:
	// true
}

func ExampleTerm_Resize() {
	ctx := context.Background()
	tm, err := tuitest.Start(ctx, tuitest.Config{Cols: 40, Rows: 10}, "/bin/sh", "-c", "printf 'ready\\r\\n'; read line; stty size")
	if err != nil {
		panic(err)
	}
	defer tm.Close()
	if err := tm.Resize(60, 15); err != nil {
		panic(err)
	}
	if err := tm.Type("\r"); err != nil {
		panic(err)
	}
	_ = tm.Quit(ctx, nil)
	fmt.Println(strings.Contains(tm.Screen(), "15 60"))
	// Output:
	// true
}

func ExampleKeyOp() {
	op := tuitest.KeyOp("nav", func(s *tuitest.Term) *tuitest.Term { return s }, "up", "down")
	fmt.Println(op.Name)
	// Output:
	// nav
}

func ExampleTypeOp() {
	op := tuitest.TypeOp("input", func(s *tuitest.Term) *tuitest.Term { return s }, fuzztape.Const("hi"))
	fmt.Println(op.Name)
	// Output:
	// input
}

func ExampleResizeOp() {
	op := tuitest.ResizeOp("resize", func(s *tuitest.Term) *tuitest.Term { return s }, [][2]int{{80, 24}, {40, 12}})
	fmt.Println(op.Name)
	// Output:
	// resize
}
