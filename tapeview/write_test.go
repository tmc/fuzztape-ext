package tapeview_test

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"testing"

	ft "github.com/tmc/fuzztape"
	"github.com/tmc/fuzztape-exp/tapeview"
)

func Example() {
	r := ft.Result{Splits: []int{0, 1}, Records: []ft.Record{{Name: "tick"}}}
	if err := tapeview.Write(os.Stdout, "TestTimer", []byte{0}, r); err != nil {
		fmt.Println(err)
	}
	// Output:
	// {"v":1,"kind":"execution","test":"TestTimer","hex":"00","splits":[0,1],"ops":[{"name":"tick","outcome":"applied"}]}
}

func ExampleWrite() {
	m := ft.Machine[int]{
		Init: func(*ft.T) int { return 0 },
		Ops: []ft.Op[int]{{Name: "read", Apply: func(t *ft.T, _ int) {
			t.RecordArgs(fmt.Sprint(t.Byte()))
		}}},
	}
	input := []byte{0, 42}
	if err := tapeview.Write(os.Stdout, "TestRead", input, m.Exec(input)); err != nil {
		fmt.Println(err)
	}
	// Output:
	// {"v":1,"kind":"execution","test":"TestRead","hex":"002a","splits":[0,2],"ops":[{"name":"read","args":"42","outcome":"applied"}]}
}

func TestOffsets(t *testing.T) {
	m := ft.Machine[int]{
		Init: func(t *ft.T) int { return int(t.Byte()) },
		Ops: []ft.Op[int]{{Name: "read", Apply: func(t *ft.T, _ int) {
			t.RecordArgs(fmt.Sprint(t.Byte()))
		}}},
	}
	for _, tt := range []struct {
		name  string
		input []byte
		want  string
	}{
		{"empty", nil, "[]"},
		{"init", []byte{7}, "[1]"},
		{"zero fill", []byte{7, 0}, "[1]"},
		{"two ops", []byte{7, 0, 9, 0, 8}, "[1,3,5]"},
		{"long selector", []byte{0, 5, 0, 0, 0, 0, 0, 0, 0, 0, 1}, "[1,11]"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			var b bytes.Buffer
			if err := tapeview.Write(&b, "Read", tt.input, m.Exec(tt.input)); err != nil {
				t.Fatal(err)
			}
			var got struct{ Splits json.RawMessage }
			if err := json.Unmarshal(b.Bytes(), &got); err != nil {
				t.Fatal(err)
			}
			if string(got.Splits) != tt.want {
				t.Errorf("splits = %s, want %s", got.Splits, tt.want)
			}
		})
	}
}

func TestWriteErrors(t *testing.T) {
	r := ft.Result{Records: []ft.Record{{Name: "tick"}}}
	for _, offsets := range [][]int{nil, {-1}, {1}, {0, 0}, {0, 2}, {0, 1, 2}} {
		r.Splits = offsets
		if err := tapeview.Write(io.Discard, "tick", []byte{0}, r); err == nil {
			t.Errorf("accepted offsets %v", offsets)
		}
	}
	r.Splits = []int{0, 1}
	if err := tapeview.Write(shortWriter{}, "tick", []byte{0}, r); !errors.Is(err, io.ErrShortWrite) {
		t.Errorf("got %v, want short write", err)
	}
}

type shortWriter struct{}

func (shortWriter) Write([]byte) (int, error) { return 0, io.ErrShortWrite }

func TestPhases(t *testing.T) {
	for _, tt := range []struct {
		phase ft.Phase
		index int
		valid bool
	}{
		{ft.PhaseInit, -1, true}, {ft.PhaseInit, 0, false}, {ft.PhaseCleanup, -1, true},
		{ft.PhaseApply, 0, false}, {ft.PhaseCheck, -1, false}, {"other", -1, false},
	} {
		r := ft.Result{Failure: &ft.Failure{Phase: tt.phase, Op: tt.index}}
		var b bytes.Buffer
		err := tapeview.Write(&b, "Phase", nil, r)
		if (err == nil) != tt.valid {
			t.Errorf("%s at %d: %v", tt.phase, tt.index, err)
		}
		if err == nil && !bytes.Contains(b.Bytes(), []byte(`"message":""`)) {
			t.Errorf("missing empty message: %s", b.Bytes())
		}
	}
}

func ExampleWriteStates() {
	r := ft.Result{Splits: []int{0, 1}, Records: []ft.Record{{Name: "tick"}}}
	if err := tapeview.WriteStates(os.Stdout, "TestTimer", []byte{0}, r, []string{"now=1"}); err != nil {
		fmt.Println(err)
	}
	// Output:
	// {"v":1,"kind":"execution","test":"TestTimer","hex":"00","splits":[0,1],"ops":[{"name":"tick","outcome":"applied","state":"now=1"}]}
}

func TestStateCount(t *testing.T) {
	r := ft.Result{Splits: []int{0, 1}, Records: []ft.Record{{Name: "tick"}}}
	for _, states := range [][]string{{}, {"a", "b"}} {
		var b bytes.Buffer
		if err := tapeview.WriteStates(&b, "TestTimer", []byte{0}, r, states); err == nil || b.Len() != 0 {
			t.Errorf("states %q: output %q, err %v", states, b.String(), err)
		}
	}
}
