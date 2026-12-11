package clitest

import (
	"bytes"
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	rscscripttest "rsc.io/script/scripttest"

	"github.com/tmc/fuzztape"
)

// TestEndStatePilot runs the end-state scripttest pipeline end-to-end against
// cmd/fuzztape (the only command in cmd/): Build, Synthesize (with notes and
// scrub), idempotent 2nd regen, ReduceAndDistill, ShrinkToLint (if needed),
// LintDir, stock rsc.io/script replay, and standalone/script/combined coverage.
func TestEndStatePilot(t *testing.T) {
	if testing.Short() {
		t.Skip("builds cmd/fuzztape and runs pilot synthesis")
	}

	ctx := context.Background()
	b, err := Build(ctx, Bin{
		Name:     "fuzztape",
		Pkg:      "github.com/tmc/fuzztape/cmd/fuzztape",
		CoverPkg: "github.com/tmc/fuzztape/cmd/fuzztape/...",
	})
	if err != nil {
		t.Fatalf("Build cmd/fuzztape: %v", err)
	}
	t.Cleanup(func() { b.Close() })

	m := fuzztapePilotMachine(b)
	dir := t.TempDir()
	genDir := filepath.Join(dir, "gen")

	// 1. First synthesis run.
	synthOpts := SynthOptions{
		Seed:         1,
		Cases:        24,
		ShrinkBudget: 25,
		Dir:          dir,
		Write:        true,
		Logf:         t.Logf,
	}
	suite1, err := Synthesize(m, b, synthOpts)
	if err != nil {
		t.Fatalf("Synthesize (1st): %v", err)
	}
	synthCount := len(suite1.Scripts)
	if synthCount == 0 {
		t.Fatal("Synthesize produced 0 scripts")
	}

	// Verify notes & characterization header fired on synthesized scripts.
	notesWithHeader, notesWithStepDetail := 0, 0
	for _, sc := range suite1.Scripts {
		s := string(sc.Text)
		if strings.Contains(s, "# "+CharacterizationNote) {
			notesWithHeader++
		}
		if strings.Contains(s, "args=") {
			notesWithStepDetail++
		}
	}
	if notesWithHeader != synthCount {
		t.Errorf("CharacterizationNote present on %d/%d synthesized scripts", notesWithHeader, synthCount)
	}
	if notesWithStepDetail == 0 {
		t.Errorf("expected op Logf notes in synthesized scripts, found 0/%d", synthCount)
	}

	// 2. Second synthesis run into the same dir to measure idempotent regen.
	suite2, err := Synthesize(m, b, synthOpts)
	if err != nil {
		t.Fatalf("Synthesize (2nd): %v", err)
	}
	if suite2.Written != 0 || suite2.Unchanged != synthCount {
		t.Errorf("2nd regen: written=%d unchanged=%d, want 0 and %d", suite2.Written, suite2.Unchanged, synthCount)
	}

	// 3. ReduceAndDistill the synthesized corpus.
	rep, err := ReduceAndDistill(ctx, m, b, dir, ReduceOptions{
		Runs:          2,
		ShrinkBudget:  15,
		CleanupBudget: 15,
		MaxRounds:     1,
	})
	if err != nil {
		t.Fatalf("ReduceAndDistill: %v", err)
	}
	keptCount := len(rep.Keep)
	redundantCount := len(rep.Redundant)
	if keptCount == 0 {
		t.Fatal("ReduceAndDistill kept 0 scripts")
	}

	// 4. Lint every emitted script; use ShrinkToLint if any exceeds size limits.
	lintOpts := DefaultLintOptions()
	txts, err := filepath.Glob(filepath.Join(genDir, "*.txt"))
	if err != nil {
		t.Fatalf("glob gen/*.txt: %v", err)
	}
	slices.Sort(txts)
	if len(txts) != keptCount {
		t.Fatalf("gen/*.txt has %d files, ReduceAndDistill kept %d", len(txts), keptCount)
	}
	shrunkForLint := 0
	for _, path := range txts {
		data, err := os.ReadFile(path)
		if err != nil {
			t.Fatalf("read %s: %v", path, err)
		}
		viols := LintScript(path, data, lintOpts)
		if hasSizeViolation(viols) {
			tapePath := strings.TrimSuffix(path, ".txt") + ".tape"
			tape, err := os.ReadFile(tapePath)
			if err != nil {
				t.Fatalf("read tape %s: %v", tapePath, err)
			}
			newTape, newText, _, err := ShrinkToLint(m, b, tape, lintOpts, 400, nil)
			if err != nil {
				t.Fatalf("ShrinkToLint %s: %v", path, err)
			}
			_, ops := tapeStepsAndOps(m, b, newTape)
			newText = AnnotateScript(newText, ops, "")
			if err := os.WriteFile(path, newText, 0o644); err != nil {
				t.Fatalf("write shrunk %s: %v", path, err)
			}
			if err := os.WriteFile(tapePath, newTape, 0o644); err != nil {
				t.Fatalf("write shrunk tape %s: %v", tapePath, err)
			}
			shrunkForLint++
		}
	}
	LintDir(t, genDir, lintOpts)
	lintViols, err := lintDir(genDir, lintOpts)
	if err != nil {
		t.Fatalf("lintDir: %v", err)
	}
	lintStatus := "PASS"
	if len(lintViols) > 0 {
		lintStatus = fmt.Sprintf("FAIL (%d violations)", len(lintViols))
	}

	// 5. Measure readability scores and assertion stats across emitted scripts.
	var scores []int
	var totalKept, totalScrubbed, totalDropped int
	for _, path := range txts {
		data, err := os.ReadFile(path)
		if err != nil {
			t.Fatalf("read %s: %v", path, err)
		}
		scores = append(scores, ReadabilityScore(data))
		k, s, d := parseAssertionHeader(data)
		totalKept += k
		totalScrubbed += s
		totalDropped += d
	}
	slices.Sort(scores)
	minScore := scores[0]
	medScore := scores[len(scores)/2]
	maxScore := scores[len(scores)-1]
	if totalKept == 0 {
		t.Error("expected at least 1 kept assertion across emitted scripts")
	}
	if totalScrubbed == 0 {
		t.Error("expected at least 1 scrubbed assertion across emitted scripts (e.g. run -time=0s)")
	}

	// 6. Replay all emitted scripts on StockEngine and measure wall-clock time.
	stockEng := b.StockEngine() // pre-build plain binary before timing replay
	env := []string{"PATH=" + os.Getenv("PATH")}
	replayStart := time.Now()
	t.Run("stock_replay", func(t *testing.T) {
		rscscripttest.Test(t, ctx, stockEng, env, filepath.Join(genDir, "*.txt"))
	})
	replayDur := time.Since(replayStart)

	// 7. Coverage: standalone unit tests vs synthesized scripts vs merged combined.
	unitCovDir := t.TempDir()
	scriptCovDir := t.TempDir()
	mergedCovDir := t.TempDir()

	unitOut, err := runCmd("", "go", "test", "-cover", "-covermode=set", "github.com/tmc/fuzztape/cmd/fuzztape", "-args", "-test.gocoverdir="+unitCovDir)
	if err != nil {
		t.Fatalf("standalone go test -cover github.com/tmc/fuzztape/cmd/fuzztape: %v\n%s", err, unitOut)
	}
	unitPct := covdataPercent(t, unitCovDir)

	for _, path := range txts {
		data, err := os.ReadFile(path)
		if err != nil {
			t.Fatalf("read %s: %v", path, err)
		}
		if err := runScriptCover(ctx, b, filepath.Base(path), data, scriptCovDir); err != nil {
			t.Fatalf("runScriptCover %s: %v", filepath.Base(path), err)
		}
	}
	scriptPct := covdataPercent(t, scriptCovDir)

	if mergeOut, err := runCmd(".", "go", "tool", "covdata", "merge", "-i="+unitCovDir+","+scriptCovDir, "-o="+mergedCovDir); err != nil {
		t.Fatalf("go tool covdata merge: %v\n%s", err, mergeOut)
	}
	combinedPct := covdataPercent(t, mergedCovDir)

	t.Logf("PILOT_REPORT:")
	t.Logf("  coverage_standalone_unit = %s", unitPct)
	t.Logf("  coverage_pilot_scripts   = %s", scriptPct)
	t.Logf("  coverage_combined_merged = %s", combinedPct)
	t.Logf("  scripts_synthesized      = %d (total_blocks=%d)", synthCount, suite1.TotalBlocks)
	t.Logf("  scripts_regen2           = %d written, %d unchanged (%s)", suite2.Written, suite2.Unchanged, suite2.RegenSummary())
	t.Logf("  scripts_after_distill    = %d kept, %d redundant", keptCount, redundantCount)
	t.Logf("  replay_time              = %v (%d scripts, StockEngine)", replayDur.Round(time.Millisecond), len(txts))
	t.Logf("  readability_score        = min=%d median=%d max=%d", minScore, medScore, maxScore)
	t.Logf("  assertions               = kept=%d scrubbed=%d dropped=%d", totalKept, totalScrubbed, totalDropped)
	t.Logf("  lint                     = %s (MaxSteps=%d, MaxLines=%d, shrunk=%d)", lintStatus, lintOpts.MaxSteps, lintOpts.MaxLines, shrunkForLint)
	t.Logf("  notes                    = headers=%d/%d step_notes=%d/%d", notesWithHeader, synthCount, notesWithStepDetail, synthCount)
}

