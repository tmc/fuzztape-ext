package suitehealth

import (
	"bytes"
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

func TestAnalyzeUniqueOverlapAndFlaky(t *testing.T) {
	b1 := BlockKey{File: "p/a.go", StartLine: 10, StartCol: 1, EndLine: 12, EndCol: 2, NumStmt: 2}
	b2 := BlockKey{File: "p/a.go", StartLine: 13, StartCol: 1, EndLine: 15, EndCol: 2, NumStmt: 3}
	b3 := BlockKey{File: "p/a.go", StartLine: 16, StartCol: 1, EndLine: 18, EndCol: 2, NumStmt: 1}
	b4 := BlockKey{File: "p/a.go", StartLine: 19, StartCol: 1, EndLine: 21, EndCol: 2, NumStmt: 1}

	mkProf := func(c1, c2, c3, c4 int) *Profile {
		return &Profile{
			Mode: "set",
			Blocks: map[BlockKey]int{
				b1: c1, b2: c2, b3: c3, b4: c4,
			},
		}
	}

	runs := []TestRun{
		{
			Name: "TestUnique",
			Profiles: []*Profile{
				mkProf(1, 1, 0, 0),
				mkProf(1, 1, 0, 0),
				mkProf(1, 1, 0, 0),
			},
		},
		{
			Name: "TestOverlapOnly",
			Profiles: []*Profile{
				mkProf(1, 0, 0, 0),
				mkProf(1, 0, 0, 0),
				mkProf(1, 0, 0, 0),
			},
		},
		{
			Name: "TestBlockFlaky",
			Profiles: []*Profile{
				mkProf(1, 0, 1, 0),
				mkProf(1, 0, 0, 0),
				mkProf(1, 0, 1, 0),
			},
		},
	}

	rep := Analyze("example/p", runs)
	if rep.TotalBlocks != 4 {
		t.Fatalf("TotalBlocks = %d, want 4", rep.TotalBlocks)
	}
	if rep.CoveredBlocks != 3 {
		t.Fatalf("CoveredBlocks = %d, want 3", rep.CoveredBlocks)
	}
	if len(rep.UncoveredBlocks) != 1 || rep.UncoveredBlocks[0] != b4 {
		t.Fatalf("UncoveredBlocks = %v, want [%v]", rep.UncoveredBlocks, b4)
	}
	if rep.OverlapOnlyCount != 1 {
		t.Fatalf("OverlapOnlyCount = %d, want 1", rep.OverlapOnlyCount)
	}
	if rep.FlakyCount != 1 {
		t.Fatalf("FlakyCount = %d, want 1", rep.FlakyCount)
	}

	byName := map[string]TestStats{}
	for _, ts := range rep.Tests {
		byName[ts.Name] = ts
	}
	if got := byName["TestUnique"]; got.CoveredBlocks != 2 || got.UniqueBlocks != 1 || got.OverlapBlocks != 1 || got.Flaky {
		t.Errorf("TestUnique = %+v, want covered=2 unique=1 overlap=1 flaky=false", got)
	}
	if got := byName["TestOverlapOnly"]; got.CoveredBlocks != 1 || got.UniqueBlocks != 0 || got.OverlapBlocks != 1 || got.Flaky {
		t.Errorf("TestOverlapOnly = %+v, want covered=1 unique=0 overlap=1 flaky=false", got)
	}
	if got := byName["TestBlockFlaky"]; !got.Flaky || len(got.FlakyBlocks) != 1 || got.FlakyBlocks[0] != b3 {
		t.Errorf("TestBlockFlaky = %+v, want flaky=true FlakyBlocks=[%v]", got, b3)
	}
}

func TestSyntheticFlakeR3(t *testing.T) {
	dir := t.TempDir()
	files := map[string]string{
		"go.mod": "module example.com/flakepkg\n\ngo 1.26\n",
		"pkg.go": `package flakepkg

func Branch(k int) int {
	switch k {
	case 0:
		return 10
	case 1:
		return 11
	case 2:
		return 12
	case 3:
		return 13
	case 4:
		return 14
	case 5:
		return 15
	case 6:
		return 16
	case 7:
		return 17
	case 8:
		return 18
	case 9:
		return 19
	case 10:
		return 20
	case 11:
		return 21
	case 12:
		return 22
	case 13:
		return 23
	case 14:
		return 24
	default:
		return 25
	}
}

func Always(x int) int {
	return x + 1
}
`,
		"pkg_test.go": `package flakepkg

import "testing"

func TestDetZero(t *testing.T) {
	if Branch(0) != 10 {
		t.Fatal("bad")
	}
}

func TestDetOverlapOnly(t *testing.T) {
	if Branch(0) != 10 {
		t.Fatal("bad")
	}
}

func TestFlakyMapOrder(t *testing.T) {
	// Map iteration order is randomized by the Go runtime; test always passes
	// but executes different Branch cases across runs. Three independent picks
	// over a 16-entry map make P(identical block set across R=3) < 1e-6.
	m := map[int]int{
		0: 0, 1: 1, 2: 2, 3: 3, 4: 4, 5: 5, 6: 6, 7: 7,
		8: 8, 9: 9, 10: 10, 11: 11, 12: 12, 13: 13, 14: 14, 15: 15,
	}
	for i := 0; i < 3; i++ {
		for k := range m {
			_ = Branch(k)
			break
		}
	}
	if Always(1) != 2 {
		t.Fatal("bad")
	}
}
`,
	}
	for name, content := range files {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}

	rep, err := CheckPackage(context.Background(), ".", Options{
		Dir:  dir,
		Runs: DefaultRuns, // R=3
	})
	if err != nil {
		t.Fatalf("CheckPackage: %v", err)
	}
	if rep.Mode != "set" {
		t.Fatalf("Mode = %q, want set", rep.Mode)
	}
	if rep.Runs != 3 {
		t.Fatalf("Runs = %d, want 3", rep.Runs)
	}
	if rep.FlakyCount != 1 {
		t.Fatalf("FlakyCount = %d, want 1", rep.FlakyCount)
	}
	byName := map[string]TestStats{}
	for _, ts := range rep.Tests {
		byName[ts.Name] = ts
	}
	if byName["TestDetZero"].Flaky {
		t.Errorf("TestDetZero flagged flaky, want deterministic")
	}
	if byName["TestDetOverlapOnly"].Flaky {
		t.Errorf("TestDetOverlapOnly flagged flaky, want deterministic")
	}
	if !byName["TestFlakyMapOrder"].Flaky {
		t.Errorf("TestFlakyMapOrder not flagged flaky across R=3 runs")
	}
}

func TestReportOnlyInvariant(t *testing.T) {
	b1 := BlockKey{File: "p/a.go", StartLine: 10, StartCol: 1, EndLine: 12, EndCol: 2, NumStmt: 2}
	mkProf := func(c1 int) *Profile {
		return &Profile{Mode: "set", Blocks: map[BlockKey]int{b1: c1}}
	}
	rep := Analyze("example/p", []TestRun{
		{Name: "TestA", Profiles: []*Profile{mkProf(1), mkProf(1), mkProf(1)}},
		{Name: "TestZeroUnique", Profiles: []*Profile{mkProf(1), mkProf(1), mkProf(1)}},
	})
	if rep.OverlapOnlyCount != 2 {
		t.Fatalf("OverlapOnlyCount = %d, want 2", rep.OverlapOnlyCount)
	}

	var buf bytes.Buffer
	if err := FormatReport(&buf, rep); err != nil {
		t.Fatalf("FormatReport: %v", err)
	}
	out := buf.String()

	if !strings.Contains(out, "informational only") {
		t.Errorf("report missing informational-only disclaimer:\n%s", out)
	}
	if !strings.Contains(out, "mutant-kill") {
		t.Errorf("report missing mutant-kill requirement:\n%s", out)
	}

	forbidden := []*regexp.Regexp{
		regexp.MustCompile(`(?i)\b(recommend|should|can|safe\s+to)\s+(delet|remov|drop|prun)`),
		regexp.MustCompile(`(?i)\b(delete|remove)\s+test`),
		regexp.MustCompile(`(?i)\bredundant\b`),
	}
	for _, re := range forbidden {
		if re.MatchString(out) {
			t.Errorf("report violated report-only invariant (matched %q):\n%s", re.String(), out)
		}
	}
}

func TestChangedTests(t *testing.T) {
	dir := t.TempDir()
	runGit := func(args ...string) {
		t.Helper()
		cmd := exec.Command("git", append([]string{"-C", dir}, args...)...)
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, out)
		}
	}
	runGit("init")
	runGit("config", "user.email", "test@example.com")
	runGit("config", "user.name", "Test User")
	runGit("config", "commit.gpgsign", "false")

	writeFile := func(name, content string) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(dir, name), []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	writeFile("go.mod", "module example.com/chg\n\ngo 1.26\n")
	writeFile("pkg.go", "package chg\n\nfunc Val() int { return 1 }\n")
	writeFile("pkg_test.go", `package chg

import "testing"

func TestOne(t *testing.T) {
	if Val() != 1 {
		t.Fatal("bad")
	}
}

func TestTwo(t *testing.T) {
	if Val() != 1 {
		t.Fatal("bad")
	}
}
`)
	runGit("add", ".")
	runGit("commit", "-m", "init")

	// Modify only TestTwo.
	writeFile("pkg_test.go", `package chg

import "testing"

func TestOne(t *testing.T) {
	if Val() != 1 {
		t.Fatal("bad")
	}
}

func TestTwo(t *testing.T) {
	// modified
	if Val() != 1 {
		t.Fatal("still bad")
	}
}
`)
	allInPkg, names, err := ChangedTests(context.Background(), dir, "HEAD")
	if err != nil {
		t.Fatalf("ChangedTests: %v", err)
	}
	if allInPkg {
		t.Fatalf("allInPkg = true, want false when only TestTwo changed")
	}
	if len(names) != 1 || !names["TestTwo"] {
		t.Fatalf("names = %v, want {TestTwo: true}", names)
	}
}

func TestParseProfile(t *testing.T) {
	raw := `mode: set
github.com/tmc/fuzztape/faults/faults.go:10.1,12.2 2 1
github.com/tmc/fuzztape/faults/faults.go:14.1,16.2 1 0
`
	p, err := ParseProfile(strings.NewReader(raw))
	if err != nil {
		t.Fatalf("ParseProfile: %v", err)
	}
	if p.Mode != "set" {
		t.Fatalf("Mode = %q, want set", p.Mode)
	}
	if len(p.Blocks) != 2 {
		t.Fatalf("len(Blocks) = %d, want 2", len(p.Blocks))
	}
}
