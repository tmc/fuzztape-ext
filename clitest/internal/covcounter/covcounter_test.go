package covcounter

import (
	"bytes"
	"encoding/binary"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
)

const fixtureSrc = `package main

import "os"

func main() {
	if len(os.Args) > 1 && os.Args[1] == "a" {
		a()
		return
	}
	if len(os.Args) > 1 && os.Args[1] == "b" {
		b()
		return
	}
}

func a() { println("a") }

func b() {
	for i := 0; i < 2; i++ {
		println("b")
	}
}
`

// buildFixture builds a -cover binary and returns its path.
func buildFixture(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	must(t, os.WriteFile(filepath.Join(dir, "go.mod"), []byte("module fixture\n\ngo 1.21\n"), 0o666))
	must(t, os.WriteFile(filepath.Join(dir, "main.go"), []byte(fixtureSrc), 0o666))
	bin := filepath.Join(dir, "fixture")
	cmd := exec.Command("go", "build", "-cover", "-o", bin, ".")
	cmd.Dir = dir
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("build: %v\n%s", err, out)
	}
	return bin
}

func must(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}

// run runs bin with arg and returns the GOCOVERDIR it wrote.
func run(t *testing.T, bin, arg string) string {
	t.Helper()
	cd := t.TempDir()
	cmd := exec.Command(bin, arg)
	cmd.Env = append(os.Environ(), "GOCOVERDIR="+cd)
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("run: %v\n%s", err, out)
	}
	return cd
}

func TestFastPath(t *testing.T) {
	bin := buildFixture(t)
	u := NewUniverse()
	var sets [3]*BitSet
	for i, arg := range []string{"a", "b", "a"} {
		cd := run(t, bin, arg)
		s, fb, err := ReadDir(cd, u)
		if err != nil {
			t.Fatal(err)
		}
		if fb {
			t.Fatal("unexpected fallback")
		}
		// Count must match the textfmt nonzero block count.
		fu := NewUniverse()
		fs, err := ReadDirFallback(cd, fu)
		if err != nil {
			t.Fatal(err)
		}
		if s.Count() != fs.Count() || s.Count() == 0 {
			t.Errorf("%s: fast count %d, textfmt count %d", arg, s.Count(), fs.Count())
		}
		sets[i] = s
	}
	if sets[0].Diff(sets[1]) == 0 || sets[1].Diff(sets[0]) == 0 {
		t.Errorf("branches a and b should differ: %d, %d", sets[0].Diff(sets[1]), sets[1].Diff(sets[0]))
	}
	if d := sets[2].Diff(sets[0]); d != 0 {
		t.Errorf("rerun of a: Diff = %d, want 0", d)
	}
}

func TestDecodeUnsupported(t *testing.T) {
	hdr := func(m [4]byte, v uint32) []byte {
		b := make([]byte, headerSize+footerSize)
		copy(b, m[:])
		binary.LittleEndian.PutUint32(b[4:], v)
		b[24] = ctrRaw
		return b
	}
	for name, b := range map[string][]byte{
		"version": hdr(magic, 99),
		"magic":   hdr([4]byte{'x', 'y', 'z', 'w'}, 1),
		"empty":   nil,
	} {
		_, err := Decode(bytes.NewReader(b), NewUniverse())
		if !errors.Is(err, ErrUnsupportedFormat) {
			t.Errorf("%s: err = %v, want ErrUnsupportedFormat", name, err)
		}
	}
}

func TestReadDirFallback(t *testing.T) {
	bin := buildFixture(t)
	cd := run(t, bin, "a")
	// Corrupt the counter version; covmeta stays valid.
	files, _ := filepath.Glob(filepath.Join(cd, "covcounters.*"))
	if len(files) != 1 {
		t.Fatalf("got %d counter files", len(files))
	}
	b, err := os.ReadFile(files[0])
	must(t, err)
	good, _, err := ReadDir(cd, NewUniverse())
	must(t, err)
	// covdata itself rejects the corrupted file, so point it at a pristine copy.
	pristine := t.TempDir()
	for _, f := range mustGlob(t, filepath.Join(cd, "*")) {
		data, err := os.ReadFile(f)
		must(t, err)
		must(t, os.WriteFile(filepath.Join(pristine, filepath.Base(f)), data, 0o666))
	}
	old := runCovdata
	defer func() { runCovdata = old }()
	runCovdata = func(string) ([]byte, error) { return old(pristine) }
	binary.LittleEndian.PutUint32(b[4:], 99)
	must(t, os.WriteFile(files[0], b, 0o666))

	u := NewUniverse()
	s, fb, err := ReadDir(cd, u)
	if err != nil {
		t.Fatal(err)
	}
	if !fb {
		t.Error("usedFallback = false, want true")
	}
	if s.Count() != good.Count() || s.Count() == 0 {
		t.Errorf("fallback count %d, fast count %d", s.Count(), good.Count())
	}
}