func fuzztapePilotMachine(b *Binaries) fuzztape.Machine[*Session] {
	return fuzztape.Machine[*Session]{
		Init: func(ft *fuzztape.T) *Session {
			s := b.NewSession(ft)
			layout := ft.IntN(4)
			switch layout {
			case 0:
				// Empty workspace: exercises "no fuzz targets" path.
			case 1:
				// Clean tree with root target, renamed testing import, build-tagged
				// target, ignored directories, and a nested module boundary.
				s.WriteFile("a_test.go", []byte("package a\n\nimport \"testing\"\n\nfunc FuzzOne(f *testing.F) {}\nfunc Fuzzy(f *testing.F) {}\n"))
				s.WriteFile("sub/b_test.go", []byte("package sub\n\nimport q \"testing\"\n\nfunc FuzzRenamed(f *q.F) {}\n"))
				s.WriteFile("tagged_test.go", []byte("//go:build extra\n\npackage a\n\nimport \"testing\"\n\nfunc FuzzExtra(f *testing.F) {}\n"))
				s.WriteFile("testdata/skip_test.go", []byte("package td\n\nimport \"testing\"\n\nfunc FuzzSkip(f *testing.F) {}\n"))
				s.WriteFile("_ignored/skip_test.go", []byte("package ig\n\nimport \"testing\"\n\nfunc FuzzIgnored(f *testing.F) {}\n"))
				s.WriteFile("nested/go.mod", []byte("module example.com/nested\n\ngo 1.24\n"))
				s.WriteFile("nested/n_test.go", []byte("package nested\n\nimport \"testing\"\n\nfunc FuzzNested(f *testing.F) {}\n"))
			case 2:
				// Tree with gaps: parse error and non-stdlib testing import.
				s.WriteFile("a_test.go", []byte("package a\n\nimport \"testing\"\n\nfunc FuzzOne(f *testing.F) {}\n"))
				s.WriteFile("broken_test.go", []byte("package a\n\nfunc oops( {\n"))
				s.WriteFile("impostor_test.go", []byte("package a\n\nimport \"example.com/testing\"\n\nfunc FuzzImpostor(f *testing.F) {}\n"))
			case 3:
				// Build-tagged target with GOFLAGS set before the first command.
				s.Setenv("GOFLAGS", "-tags=extra")
				s.WriteFile("tagged_test.go", []byte("//go:build extra\n\npackage a\n\nimport \"testing\"\n\nfunc FuzzExtra(f *testing.F) {}\n"))
			}
			return s
		},
		Ops: []fuzztape.Op[*Session]{
			{
				Name: "usage",
				Apply: func(ft *fuzztape.T, s *Session) {
					args := fuzztape.Pick(ft.Tape, [][]string{
						nil,
						{"bogus"},
					})
					ft.RecordArgs("args=" + strings.Join(args, " "))
					r := s.Run("fuzztape", args...)
					if r.Exit < 0 {
						ft.Fatalf("fuzztape %v: %v", args, r.Err)
					}
				},
			},
			{
				Name: "list",
				Apply: func(ft *fuzztape.T, s *Session) {
					args := fuzztape.Pick(ft.Tape, [][]string{
						{"list", "."},
						{"list", "sub/..."},
						{"list", "-tags=extra", "."},
						{"list", "missing"},
						{"list", "a", "b"},
					})
					ft.RecordArgs("args=" + strings.Join(args, " "))
					r := s.Run("fuzztape", args...)
					if r.Exit < 0 {
						ft.Fatalf("fuzztape %v: %v", args, r.Err)
					}
				},
			},
			{
				Name: "matrix",
				Apply: func(ft *fuzztape.T, s *Session) {
					args := fuzztape.Pick(ft.Tape, [][]string{
						{"matrix", "."},
						{"matrix", "sub/..."},
					})
					ft.RecordArgs("args=" + strings.Join(args, " "))
					r := s.Run("fuzztape", args...)
					if r.Exit < 0 {
						ft.Fatalf("fuzztape %v: %v", args, r.Err)
					}
				},
			},
			{
				Name: "run",
				Apply: func(ft *fuzztape.T, s *Session) {
					args := fuzztape.Pick(ft.Tape, [][]string{
						{"run", "-time=0s", "."},
						{"run", "-time=-1s", "."},
					})
					ft.RecordArgs("args=" + strings.Join(args, " "))
					r := s.Run("fuzztape", args...)
					if r.Exit < 0 {
						ft.Fatalf("fuzztape %v: %v", args, r.Err)
					}
				},
			},
		},
		Check:  func(ft *fuzztape.T, s *Session) {},
		MaxOps: 1,
	}
}

