package clitest

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"rsc.io/script"

	"github.com/tmc/fuzztape"
)

var testFuncBins *Binaries

func echoFuncMain() int {
	if len(os.Args) > 1 && os.Args[1] == "fail" {
		fmt.Fprintln(os.Stderr, "echofunc: failed")
		return 7
	}
	fmt.Println(strings.Join(os.Args[1:], " "))
	return 0
}

func TestMain(m *testing.M) {
	b, err := Build(context.Background(), Bin{
		Name: "echofunc",
		Func: echoFuncMain,
	})
	if err != nil {
		fmt.Fprintf(os.Stderr, "TestMain Build: %v\n", err)
		os.Exit(1)
	}
	testFuncBins = b
	code := b.Main(m)
	b.Close()
	os.Exit(code)
}

func TestBinValidation(t *testing.T) {
	dir := t.TempDir()
	dummy := filepath.Join(dir, "tool")
	if err := os.WriteFile(dummy, []byte("#!/bin/sh\nexit 0\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	cases := []struct {
		name string
		bin  Bin
	}{
		{"empty_name", Bin{Path: dummy}},
		{"slash_name", Bin{Name: "a/b", Path: dummy}},
		{"dot_name", Bin{Name: ".", Path: dummy}},
		{"dotdot_name", Bin{Name: "..", Path: dummy}},
		{"no_source", Bin{Name: "tool"}},
		{"pkg_and_path", Bin{Name: "tool", Pkg: ".", Path: dummy}},
		{"path_and_func", Bin{Name: "tool", Path: dummy, Func: echoFuncMain}},
		{"pkg_and_func", Bin{Name: "tool", Pkg: ".", Func: echoFuncMain}},
		{"missing_path", Bin{Name: "tool", Path: filepath.Join(dir, "nope")}},
		{"dir_path", Bin{Name: "tool", Path: dir}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			b, err := Build(context.Background(), tc.bin)
			if err == nil {
				b.Close()
				t.Fatalf("Build(%+v) succeeded, want error", tc.bin)
			}
		})
	}
}

func runOneSession(t *testing.T, b *Binaries, fn func(s *Session)) {
	t.Helper()
	m := fuzztape.Machine[*Session]{
		Init: func(ft *fuzztape.T) *Session {
			s := b.NewSession(ft)
			fn(s)
			return s
		},
		Ops:    []fuzztape.Op[*Session]{{Name: "noop", Apply: func(*fuzztape.T, *Session) {}}},
		Check:  func(*fuzztape.T, *Session) {},
		MaxOps: 1,
	}
	m.Run(t, 1)
}

func runStockCmd(t *testing.T, e *script.Engine, name string, args ...string) (string, string, int) {
	t.Helper()
	st, err := script.NewState(context.Background(), t.TempDir(), nil)
	if err != nil {
		t.Fatal(err)
	}
	defer st.CloseAndWait(io.Discard)
	cmd, ok := e.Cmds[name]
	if !ok {
		t.Fatalf("command %q not in StockEngine", name)
	}
	wait, err := cmd.Run(st, args...)
	if err != nil {
		t.Fatalf("%s %v: Run: %v", name, args, err)
	}
	stdout, stderr, err := wait(st)
	return stdout, stderr, exitCode(err)
}

