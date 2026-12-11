package machinegen_test

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/tmc/fuzztape-exp/machinegen"
)

func findFuzztapeDir(t *testing.T) string {
	t.Helper()
	wd, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(filepath.Join(wd, "..", "go.work"))
	if err != nil {
		t.Fatalf("read go.work: %v", err)
	}
	for _, line := range strings.Split(string(data), "\n") {
		line = strings.TrimSpace(line)
		if strings.HasPrefix(line, "replace github.com/tmc/fuzztape ") {
			if idx := strings.Index(line, "=>"); idx >= 0 {
				return strings.TrimSpace(line[idx+2:])
			}
		}
	}
	t.Fatal("could not locate fuzztape replace dir in go.work")
	return ""
}

func tempGoMod(fuzztapeDir string) string {
	return "module example.com/genproof\n\ngo 1.26.0\n\nrequire github.com/tmc/fuzztape v0.5.0\n\nreplace github.com/tmc/fuzztape => " + fuzztapeDir + "\n"
}

func TestGenerateRealStdlibTypes(t *testing.T) {
	fuzztapeDir := findFuzztapeDir(t)
	cases := []struct {
		pkg      string
		typeName string
		raceDiff bool
		noPanic  bool
	}{
		{pkg: "container/list", typeName: "List", noPanic: true},
		{pkg: "sync", typeName: "Map", raceDiff: true, noPanic: true},
		{pkg: "strings", typeName: "Builder", noPanic: true},
	}

	for _, tc := range cases {
		t.Run(tc.pkg+"."+tc.typeName, func(t *testing.T) {
			totalStart := time.Now()
			genStart := time.Now()
			res, err := machinegen.Generate(machinegen.Config{
				Package:    tc.pkg,
				TypeName:   tc.typeName,
				Iterations: 40,
				MaxOps:     16,
				RaceDiff:   tc.raceDiff,
				NoPanic:    tc.noPanic,
			})
			genDur := time.Since(genStart)
			if err != nil {
				t.Fatalf("Generate(%s.%s): %v", tc.pkg, tc.typeName, err)
			}
			if len(res.Methods) == 0 {
				t.Fatalf("Generate(%s.%s) produced 0 methods", tc.pkg, tc.typeName)
			}

			dir := t.TempDir()
			if err := os.WriteFile(filepath.Join(dir, "go.mod"), []byte(tempGoMod(fuzztapeDir)), 0o644); err != nil {
				t.Fatal(err)
			}
			testFile := filepath.Join(dir, strings.ToLower(tc.typeName)+"_machine_test.go")
			if err := os.WriteFile(testFile, res.Source, 0o644); err != nil {
				t.Fatal(err)
			}

			cmd := exec.Command("go", "test", "-v", "-count=1", ".")
			cmd.Dir = dir
			cmd.Env = append(os.Environ(), "GOWORK=off")
			out, err := cmd.CombinedOutput()
			totalDur := time.Since(totalStart)
			if err != nil {
				t.Fatalf("generated test for %s.%s failed:\n%s\n--- source ---\n%s", tc.pkg, tc.typeName, out, res.Source)
			}
			t.Logf("%s.%s: generated %d ops (%d skipped) in %v; compile+run total=%v",
				tc.pkg, tc.typeName, len(res.Methods), len(res.Skipped), genDur.Round(time.Millisecond), totalDur.Round(time.Millisecond))
		})
	}
}

func TestGeneratedMachineFindsPlantedBug(t *testing.T) {
	fuzztapeDir := findFuzztapeDir(t)
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "go.mod"), []byte(tempGoMod(fuzztapeDir)), 0o644); err != nil {
		t.Fatal(err)
	}
	// A small stack type with a planted bug: Pop returns the bottom element
	// once len >= 3 instead of the top.
	sutSrc := `package bugstack

type Stack struct {
	xs []int
}

func (s *Stack) Push(v int) {
	s.xs = append(s.xs, v)
}

func (s *Stack) Pop() int {
	if len(s.xs) == 0 {
		return 0
	}
	if len(s.xs) >= 3 {
		// Planted bug: drops bottom element instead of top.
		v := s.xs[0]
		s.xs = s.xs[1:]
		return v
	}
	v := s.xs[len(s.xs)-1]
	s.xs = s.xs[:len(s.xs)-1]
	return v
}

func (s *Stack) Len() int { return len(s.xs) }
`
	if err := os.WriteFile(filepath.Join(dir, "stack.go"), []byte(sutSrc), 0o644); err != nil {
		t.Fatal(err)
	}

	res, err := machinegen.Generate(machinegen.Config{
		Package:    ".",
		TypeName:   "Stack",
		Dir:        dir,
		Iterations: 150,
		MaxOps:     12,
	})
	if err != nil {
		t.Fatalf("Generate: %v", err)
	}

	// Fill in a 5-line reference model in the generated TODO hooks.
	src := string(res.Source)
	src = strings.Replace(src,
		"// TODO: add reference model fields here.",
		"model []int", 1)
	src = strings.Replace(src,
		"// TODO: update reference model for Push.",
		"s.model = append(s.model, a0)", 1)
	src = strings.Replace(src,
		"s.sut.Pop()\n\t\t\t\t\t// TODO: update reference model for Pop.",
		`got := s.sut.Pop()
					want := 0
					if len(s.model) > 0 { want = s.model[len(s.model)-1]; s.model = s.model[:len(s.model)-1] }
					if got != want { t.Fatalf("Pop() = %d, want %d", got, want) }`, 1)
	src = strings.Replace(src,
		"// TODO: assert invariants and compare s.sut against your reference model.",
		`if s.sut.Len() != len(s.model) { t.Fatalf("Len() = %d, want %d", s.sut.Len(), len(s.model)) }`, 1)

	if err := os.WriteFile(filepath.Join(dir, "stack_machine_test.go"), []byte(src), 0o644); err != nil {
		t.Fatal(err)
	}

	cmd := exec.Command("go", "test", "-v", "-count=1", ".", "-fuzztape.seed=42")
	cmd.Dir = dir
	cmd.Env = append(os.Environ(), "GOWORK=off")
	out, err := cmd.CombinedOutput()
	s := string(out)
	if err == nil {
		t.Fatalf("expected generated machine with 5-line model to catch planted bug, but passed:\n%s", s)
	}
	if !strings.Contains(s, "Pop() =") || !strings.Contains(s, "fuzztape: replay:") {
		t.Fatalf("unexpected failure output:\n%s", s)
	}
	t.Logf("generated machine + 5-line model caught planted bug:\n%s", extractMachineSummary(s))
}

func extractMachineSummary(out string) string {
	var lines []string
	for _, line := range strings.Split(out, "\n") {
		if strings.Contains(line, "Pop() =") ||
			strings.Contains(line, "fuzztape: op sequence") ||
			strings.Contains(line, "fuzztape: replay:") ||
			strings.HasPrefix(strings.TrimSpace(line), "0:") ||
			strings.HasPrefix(strings.TrimSpace(line), "1:") ||
			strings.HasPrefix(strings.TrimSpace(line), "2:") ||
			strings.HasPrefix(strings.TrimSpace(line), "3:") {
			lines = append(lines, line)
		}
	}
	return strings.Join(lines, "\n")
}
