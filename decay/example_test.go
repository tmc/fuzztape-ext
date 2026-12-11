package decay_test

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"

	"github.com/tmc/fuzztape-exp/decay"
)

func Example() {
	dir, err := os.MkdirTemp("", "decay-example-*")
	if err != nil {
		panic(err)
	}
	defer os.RemoveAll(dir)

	src := `package p
import "testing"
func TestAlwaysPasses(t *testing.T) {
	t.Log("checked nothing")
}
`
	if err := os.WriteFile(filepath.Join(dir, "p_test.go"), []byte(src), 0o644); err != nil {
		panic(err)
	}
	rep, err := decay.ScanDir(dir, decay.Options{})
	if err != nil {
		panic(err)
	}
	for _, f := range rep.Findings {
		fmt.Printf("%s %s\n", f.Kind, f.Name)
	}
	// Output:
	// ZombieSuspect TestAlwaysPasses
}

func ExampleScanDir() {
	dir, err := os.MkdirTemp("", "decay-scandir-*")
	if err != nil {
		panic(err)
	}
	defer os.RemoveAll(dir)

	src := `package p
import (
	"testing"
	"github.com/tmc/fuzztape"
)
func TestReal(t *testing.T) {
	if 1+1 != 2 {
		t.Fatal("math broke")
	}
}
func TestUnchecked(t *testing.T) {
	m := fuzztape.Machine[int]{
		Init: func(*fuzztape.T) int { return 0 },
	}
	m.Run(t, 1)
}
`
	if err := os.WriteFile(filepath.Join(dir, "p_test.go"), []byte(src), 0o644); err != nil {
		panic(err)
	}
	rep, err := decay.ScanDir(dir, decay.Options{Recursive: true})
	if err != nil {
		panic(err)
	}
	fmt.Printf("tests=%d machines=%d findings=%d\n", rep.Tests, rep.Machines, len(rep.Findings))
	for _, f := range rep.Findings {
		fmt.Printf("%s %s\n", f.Kind, f.Name)
	}
	// Output:
	// tests=2 machines=1 findings=1
	// UncheckedMachine TestUnchecked
}

func ExampleScanCommit() {
	dir, err := os.MkdirTemp("", "decay-commit-*")
	if err != nil {
		panic(err)
	}
	defer os.RemoveAll(dir)

	run := func(args ...string) {
		cmd := exec.Command("git", args...)
		cmd.Dir = dir
		cmd.Env = append(os.Environ(),
			"GIT_AUTHOR_NAME=test", "GIT_AUTHOR_EMAIL=test@example.com",
			"GIT_COMMITTER_NAME=test", "GIT_COMMITTER_EMAIL=test@example.com",
		)
		if out, err := cmd.CombinedOutput(); err != nil {
			panic(fmt.Sprintf("git %v: %v\n%s", args, err, out))
		}
	}

	run("init")
	_ = os.WriteFile(filepath.Join(dir, "foo.go"), []byte("package p\nfunc Foo() int { return 1 }\n"), 0o644)
	_ = os.WriteFile(filepath.Join(dir, "foo_test.go"), []byte("package p\nimport \"testing\"\nfunc TestFoo(t *testing.T) { if Foo() != 1 { t.Fatal(\"bad\") } }\n"), 0o644)
	run("add", ".")
	run("commit", "--no-gpg-sign", "-m", "init")

	_ = os.WriteFile(filepath.Join(dir, "foo_test.go"), []byte("package p\n"), 0o644)
	run("add", ".")
	run("commit", "--no-gpg-sign", "-m", "drop test")

	rep, err := decay.ScanCommit(dir, "HEAD", "", decay.Options{})
	if err != nil {
		panic(err)
	}
	for _, f := range rep.Findings {
		fmt.Printf("%s %s\n", f.Kind, f.Name)
	}
	// Output:
	// DeletedTest TestFoo
}