func TestBinPathGoCover(t *testing.T) {
	srcDir := t.TempDir()
	for name, data := range map[string]string{
		"go.mod": "module example.com/prego\n\ngo 1.24\n",
		"main.go": `package main

import (
	"fmt"
	"os"
)

func main() {
	if len(os.Args) > 1 && os.Args[1] == "alt" {
		fmt.Println("alt-branch")
		return
	}
	fmt.Println("default-branch")
}
`,
	} {
		if err := os.WriteFile(filepath.Join(srcDir, name), []byte(data), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	prebuilt := filepath.Join(t.TempDir(), "prego")
	cmd := exec.Command("go", "build", "-cover", "-covermode=set", "-o", prebuilt, ".")
	cmd.Dir = srcDir
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("go build -cover: %v\n%s", err, out)
	}

	b, err := Build(context.Background(), Bin{Name: "prego", Path: prebuilt})
	if err != nil {
		t.Fatal(err)
	}
	defer b.Close()

	var firstBlocks int
	runOneSession(t, b, func(s *Session) {
		r := s.Run("prego")
		if r.Exit != 0 || strings.TrimSpace(string(r.Stdout)) != "default-branch" {
			t.Fatalf("default run: exit=%d stdout=%q err=%v", r.Exit, r.Stdout, r.Err)
		}
		firstBlocks = s.Blocks.Count()
		if firstBlocks == 0 {
			t.Fatal("expected real coverage blocks from prebuilt -cover Go binary")
		}
		for feat := range s.ScriptFeatures {
			if strings.HasPrefix(feat, "beh:prego:") {
				t.Errorf("unexpected behavior fallback feature %q when coverage counters decoded", feat)
			}
		}
	})

	runOneSession(t, b, func(s *Session) {
		r := s.Run("prego", "alt")
		if r.Exit != 0 || strings.TrimSpace(string(r.Stdout)) != "alt-branch" {
			t.Fatalf("alt run: exit=%d stdout=%q err=%v", r.Exit, r.Stdout, r.Err)
		}
		if s.Blocks.Count() == 0 {
			t.Fatal("expected coverage blocks on alt branch")
		}
	})
	if b.seen.Count() <= firstBlocks {
		t.Errorf("total seen blocks = %d, want > %d after alt branch", b.seen.Count(), firstBlocks)
	}

	stdout, _, code := runStockCmd(t, b.StockEngine(), "prego", "alt")
	if code != 0 || strings.TrimSpace(stdout) != "alt-branch" {
		t.Fatalf("StockEngine prego alt: exit=%d stdout=%q", code, stdout)
	}
}

func TestBinPathNonGoBehaviorFeatures(t *testing.T) {
	shPath := filepath.Join(t.TempDir(), "shbin")
	scriptBody := `#!/bin/sh
case "$1" in
  short)
    printf "ok\n"
    exit 0
    ;;
  long)
    printf "0123456789abcdef0123456789abcdef\n"
    exit 0
    ;;
  err1)
    printf "err: bad value 42\ndetail line\n" >&2
    exit 1
    ;;
  err2)
    printf "err: bad value 99\nother detail\n" >&2
    exit 1
    ;;
  err3)
    printf "err: missing file\n" >&2
    exit 1
    ;;
  *)
    exit 2
    ;;
esac
`
	if err := os.WriteFile(shPath, []byte(scriptBody), 0o755); err != nil {
		t.Fatal(err)
	}

	b, err := Build(context.Background(), Bin{Name: "shbin", Path: shPath})
	if err != nil {
		t.Fatal(err)
	}
	defer b.Close()

	runBeh := func(arg string, wantExit int) string {
		t.Helper()
		var beh string
		runOneSession(t, b, func(s *Session) {
			r := s.Run("shbin", arg)
			if r.Exit != wantExit {
				t.Fatalf("shbin %s: exit=%d, want %d", arg, r.Exit, wantExit)
			}
			if s.Blocks.Count() != 0 {
				t.Fatalf("shbin %s: blocks=%d, want 0", arg, s.Blocks.Count())
			}
			for f := range s.ScriptFeatures {
				if strings.HasPrefix(f, "beh:shbin:") {
					beh = f
				}
			}
		})
		if beh == "" {
			t.Fatalf("shbin %s: no beh:shbin:* feature recorded", arg)
		}
		return beh
	}

	fShort := runBeh("short", 0)
	fLong := runBeh("long", 0)
	if fShort == fLong {
		t.Errorf("short (%s) and long (%s) should differ by log2(len(stdout))", fShort, fLong)
	}

	seenBeforeErr1 := len(b.seenFeat)
	fErr1 := runBeh("err1", 1)
	seenAfterErr1 := len(b.seenFeat)
	fErr2 := runBeh("err2", 1)
	seenAfterErr2 := len(b.seenFeat)
	fErr3 := runBeh("err3", 1)
	seenAfterErr3 := len(b.seenFeat)

	if fErr1 != fErr2 {
		t.Errorf("err1 (%s) and err2 (%s) should share normalized stderr line class", fErr1, fErr2)
	}
	if seenAfterErr1 <= seenBeforeErr1 {
		t.Errorf("expected seenFeat to grow on err1: before=%d after=%d", seenBeforeErr1, seenAfterErr1)
	}
	if seenAfterErr2 != seenAfterErr1 {
		t.Errorf("expected seenFeat unchanged on duplicate class err2: after1=%d after2=%d", seenAfterErr1, seenAfterErr2)
	}
	if fErr1 == fErr3 {
		t.Errorf("err1 (%s) and err3 (%s) should differ by stderr line class", fErr1, fErr3)
	}
	if seenAfterErr3 <= seenAfterErr2 {
		t.Errorf("expected seenFeat to grow on err3: after2=%d after3=%d", seenAfterErr2, seenAfterErr3)
	}

	stdout, _, code := runStockCmd(t, b.StockEngine(), "shbin", "short")
	if code != 0 || strings.TrimSpace(stdout) != "ok" {
		t.Fatalf("StockEngine shbin short: exit=%d stdout=%q", code, stdout)
	}
}

func TestBinFuncSelfReexec(t *testing.T) {
	if testFuncBins == nil {
		t.Fatal("testFuncBins not initialized by TestMain")
	}

	// Symlink argv[0] dispatch through Session.Run.
	runOneSession(t, testFuncBins, func(s *Session) {
		r := s.Run("echofunc", "hello", "world")
		if r.Exit != 0 || strings.TrimSpace(string(r.Stdout)) != "hello world" {
			t.Fatalf("echofunc hello world: exit=%d stdout=%q err=%v", r.Exit, r.Stdout, r.Err)
		}
		r2 := s.Run("echofunc", "fail")
		if r2.Exit != 7 || !strings.Contains(string(r2.Stderr), "echofunc: failed") {
			t.Fatalf("echofunc fail: exit=%d stderr=%q err=%v", r2.Exit, r2.Stderr, r2.Err)
		}
	})

	// StockEngine reuses the symlink shim directly.
	stdout, _, code := runStockCmd(t, testFuncBins.StockEngine(), "echofunc", "via", "stock")
	if code != 0 || strings.TrimSpace(stdout) != "via stock" {
		t.Fatalf("StockEngine echofunc: exit=%d stdout=%q", code, stdout)
	}

	// FUZZTAPE_BIN dispatch when invoking os.Executable() directly (no symlink).
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command(exe, "from", "env")
	cmd.Env = append(os.Environ(), "FUZZTAPE_BIN=echofunc")
	var out bytes.Buffer
	cmd.Stdout = &out
	if err := cmd.Run(); err != nil {
		t.Fatalf("FUZZTAPE_BIN reexec: %v", err)
	}
	if strings.TrimSpace(out.String()) != "from env" {
		t.Fatalf("FUZZTAPE_BIN stdout = %q, want %q", out.String(), "from env\n")
	}

	// In-process Binaries.Main dispatch via FUZZTAPE_BIN.
	called := false
	local, err := Build(context.Background(), Bin{
		Name: "inproc",
		Func: func() int {
			called = true
			return 42
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	defer local.Close()
	t.Setenv("FUZZTAPE_BIN", "inproc")
	if got := local.Main(nil); got != 42 || !called {
		t.Fatalf("local.Main(nil) = %d (called=%v), want 42 (true)", got, called)
	}
}

func TestStockEngineExtraReplace(t *testing.T) {
	dir := t.TempDir()
	for name, data := range map[string]string{
		"go.mod": "module example.com/over\n\ngo 1.24\n",
		"main.go": `package main

import "fmt"

func main() { fmt.Println("orig:" + tag) }
`,
		"tag.go": `package main

const tag = "orig-tag"
`,
	} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(data), 0o644); err != nil {
			t.Fatal(err)
		}
	}

	replDir := t.TempDir()
	replMain := filepath.Join(replDir, "main.go")
	if err := os.WriteFile(replMain, []byte(`package main

import "fmt"

func main() { fmt.Println("extra:" + tag) }
`), 0o644); err != nil {
		t.Fatal(err)
	}
	replTag := filepath.Join(replDir, "tag.go")
	if err := os.WriteFile(replTag, []byte(`package main

const tag = "base-tag"
`), 0o644); err != nil {
		t.Fatal(err)
	}
	baseOverlay := filepath.Join(replDir, "base.json")
	ovData, err := json.Marshal(struct{ Replace map[string]string }{
		Replace: map[string]string{filepath.Join(dir, "tag.go"): replTag},
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(baseOverlay, ovData, 0o644); err != nil {
		t.Fatal(err)
	}

	t.Run("extra_only", func(t *testing.T) {
		b, err := Build(context.Background(), Bin{
			Name:         "over",
			Pkg:          ".",
			Dir:          dir,
			ExtraReplace: map[string]string{filepath.Join(dir, "main.go"): replMain},
		})
		if err != nil {
			t.Fatal(err)
		}
		defer b.Close()
		stdout, stderr, code := runStockCmd(t, b.StockEngine(), "over")
		if code != 0 || strings.TrimSpace(stdout) != "extra:orig-tag" {
			t.Fatalf("extra_only: exit=%d stdout=%q stderr=%q", code, stdout, stderr)
		}
	})

	t.Run("base_and_extra", func(t *testing.T) {
		b, err := Build(context.Background(), Bin{
			Name:         "over",
			Pkg:          ".",
			Dir:          dir,
			BaseOverlay:  baseOverlay,
			ExtraReplace: map[string]string{filepath.Join(dir, "main.go"): replMain},
		})
		if err != nil {
			t.Fatal(err)
		}
		defer b.Close()
		stdout, stderr, code := runStockCmd(t, b.StockEngine(), "over")
		if code != 0 || strings.TrimSpace(stdout) != "extra:base-tag" {
			t.Fatalf("base_and_extra: exit=%d stdout=%q stderr=%q", code, stdout, stderr)
		}
	})
}
