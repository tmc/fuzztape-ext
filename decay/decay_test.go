package decay

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func writeFile(t *testing.T, dir, rel, content string) {
	t.Helper()
	full := filepath.Join(dir, rel)
	if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(full, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}

func runGit(t *testing.T, dir string, args ...string) string {
	t.Helper()
	cmd := exec.Command("git", append([]string{"-C", dir}, args...)...)
	cmd.Env = append(os.Environ(),
		"GIT_AUTHOR_NAME=test",
		"GIT_AUTHOR_EMAIL=test@example.com",
		"GIT_COMMITTER_NAME=test",
		"GIT_COMMITTER_EMAIL=test@example.com",
	)
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("git %v: %v\n%s", args, err, out)
	}
	return strings.TrimSpace(string(out))
}

func TestUncheckedMachineAndZombieSuspect(t *testing.T) {
	dir := t.TempDir()
	writeFile(t, dir, "sample_test.go", `package sample

import (
	"errors"
	"testing"

	"github.com/tmc/fuzztape"
)

type state struct{ n int }

func TestUnchecked(t *testing.T) {
	m := fuzztape.Machine[*state]{
		Init: func(*fuzztape.T) *state { return &state{} },
		Ops:  []fuzztape.Op[*state]{{Name: "inc", Apply: func(_ *fuzztape.T, s *state) { s.n++ }}},
	}
	m.Run(t, 10)
}

func TestChecked(t *testing.T) {
	m := fuzztape.Machine[*state]{
		Init:  func(*fuzztape.T) *state { return &state{} },
		Ops:   []fuzztape.Op[*state]{{Name: "inc", Apply: func(_ *fuzztape.T, s *state) { s.n++ }}},
		Check: func(ft *fuzztape.T, s *state) {
			if s.n < 0 {
				ft.Fatalf("negative %d", s.n)
			}
		},
	}
	m.Run(t, 10)
}

func TestCheckedPostAssign(t *testing.T) {
	m := fuzztape.Machine[*state]{
		Init: func(*fuzztape.T) *state { return &state{} },
		Ops:  []fuzztape.Op[*state]{{Name: "inc", Apply: func(_ *fuzztape.T, s *state) { s.n++ }}},
	}
	m.Check = func(ft *fuzztape.T, s *state) {}
	m.Run(t, 10)
}

func TestTrueZombie(t *testing.T) {
	err := errors.New("not a test assertion")
	_ = err.Error()
}

func assertPositive(t *testing.T, v int) {
	t.Helper()
	if v <= 0 {
		t.Fatalf("want > 0, got %d", v)
	}
}

func TestHelperControl(t *testing.T) {
	assertPositive(t, 1)
}

func TestSubtestControl(t *testing.T) {
	t.Run("sub", func(t *testing.T) {
		if 1 != 1 {
			t.Error("impossible")
		}
	})
}
`)

	rep, err := ScanDir(dir, Options{})
	if err != nil {
		t.Fatalf("ScanDir: %v", err)
	}

	if rep.Machines != 3 {
		t.Errorf("Machines = %d, want 3", rep.Machines)
	}
	if rep.Tests != 6 {
		t.Errorf("Tests = %d, want 6", rep.Tests)
	}

	var gotUnchecked, gotZombie []string
	for _, f := range rep.Findings {
		switch f.Kind {
		case UncheckedMachine:
			gotUnchecked = append(gotUnchecked, f.Name)
		case ZombieSuspect:
			gotZombie = append(gotZombie, f.Name)
		default:
			t.Errorf("unexpected finding kind: %+v", f)
		}
	}

	if len(gotUnchecked) != 1 || gotUnchecked[0] != "TestUnchecked" {
		t.Errorf("UncheckedMachine = %v, want [TestUnchecked]", gotUnchecked)
	}
	if len(gotZombie) != 1 || gotZombie[0] != "TestTrueZombie" {
		t.Errorf("ZombieSuspect = %v, want [TestTrueZombie]", gotZombie)
	}
}

func TestGate1_PkgLevelTBVar(t *testing.T) {
	dir := t.TempDir()
	writeFile(t, dir, "doc_example_test.go", `package docpat

import "testing"

var docTestT *testing.T

func checkDocHelper() {
	if 1 != 1 {
		docTestT.Errorf("mismatch")
	}
}

func TestDocExampleDirectPkgVar(t *testing.T) {
	defer func() { docTestT = nil }()
	docTestT = t
	checkDocHelper()
}

var closureT *testing.T

func runWithClosure(fn func(*testing.T)) {
	if closureT != nil {
		fn(closureT)
	}
}

func runDocClosure() {
	runWithClosure(func(t *testing.T) {
		if 2 != 2 {
			t.Fatalf("bad")
		}
	})
}

func TestDocExampleClosurePkgVar(t *testing.T) {
	defer func() { closureT = nil }()
	closureT = t
	runDocClosure()
}

var unusedT *testing.T

func TestZombieStoresUnusedT(t *testing.T) {
	unusedT = t
}
`)

	// Fail-first check: with Gate 1 disabled, TestDocExampleDirectPkgVar must be
	// falsely flagged as ZombieSuspect.
	repDisabled, err := ScanDir(dir, Options{disablePkgVarTracking: true})
	if err != nil {
		t.Fatalf("ScanDir(disabled): %v", err)
	}
	sawFalseAlarm := false
	for _, f := range repDisabled.Findings {
		if f.Kind == ZombieSuspect && f.Name == "TestDocExampleDirectPkgVar" {
			sawFalseAlarm = true
		}
	}
	if !sawFalseAlarm {
		t.Fatalf("fail-first check failed: expected TestDocExampleDirectPkgVar to be flagged when Gate 1 is disabled; findings=%+v", repDisabled.Findings)
	}

	// Gate 1 enabled: 0 false alarms on both TestDocExample patterns, while
	// TestZombieStoresUnusedT is still caught.
	rep, err := ScanDir(dir, Options{})
	if err != nil {
		t.Fatalf("ScanDir: %v", err)
	}
	var zombies []string
	for _, f := range rep.Findings {
		if f.Kind == ZombieSuspect {
			zombies = append(zombies, f.Name)
		}
	}
	if len(zombies) != 1 || zombies[0] != "TestZombieStoresUnusedT" {
		t.Errorf("Gate 1 ZombieSuspect = %v, want [TestZombieStoresUnusedT] (0 false alarms on TestDocExample patterns)", zombies)
	}
}