func TestAllowPkg(t *testing.T) {
	bin := buildFixture(t)
	cd := run(t, bin, "a")
	u := NewUniverse()
	u.AllowPkg = func([16]byte, uint32) bool { return false }
	s, fb, err := ReadDir(cd, u)
	if err != nil || fb || s.Count() != 0 {
		t.Errorf("got count %d fallback %v err %v, want empty", s.Count(), fb, err)
	}
	u = NewUniverse()
	u.AllowFile = func(p string) bool { return strings.HasSuffix(p, "nomatch.go") }
	s, err = ReadDirFallback(cd, u)
	if err != nil || s.Count() != 0 {
		t.Errorf("fallback AllowFile: count %d err %v", s.Count(), err)
	}
}

func set(ids ...uint32) *BitSet {
	b := &BitSet{}
	for _, id := range ids {
		b.Add(id)
	}
	return b
}

func TestBitSet(t *testing.T) {
	a := set(1, 5, 100)
	b := set(5, 100, 200)
	if !a.Add(7) || a.Add(7) {
		t.Error("Add return values wrong")
	}
	if !a.Has(100) || a.Has(101) || a.Has(1<<20) {
		t.Error("Has wrong")
	}
	if got := a.Clone().Union(b); got != 1 {
		t.Errorf("Union = %d, want 1", got)
	}
	if got := a.Count(); got != 4 {
		t.Errorf("Count = %d, want 4", got)
	}
	in := a.Intersect(b)
	if in.Count() != 2 || !in.Has(5) || !in.Has(100) {
		t.Errorf("Intersect count %d", in.Count())
	}
	if !a.Contains(in) || a.Contains(b) || !a.Contains(&BitSet{}) {
		t.Error("Contains wrong")
	}
	if got := b.Diff(a); got != 1 {
		t.Errorf("Diff = %d, want 1", got)
	}
	c := a.Clone()
	c.Add(999)
	if a.Has(999) {
		t.Error("Clone aliases original")
	}
	if got := a.Diff(nil); got != 4 {
		t.Errorf("Diff(nil) = %d", got)
	}
}

func TestULeb128MultiByte(t *testing.T) {
	// Direct decoder check: dropping "<< shift" in u32() fails on every value >= 128.
	wantVals := []uint32{0, 1, 127, 128, 200, 16384, 1<<21 + 5}
	var raw []byte
	for _, v := range wantVals {
		raw = binary.AppendUvarint(raw, uint64(v))
	}
	d := &decoder{data: raw, flavor: ctrULeb128, bo: binary.LittleEndian}
	for _, want := range wantVals {
		got, err := d.u32()
		if err != nil {
			t.Fatalf("u32(%d): %v", want, err)
		}
		if got != want {
			t.Fatalf("u32() = %d, want %d", got, want)
		}
	}

	// End-to-end -covermode=count fixture with both a counter >= 128 (200x loop)
	// and a function with >= 128 basic blocks (multi-byte ULEB128 nc header).
	var src strings.Builder
	src.WriteString("package main\n\nvar sink int\n\nfunc loop200() {\n\tfor i := 0; i < 200; i++ {\n\t\tsink += i\n\t}\n}\n\nfunc manyBranches(n int) {\n")
	for i := range 130 {
		src.WriteString("\tif n == ")
		src.WriteString(strconv.Itoa(i))
		src.WriteString(" {\n\t\tsink++\n\t}\n")
	}
	src.WriteString("}\n\nfunc main() {\n\tloop200()\n\tmanyBranches(129)\n}\n")

	dir := t.TempDir()
	must(t, os.WriteFile(filepath.Join(dir, "go.mod"), []byte("module countfixture\n\ngo 1.21\n"), 0o666))
	must(t, os.WriteFile(filepath.Join(dir, "main.go"), []byte(src.String()), 0o666))
	bin := filepath.Join(dir, "fixture")
	cmd := exec.Command("go", "build", "-cover", "-covermode=count", "-o", bin, ".")
	cmd.Dir = dir
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("build: %v\n%s", err, out)
	}

	cd := run(t, bin, "")
	files := mustGlob(t, filepath.Join(cd, "covcounters.*"))
	if len(files) != 1 {
		t.Fatalf("got %d counter files, want 1", len(files))
	}
	data, err := os.ReadFile(files[0])
	must(t, err)
	if len(data) <= 24 || data[24] != ctrULeb128 {
		t.Fatalf("counter flavor = %d, want %d (ctrULeb128)", data[24], ctrULeb128)
	}

	s, fb, err := ReadDir(cd, NewUniverse())
	if err != nil {
		t.Fatalf("ReadDir: %v", err)
	}
	if fb {
		t.Fatal("unexpected fallback")
	}
	fs, err := ReadDirFallback(cd, NewUniverse())
	if err != nil {
		t.Fatalf("ReadDirFallback: %v", err)
	}
	if s.Count() != fs.Count() || s.Count() < 130 {
		t.Errorf("fast count = %d, textfmt count = %d (want equal and >= 130)", s.Count(), fs.Count())
	}
}

func mustGlob(t *testing.T, pat string) []string {
	t.Helper()
	m, err := filepath.Glob(pat)
	must(t, err)
	return m
}
