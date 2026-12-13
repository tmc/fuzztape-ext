package suitehealth_test

import (
	"bytes"
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"

	"github.com/tmc/fuzztape-ext/suitehealth"
)

func Example() {
	p1, _ := suitehealth.ParseProfile(strings.NewReader("mode: set\npkg/a.go:1.1,2.2 1 1\n"))
	p2, _ := suitehealth.ParseProfile(strings.NewReader("mode: set\npkg/a.go:1.1,2.2 1 0\n"))
	rep := suitehealth.Analyze("example.com/pkg", []suitehealth.TestRun{
		{Name: "TestFlaky", Profiles: []*suitehealth.Profile{p1, p2}},
	})
	fmt.Printf("flaky=%d\n", rep.FlakyCount)
	// Output:
	// flaky=1
}

func ExampleBlockKey_String() {
	k := suitehealth.BlockKey{File: "a.go", StartLine: 10, StartCol: 2, EndLine: 12, EndCol: 3, NumStmt: 2}
	fmt.Println(k)
	// Output:
	// a.go:10.2,12.3 2
}

func ExampleParseProfile() {
	p, err := suitehealth.ParseProfile(strings.NewReader("mode: set\na.go:1.1,3.2 2 1\n"))
	if err != nil {
		panic(err)
	}
	fmt.Println(p.Mode, len(p.Blocks))
	// Output:
	// set 1
}

func ExampleAnalyze() {
	p1, _ := suitehealth.ParseProfile(strings.NewReader("mode: set\na.go:1.1,2.2 1 1\na.go:3.1,4.2 1 0\n"))
	p2, _ := suitehealth.ParseProfile(strings.NewReader("mode: set\na.go:1.1,2.2 1 1\na.go:3.1,4.2 1 1\n"))
	rep := suitehealth.Analyze("example.com/p", []suitehealth.TestRun{
		{Name: "TestStable", Profiles: []*suitehealth.Profile{p1, p1}},
		{Name: "TestBoth", Profiles: []*suitehealth.Profile{p2, p2}},
	})
	fmt.Printf("tests=%d flaky=%d overlap_only=%d\n", len(rep.Tests), rep.FlakyCount, rep.OverlapOnlyCount)
	// Output:
	// tests=2 flaky=0 overlap_only=1
}

func ExampleFormatReport() {
	p, _ := suitehealth.ParseProfile(strings.NewReader("mode: set\na.go:1.1,2.2 1 1\n"))
	rep := suitehealth.Analyze("example.com/p", []suitehealth.TestRun{
		{Name: "TestOne", Profiles: []*suitehealth.Profile{p, p}},
	})
	var buf bytes.Buffer
	_ = suitehealth.FormatReport(&buf, rep)
	fmt.Println(strings.Contains(buf.String(), "TestOne"))
	// Output:
	// true
}

func ExampleCheckPackage() {
	dir, err := os.MkdirTemp("", "suitehealth-ex-*")
	if err != nil {
		panic(err)
	}
	defer os.RemoveAll(dir)
	_ = os.WriteFile(filepath.Join(dir, "go.mod"), []byte("module example.com/sh\n\ngo 1.24\n"), 0o644)
	_ = os.WriteFile(filepath.Join(dir, "add.go"), []byte("package sh\nfunc Add(a, b int) int { return a + b }\n"), 0o644)
	_ = os.WriteFile(filepath.Join(dir, "add_test.go"), []byte("package sh\nimport \"testing\"\nfunc TestAdd(t *testing.T) { if Add(1, 2) != 3 { t.Fatal(\"bad\") } }\n"), 0o644)

	rep, err := suitehealth.CheckPackage(context.Background(), ".", suitehealth.Options{Dir: dir, Runs: 2})
	if err != nil {
		panic(err)
	}
	fmt.Printf("tests=%d flaky=%d\n", len(rep.Tests), rep.FlakyCount)
	// Output:
	// tests=1 flaky=0
}

func ExampleChangedTests() {
	dir, err := os.MkdirTemp("", "suitehealth-changed-*")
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
	_ = os.WriteFile(filepath.Join(dir, "a_test.go"), []byte("package a\nimport \"testing\"\nfunc TestA(t *testing.T) {}\n"), 0o644)
	run("add", ".")
	run("commit", "--no-gpg-sign", "-m", "init")

	_ = os.WriteFile(filepath.Join(dir, "a_test.go"), []byte("package a\nimport \"testing\"\nfunc TestA(t *testing.T) { t.Log(\"changed\") }\n"), 0o644)
	all, names, err := suitehealth.ChangedTests(context.Background(), dir, "HEAD")
	if err != nil {
		panic(err)
	}
	fmt.Println(all, names["TestA"])
	// Output:
	// false true
}