var assertionHeaderRE = regexp.MustCompile(`^# assertions: (\d+) kept, (\d+) scrubbed, (\d+) dropped$`)

func parseAssertionHeader(data []byte) (kept, scrubbed, dropped int) {
	for _, line := range strings.Split(string(data), "\n") {
		line = strings.TrimSuffix(line, "\r")
		if !strings.HasPrefix(line, "#") {
			break
		}
		if m := assertionHeaderRE.FindStringSubmatch(line); m != nil {
			kept, _ = strconv.Atoi(m[1])
			scrubbed, _ = strconv.Atoi(m[2])
			dropped, _ = strconv.Atoi(m[3])
			return kept, scrubbed, dropped
		}
	}
	return 0, 0, 0
}

func runCmd(dir, name string, args ...string) (string, error) {
	cmd := exec.Command(name, args...)
	cmd.Dir = dir
	var out bytes.Buffer
	cmd.Stdout, cmd.Stderr = &out, &out
	err := cmd.Run()
	return out.String(), err
}

func covdataPercent(t *testing.T, covDir string) string {
	t.Helper()
	out, err := runCmd(".", "go", "tool", "covdata", "percent", "-i="+covDir)
	if err != nil {
		t.Fatalf("go tool covdata percent -i=%s: %v\n%s", covDir, err, out)
	}
	for _, line := range strings.Split(out, "\n") {
		if strings.Contains(line, "github.com/tmc/fuzztape/cmd/fuzztape") {
			return strings.TrimSpace(line)
		}
	}
	return strings.TrimSpace(out)
}
