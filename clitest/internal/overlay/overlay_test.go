package overlay

import (
	"bufio"
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
)

const mainSrc = `// Command demo is a test program.
package main

import (
	"fmt"
	"os"
	"time"
)

// work does things.
func work(n int) int {
	if n > 1 {
		return n * 2
	}
	return n
}

func main() {
	if len(os.Args) > 1 && os.Args[1] == "sleep" {
		fmt.Println("ready")
		time.Sleep(time.Minute)
		return
	}
	fmt.Println(work(3))
}
`

func writeModule(t *testing.T, src string) string {
	t.Helper()
	dir := t.TempDir()
	write(t, filepath.Join(dir, "go.mod"), "module demo\n\ngo 1.26\n")
	write(t, filepath.Join(dir, "main.go"), src)
	return dir
}

func write(t *testing.T, path, s string) {
	t.Helper()
	if err := os.WriteFile(path, []byte(s), 0o644); err != nil {
		t.Fatal(err)
	}
}

func build(t *testing.T, dir, overlay string) string {
	t.Helper()
	bin := filepath.Join(t.TempDir(), "demo")
	cmd := exec.Command("go", "build", "-cover", "-overlay="+overlay, "-o", bin, ".")
	cmd.Dir = dir
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("build: %v\n%s", err, out)
	}
	return bin
}

func gen(t *testing.T, opts Options) *Result {
	t.Helper()
	opts.WorkDir = t.TempDir()
	if opts.Pkg == "" {
		opts.Pkg = "."
	}
	res, err := Generate(context.Background(), opts)
	if err != nil {
		t.Fatal(err)
	}
	return res
}

func textfmt(t *testing.T, covdir string) string {
	t.Helper()
	out := filepath.Join(t.TempDir(), "cov.txt")
	if b, err := exec.Command("go", "tool", "covdata", "textfmt", "-i="+covdir, "-o="+out).CombinedOutput(); err != nil {
		t.Fatalf("covdata: %v\n%s", err, b)
	}
	b, err := os.ReadFile(out)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

func TestNormalExitLines(t *testing.T) {
	dir := writeModule(t, mainSrc)
	res := gen(t, Options{Dir: dir})
	bin := build(t, dir, res.OverlayPath)
	covdir := t.TempDir()
	cmd := exec.Command(bin)
	cmd.Env = append(os.Environ(), "GOCOVERDIR="+covdir)
	if out, err := cmd.CombinedOutput(); err != nil || string(out) != "6\n" {
		t.Fatalf("run: %v %q", err, out)
	}
	got := textfmt(t, covdir)
	// work's `return n * 2` is on line 13 of the original; main's final Println on line 24.
	// Block boundaries vary across Go versions, so test line containment.
	for _, line := range []int{13, 24} {
		if covered, _ := lineCover(got, line); !covered {
			t.Errorf("line %d not covered:\n%s", line, got)
		}
	}
	// `return n` (line 15) was not executed: it must be in a block and uncovered.
	if covered, found := lineCover(got, 15); covered || !found {
		t.Errorf("line 15 should be uncovered (covered=%v found=%v):\n%s", covered, found, got)
	}
}

// lineCover reports whether any block of main.go with a nonzero count
// contains line, and whether any block of main.go contains it at all.
func lineCover(profile string, line int) (covered, found bool) {
	for _, l := range strings.Split(profile, "\n") {
		l = strings.TrimSpace(l)
		i := strings.Index(l, "main.go:")
		if i < 0 {
			continue
		}
		var sl, sc, el, ec, n, count int
		if _, err := fmt.Sscanf(l[i+len("main.go:"):], "%d.%d,%d.%d %d %d", &sl, &sc, &el, &ec, &n, &count); err != nil {
			continue
		}
		if sl <= line && line <= el {
			found = true
			if count > 0 {
				covered = true
			}
		}
	}
	return covered, found
}

func TestSIGTERMFlushes(t *testing.T) {
	dir := writeModule(t, mainSrc)
	res := gen(t, Options{Dir: dir})
	for _, tc := range []struct {
		name    string
		overlay string
		want    bool
	}{
		{"overlay", res.OverlayPath, true},
		{"plain", "", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var bin string
			if tc.overlay != "" {
				bin = build(t, dir, tc.overlay)
			} else {
				bin = filepath.Join(t.TempDir(), "demo")
				cmd := exec.Command("go", "build", "-cover", "-o", bin, ".")
				cmd.Dir = dir
				if out, err := cmd.CombinedOutput(); err != nil {
					t.Fatalf("build: %v\n%s", err, out)
				}
			}
			covdir := t.TempDir()
			cmd := exec.Command(bin, "sleep")
			cmd.Env = append(os.Environ(), "GOCOVERDIR="+covdir)
			stdout, err := cmd.StdoutPipe()
			if err != nil {
				t.Fatal(err)
			}
			cmd.Stderr = os.Stderr
			if err := cmd.Start(); err != nil {
				t.Fatal(err)
			}
			if line, _ := bufio.NewReader(stdout).ReadString('\n'); line != "ready\n" {
				cmd.Process.Kill()
				t.Fatalf("child output %q, want ready", line)
			}
			cmd.Process.Signal(syscall.SIGTERM)
			cmd.Wait()
			files, _ := filepath.Glob(filepath.Join(covdir, "covcounters.*"))
			if got := len(files) > 0; got != tc.want {
				t.Fatalf("covcounters present = %v, want %v", got, tc.want)
			}
			if tc.want {
				if got := textfmt(t, covdir); !strings.Contains(got, "main.go:") {
					t.Errorf("no coverage for main.go:\n%s", got)
				}
			}
		})
	}
}

