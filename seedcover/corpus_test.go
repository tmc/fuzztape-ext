package seedcover

import (
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"testing"

	"github.com/tmc/covutil"
	"github.com/tmc/fuzztape/exp/extcoverage"
)

func writeSeed(t *testing.T, dir, name, digest string, data ...byte) {
	t.Helper()
	p, err := Capture(extcoverage.Layout{Digest: digest, Counters: len(data)}, data)
	if err != nil {
		t.Fatal(err)
	}
	p.ID = name
	if err := covutil.WritePodToDirectory(dir, p); err != nil {
		t.Fatal(err)
	}
}

func TestCorpus(t *testing.T) {
	dir := t.TempDir()
	writeSeed(t, dir, "a", "v1", 1, 0, 0, 0)
	writeSeed(t, dir, "b", "v1", 255, 1, 0, 0)
	writeSeed(t, dir, "c", "v1", 0, 1, 1, 0)
	writeSeed(t, dir, "d", "v1", 0, 0, 0, 0)
	c, err := LoadCorpus(dir)
	if err != nil {
		t.Fatal(err)
	}
	blocks := c.Blocks()
	if len(blocks) != 4 {
		t.Fatal(blocks)
	}
	for i, want := range [][]Seed{{"a", "b"}, {"b", "c"}, {"c"}, nil} {
		got := c.WhoHits(blocks[i])
		if !slices.Equal(got, want) {
			t.Errorf("block %d: got %v, want %v", i, got, want)
		}
		clear(got)
	}
	clear(blocks)
	if got := c.Distill(); !slices.Equal(got, []Seed{"b", "c"}) {
		t.Fatal(got)
	}
	writeSeed(t, dir, "e", "v2", 1, 0, 0, 0)
	if _, err := LoadCorpus(dir); err == nil {
		t.Fatal("accepted mixed builds")
	}
}

func TestNoHits(t *testing.T) {
	dir := t.TempDir()
	writeSeed(t, dir, "zero", "v1", 0)
	c, err := LoadCorpus(dir)
	if err != nil {
		t.Fatal(err)
	}
	if len(c.Distill()) != 0 {
		t.Fatal("kept zero-hit seed")
	}
	files, err := filepath.Glob(filepath.Join(dir, "zero", "covcounters.*"))
	if err != nil || len(files) == 0 {
		t.Fatal(files, err)
	}
	for _, f := range files {
		if err := os.Remove(f); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := LoadCorpus(dir); err == nil {
		t.Fatal("accepted missing counters")
	}
}

func TestInvalidLayout(t *testing.T) {
	for _, l := range []extcoverage.Layout{{Counters: 1}, {Counters: 2, Digest: "v1"}, {Digest: "v1"}} {
		if _, err := Capture(l, []byte{1}); err == nil {
			t.Errorf("accepted %v", l)
		}
	}
}

func TestGoCoverage(t *testing.T) {
	if testing.Short() {
		t.Skip("builds a covered executable")
	}
	tmp := t.TempDir()
	src := filepath.Join(tmp, "main.go")
	if err := os.WriteFile(src, []byte(`package main
import "os"
func left(){println("left")}
func right(){println("right")}
func main(){if os.Args[1]=="a"{left()}else{right()}}
`), 0600); err != nil {
		t.Fatal(err)
	}
	bin := filepath.Join(tmp, "fixture.exe")
	cmd := exec.Command("go", "build", "-cover", "-o", bin, src)
	cmd.Dir = tmp
	cmd.Env = append(os.Environ(), "GOWORK=off")
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("%v: %s", err, out)
	}
	dir := t.TempDir()
	for _, s := range []string{"a", "b", "c"} {
		pod := filepath.Join(dir, s)
		if err := os.Mkdir(pod, 0700); err != nil {
			t.Fatal(err)
		}
		cmd := exec.Command(bin, s)
		cmd.Env = append(os.Environ(), "GOCOVERDIR="+pod)
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("%v: %s", err, out)
		}
	}
	c, err := LoadCorpus(dir)
	if err != nil {
		t.Fatal(err)
	}
	for name, want := range map[string][]Seed{"left": {"a"}, "right": {"b", "c"}} {
		var got []Seed
		for _, b := range c.Blocks() {
			if b.Function.FuncName == name {
				got = c.WhoHits(b)
			}
		}
		if !slices.Equal(got, want) {
			t.Errorf("%s: got %v, want %v", name, got, want)
		}
	}
	got := c.Distill()
	slices.Sort(got)
	if !slices.Equal(got, []Seed{"a", "b"}) {
		t.Fatal(got)
	}
}