func TestGate1_ExpRootPackages(t *testing.T) {
	wd, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	for _, pkg := range []string{"distribution", "mutant", "pipenet"} {
		dir := filepath.Clean(filepath.Join(wd, "..", pkg))
		rep, err := ScanDir(dir, Options{})
		if err != nil {
			t.Fatalf("ScanDir(%s): %v", pkg, err)
		}
		for _, f := range rep.Findings {
			if f.Kind == ZombieSuspect {
				t.Errorf("unexpected ZombieSuspect in %s: %+v", pkg, f)
			}
		}
		t.Logf("fuzztape-exp/%s: tests=%d machines=%d findings=%d", pkg, rep.Tests, rep.Machines, len(rep.Findings))
	}
}

func TestGate2_DeletedTestSameCommitTarget(t *testing.T) {
	dir := t.TempDir()
	runGit(t, dir, "init", "-b", "main")
	runGit(t, dir, "config", "commit.gpgsign", "false")

	writeFile(t, dir, "go.mod", "module example.com/gate2\n\ngo 1.24\n")
	writeFile(t, dir, "lib.go", `package gate2

func Foo(x int) int { return x + 1 }

type Bar struct{}

func (Bar) Baz(x int) int { return x * 2 }
`)
	writeFile(t, dir, "lib_test.go", `package gate2

import "testing"

func TestFoo(t *testing.T) {
	if Foo(1) != 2 {
		t.Fatal("bad Foo")
	}
}

func TestBar(t *testing.T) {
	var b Bar
	if b.Baz(2) != 4 {
		t.Fatal("bad Bar")
	}
}

func TestBar_Baz(t *testing.T) {
	var b Bar
	if b.Baz(3) != 6 {
		t.Fatal("bad Bar.Baz")
	}
}
`)
	runGit(t, dir, "add", ".")
	runGit(t, dir, "commit", "-m", "initial")

	// Commit A: delete TestFoo while keeping Foo -> MUST be flagged.
	writeFile(t, dir, "lib_test.go", `package gate2

import "testing"

func TestBar(t *testing.T) {
	var b Bar
	if b.Baz(2) != 4 {
		t.Fatal("bad Bar")
	}
}

func TestBar_Baz(t *testing.T) {
	var b Bar
	if b.Baz(3) != 6 {
		t.Fatal("bad Bar.Baz")
	}
}
`)
	runGit(t, dir, "add", "lib_test.go")
	runGit(t, dir, "commit", "-m", "delete TestFoo but keep Foo")
	commitA := runGit(t, dir, "rev-parse", "HEAD")

	// Commit B: delete both Bar/Baz and TestBar/TestBar_Baz -> MUST be ignored.
	writeFile(t, dir, "lib.go", `package gate2

func Foo(x int) int { return x + 1 }
`)
	writeFile(t, dir, "lib_test.go", `package gate2
`)
	runGit(t, dir, "add", "lib.go", "lib_test.go")
	runGit(t, dir, "commit", "-m", "delete Bar, Baz, and their tests")
	commitB := runGit(t, dir, "rev-parse", "HEAD")

	// Verify Commit A flags TestFoo.
	repA, err := ScanCommit(dir, commitA, "", Options{})
	if err != nil {
		t.Fatalf("ScanCommit(A): %v", err)
	}
	if len(repA.Findings) != 1 || repA.Findings[0].Kind != DeletedTest || repA.Findings[0].Name != "TestFoo" {
		t.Fatalf("Commit A findings = %+v, want [DeletedTest TestFoo]", repA.Findings)
	}

	// Fail-first check on Commit B: with Gate 2 disabled, TestBar and TestBar_Baz
	// MUST be falsely flagged as DeletedTest.
	repBDisabled, err := ScanCommit(dir, commitB, "", Options{disableSameCommitTargetCheck: true})
	if err != nil {
		t.Fatalf("ScanCommit(B, disabled): %v", err)
	}
	if len(repBDisabled.Findings) != 2 {
		t.Fatalf("fail-first check failed: expected 2 findings on Commit B with Gate 2 disabled, got %+v", repBDisabled.Findings)
	}

	// Gate 2 enabled on Commit B: 0 findings (both deleted tests had their target
	// symbol deleted in the same commit).
	repB, err := ScanCommit(dir, commitB, "", Options{})
	if err != nil {
		t.Fatalf("ScanCommit(B): %v", err)
	}
	if len(repB.Findings) != 0 {
		t.Fatalf("Gate 2 FAIL: Commit B findings = %+v, want 0", repB.Findings)
	}
}