func TestBaseOverlayCompose(t *testing.T) {
	dir := writeModule(t, mainSrc)
	target := gen(t, Options{Dir: dir}).TargetFile
	orig, err := os.ReadFile(target)
	if err != nil {
		t.Fatal(err)
	}
	// The user's overlay replaces the same file as ours.
	userFile := filepath.Join(t.TempDir(), "user_apis.go")
	write(t, userFile, string(orig)+"\nfunc init() { println(\"user-edit\") }\n")
	unused := filepath.Join(dir, "unused.go")
	base := filepath.Join(t.TempDir(), "base.json")
	write(t, base, `{"Replace":{"`+target+`":"`+userFile+`","`+unused+`":""}}`)

	res := gen(t, Options{Dir: dir, BaseOverlay: base})
	if _, ok := res.Replace[unused]; !ok {
		t.Errorf("base entry not preserved: %v", res.Replace)
	}
	bin := build(t, dir, res.OverlayPath)
	covdir := t.TempDir()
	cmd := exec.Command(bin, "sleep")
	cmd.Env = append(os.Environ(), "GOCOVERDIR="+covdir)
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	if line, _ := bufio.NewReader(stdout).ReadString('\n'); line != "ready\n" {
		cmd.Process.Kill()
		t.Fatalf("child output %q, want ready", line)
	}
	cmd.Process.Signal(syscall.SIGTERM)
	cmd.Wait()
	if !strings.Contains(stderr.String(), "user-edit") {
		t.Errorf("user edit missing; stderr %q", stderr.String())
	}
	files, _ := filepath.Glob(filepath.Join(covdir, "covcounters.*"))
	if len(files) == 0 {
		t.Error("coverage hook missing: no counters after SIGTERM")
	}
}

func TestFDFlush(t *testing.T) {
	dir := writeModule(t, mainSrc)
	res := gen(t, Options{Dir: dir})
	bin := build(t, dir, res.OverlayPath)
	f, err := os.CreateTemp(t.TempDir(), "counters")
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	cmd := exec.Command(bin, "sleep")
	cmd.ExtraFiles = []*os.File{f} // fd 3
	cmd.Env = append(os.Environ(), "FUZZTAPE_COV_FD=3")
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	if line, _ := bufio.NewReader(stdout).ReadString('\n'); line != "ready\n" {
		cmd.Process.Kill()
		t.Fatalf("child output %q, want ready", line)
	}
	cmd.Process.Signal(syscall.SIGTERM)
	cmd.Wait()
	b, err := os.ReadFile(f.Name())
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.HasPrefix(b, []byte("\x00cwm")) {
		t.Errorf("counter data starts %q, want magic \\x00cwm", b[:min(len(b), 8)])
	}
}

func TestNotMain(t *testing.T) {
	dir := writeModule(t, "package lib\n")
	_, err := Generate(context.Background(), Options{Dir: dir, Pkg: ".", WorkDir: t.TempDir()})
	if err == nil {
		t.Fatal("want error")
	}
}

func TestPanicFlushes(t *testing.T) {
	const panicSrc = `package main

func beforePanic() int {
	return 42
}

func main() {
	_ = beforePanic()
	panic("kaboom")
}
`
	dir := writeModule(t, panicSrc)
	for _, tc := range []struct {
		name         string
		flushOnPanic bool
		want         bool
	}{
		{"flush", true, true},
		{"default", false, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			res := gen(t, Options{Dir: dir, FlushOnPanic: tc.flushOnPanic})
			bin := build(t, dir, res.OverlayPath)
			covdir := t.TempDir()
			cmd := exec.Command(bin)
			cmd.Env = append(os.Environ(), "GOCOVERDIR="+covdir)
			out, err := cmd.CombinedOutput()
			var exitErr *exec.ExitError
			if !errors.As(err, &exitErr) || exitErr.ExitCode() != 2 {
				t.Fatalf("err = %v, want exit code 2\n%s", err, out)
			}
			if !strings.Contains(string(out), "panic: kaboom") {
				t.Errorf("missing panic output:\n%s", out)
			}
			files, _ := filepath.Glob(filepath.Join(covdir, "covcounters.*"))
			if got := len(files) > 0; got != tc.want {
				t.Fatalf("covcounters present = %v, want %v", got, tc.want)
			}
			if tc.want {
				got := textfmt(t, covdir)
				if covered, _ := lineCover(got, 4); !covered {
					t.Errorf("beforePanic (line 4) not covered:\n%s", got)
				}
			}
		})
	}
}

func TestUnsupportedGoVersion(t *testing.T) {
	dir := writeModule(t, "package main\n\nfunc main() {}\n")
	for _, v := range []string{"go1.21.0", "go1.99.0", "devel +abc", "go1.23.4", "go1.24.0", "go1.25.0", "go1.28.0"} {
		_, err := Generate(context.Background(), Options{Dir: dir, Pkg: ".", WorkDir: t.TempDir(), GoVersion: v})
		if !errors.Is(err, ErrUnsupportedGoVersion) {
			t.Errorf("GoVersion %q: err = %v, want ErrUnsupportedGoVersion", v, err)
			continue
		}
		if !strings.Contains(err.Error(), v) {
			t.Errorf("GoVersion %q: error %q does not name the version", v, err)
		}
	}
}
