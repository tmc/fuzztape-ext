package clitest

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"

	rscscripttest "rsc.io/script/scripttest"
)

// genScript returns a script marked as generated that runs lines.
func genScript(lines ...string) string {
	return "# " + GeneratedHeader + "\n# Regenerate: go test\n" + strings.Join(lines, "\n") + "\n"
}

func writeCorpus(t *testing.T, dir string, files map[string]string) {
	t.Helper()
	for name, data := range files {
		path := filepath.Join(dir, name)
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(data), 0o644); err != nil {
			t.Fatal(err)
		}
	}
}

func TestDistillExactFeaturePreservation(t *testing.T) {
	b := buildFixture(t)
	dir := t.TempDir()
	writeCorpus(t, dir, map[string]string{
		"gen/a.txt":    genScript("mycli version", "mycli add 1 2"),
		"gen/dup.txt":  genScript("mycli version", "mycli add 1 2"),
		"gen/sub.txt":  genScript("mycli version"),
		"gen/mode.txt": genScript("mycli mode fast", "! mycli mode warp"),
		"gen/fail.txt": genScript("! mycli fail"),
		"gen/big.txt":  genScript("mycli add 500", "mycli add -5"),
	})
	rep, kept, err := distill(context.Background(), b, dir, DistillOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if rep.TotalFeatures == 0 {
		t.Fatal("no features")
	}
	if rep.KeptFeatures != rep.TotalFeatures {
		t.Errorf("kept features = %d, total = %d", rep.KeptFeatures, rep.TotalFeatures)
	}
	if len(rep.Redundant) == 0 {
		t.Error("no redundant scripts in a corpus with duplicates and subsets")
	}
	if len(rep.Keep)+len(rep.Redundant) != 6 {
		t.Errorf("keep+redundant = %d, want 6", len(rep.Keep)+len(rep.Redundant))
	}
	// Every kept script is needed: dropping any one loses a feature.
	for i, k := range kept {
		rest := make(map[string]struct{})
		for j, o := range kept {
			if j != i {
				for f := range o.feats {
					rest[f] = struct{}{}
				}
			}
		}
		if gainOf(k.feats, rest) == 0 {
			t.Errorf("dropping %s loses no features", filepath.Base(k.Path))
		}
	}
	// Distill does not change the corpus.
	if got, _ := filepath.Glob(filepath.Join(dir, "gen", "*.txt")); len(got) != 6 {
		t.Errorf("corpus has %d scripts after Distill, want 6", len(got))
	}
}

func TestDistillHumanScriptsUntouched(t *testing.T) {
	b := buildFixture(t)
	m := fixtureMachine(b)
	dir := t.TempDir()
	if _, err := Synthesize(m, b, SynthOptions{Seed: 1, Cases: 150, Dir: dir, Write: true}); err != nil {
		t.Fatal(err)
	}
	human := "# my own test\nmycli version\nstdout 'mycli 1.0'\n"
	humanPath := filepath.Join(dir, "human.txt")
	writeCorpus(t, dir, map[string]string{"human.txt": human})
	old := time.Now().Add(-48 * time.Hour).Truncate(time.Second)
	if err := os.Chtimes(humanPath, old, old); err != nil {
		t.Fatal(err)
	}

	rep, err := ReduceAndDistill(context.Background(), m, b, dir, ReduceOptions{})
	if err != nil {
		t.Fatal(err)
	}
	got, err := os.ReadFile(humanPath)
	if err != nil {
		t.Fatalf("human script gone: %v", err)
	}
	if string(got) != human {
		t.Errorf("human script changed:\n%s", got)
	}
	fi, err := os.Stat(humanPath)
	if err != nil {
		t.Fatal(err)
	}
	if !fi.ModTime().Equal(old) {
		t.Errorf("human script mtime = %v, want %v", fi.ModTime(), old)
	}

	inKeep := slices.ContainsFunc(rep.Keep, func(p ScriptProfile) bool { return p.Path == humanPath })
	inRedundant := slices.ContainsFunc(rep.Redundant, func(p ScriptProfile) bool { return p.Path == humanPath })
	var sugg *HumanSuggestion
	for i, h := range rep.HumanRedundant {
		if h.Path == humanPath {
			sugg = &rep.HumanRedundant[i]
		}
	}
	switch {
	case inRedundant:
		t.Error("human script listed as redundant generated script")
	case inKeep == (sugg != nil):
		t.Errorf("human script must be exactly one of kept (%v) or human-redundant (%v)", inKeep, sugg != nil)
	case sugg != nil:
		if len(sugg.CoveredBy) == 0 || !strings.Contains(sugg.Note, "hand-written") {
			t.Errorf("suggestion = %+v", *sugg)
		}
	}
	for _, k := range rep.Keep {
		if k.Path != humanPath && !k.Generated {
			t.Errorf("%s kept as generated=false", k.Path)
		}
	}
	// Surviving generated scripts keep their tapes.
	txts, _ := filepath.Glob(filepath.Join(dir, "gen", "*.txt"))
	for _, txt := range txts {
		if _, err := os.Stat(strings.TrimSuffix(txt, ".txt") + ".tape"); err != nil {
			t.Errorf("%s lost its tape: %v", txt, err)
		}
	}
	if rep.KeptFeatures != rep.TotalFeatures {
		t.Errorf("kept features = %d, total = %d", rep.KeptFeatures, rep.TotalFeatures)
	}
}

// plantedBug makes add report one too many when the sum is big.
func plantedBug() string {
	return strings.Replace(fixtureMain, `fmt.Println("big", sum)`, `fmt.Println("big", sum+1)`, 1)
}

func TestDistillPlantedBugCaught(t *testing.T) {
	if plantedBug() == fixtureMain {
		t.Fatal("bug not planted")
	}
	good := buildFixture(t)
	buggy := buildFixtureSource(t, plantedBug())
	m := fixtureMachine(good)
	dir := t.TempDir()
	if _, err := Synthesize(m, good, SynthOptions{Seed: 1, Cases: 150, Dir: dir, Write: true}); err != nil {
		t.Fatal(err)
	}
	// Seed deliberate redundant generated scripts (a duplicate with its tape
	// and a strict subset) so ReduceAndDistill actually drops >= 1 redundant
	// script rather than testing a vacuous redundant=0 corpus.
	synthTxts, err := filepath.Glob(filepath.Join(dir, "gen", "*.txt"))
	if err != nil || len(synthTxts) == 0 {
		t.Fatalf("synthesized scripts = %v, err = %v", synthTxts, err)
	}
	dupData, err := os.ReadFile(synthTxts[0])
	if err != nil {
		t.Fatal(err)
	}
	dupTape, err := os.ReadFile(strings.TrimSuffix(synthTxts[0], ".txt") + ".tape")
	if err != nil {
		t.Fatal(err)
	}
	writeCorpus(t, dir, map[string]string{
		"gen/zzz_redundant_dup.txt":     string(dupData),
		"gen/zzz_redundant_dup.tape":    string(dupTape),
		"gen/zzz_redundant_version.txt": genScript("mycli version"),
	})
	caught := func(stage string) int {
		t.Helper()
		txts, _ := filepath.Glob(filepath.Join(dir, "gen", "*.txt"))
		n := 0
		for _, txt := range txts {
			data, err := os.ReadFile(txt)
			if err != nil {
				t.Fatal(err)
			}
			if _, _, err := runScript(context.Background(), good, txt, data); err != nil {
				t.Fatalf("%s: %s fails on the correct program: %v", stage, txt, err)
			}
			if _, _, err := runScript(context.Background(), buggy, txt, data); err != nil {
				n++
			}
		}
		return n
	}
	before := caught("synthesized")
	if before == 0 {
		t.Fatal("synthesized corpus does not catch the planted bug")
	}
	rep, err := ReduceAndDistill(context.Background(), m, good, dir, ReduceOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if len(rep.Redundant) < 1 {
		t.Fatalf("redundant = %d, want >= 1 (kept=%d)", len(rep.Redundant), len(rep.Keep))
	}
	for _, r := range rep.Redundant {
		if _, err := os.Stat(r.Path); !os.IsNotExist(err) {
			t.Errorf("redundant script %s still exists after ReduceAndDistill (err=%v)", r.Path, err)
		}
	}
	after := caught("reduced")
	if after == 0 {
		t.Errorf("reduced corpus (%d scripts) no longer catches the planted bug (%d scripts caught it before)", len(rep.Keep), before)
	}
	t.Logf("kept=%d redundant=%d caught before=%d after=%d", len(rep.Keep), len(rep.Redundant), before, after)
}

func TestSynthesizeIdempotentRegen(t *testing.T) {
	b := buildFixture(t)
	m := fixtureMachine(b)
	dir := t.TempDir()
	opts := SynthOptions{Seed: 1, Cases: 150, Dir: dir, Write: true}
	first, err := Synthesize(m, b, opts)
	if err != nil {
		t.Fatal(err)
	}
	if first.Written != len(first.Scripts) || first.Unchanged != 0 {
		t.Errorf("first run: written=%d unchanged=%d scripts=%d", first.Written, first.Unchanged, len(first.Scripts))
	}
	type state struct {
		data  string
		mtime time.Time
	}
	old := time.Now().Add(-48 * time.Hour).Truncate(time.Second)
	snap := make(map[string]state)
	files, _ := filepath.Glob(filepath.Join(dir, "gen", "*"))
	if len(files) != 2*len(first.Scripts) {
		t.Fatalf("gen has %d files, want %d", len(files), 2*len(first.Scripts))
	}
	for _, f := range files {
		if err := os.Chtimes(f, old, old); err != nil {
			t.Fatal(err)
		}
		data, _ := os.ReadFile(f)
		snap[f] = state{string(data), old}
	}

	second, err := Synthesize(m, b, opts)
	if err != nil {
		t.Fatal(err)
	}
	if second.Written != 0 || second.Unchanged != len(second.Scripts) || len(second.Scripts) != len(first.Scripts) {
		t.Errorf("second run: written=%d unchanged=%d scripts=%d (first %d)", second.Written, second.Unchanged, len(second.Scripts), len(first.Scripts))
	}
	for f, want := range snap {
		data, err := os.ReadFile(f)
		if err != nil {
			t.Fatal(err)
		}
		fi, err := os.Stat(f)
		if err != nil {
			t.Fatal(err)
		}
		if string(data) != want.data || !fi.ModTime().Equal(want.mtime) {
			t.Errorf("%s changed on regeneration", f)
		}
	}
	after, _ := filepath.Glob(filepath.Join(dir, "gen", "*"))
	if len(after) != len(files) {
		t.Errorf("gen has %d files after regeneration, want %d", len(after), len(files))
	}
}

func TestCoversParseTextfmt(t *testing.T) {
	srcDir := t.TempDir()
	src := `package demo

type S struct{}

func (s *S) Run(x int) int {
	if x > 0 {
		return x
	}
	return 0
}

func Helper() int {
	return 42
}
`
	if err := os.WriteFile(filepath.Join(srcDir, "demo.go"), []byte(src), 0o644); err != nil {
		t.Fatal(err)
	}
	profile := []byte("mode: set\n" +
		"example.com/demo/demo.go:12.19,14.2 1 1\n" +
		"example.com/demo/demo.go:5.28,6.12 1 1\n" +
		"example.com/demo/demo.go:6.12,8.3 1 1\n" +
		"example.com/demo/demo.go:9.2,9.10 1 0\n")
	bins := []builtBin{{Bin: Bin{Name: "demo", Pkg: ".", Dir: srcDir}}}
	got := formatCoverComments(profile, bins)
	want := []string{
		"covers: demo.(*S).Run demo.go:L5-L8",
		"covers: demo.Helper demo.go:L12-L14",
	}
	if !slices.Equal(got, want) {
		t.Fatalf("formatCoverComments =\n%v\nwant:\n%v", got, want)
	}
}

func TestCoversCommentsDeterministicAndStockEngine(t *testing.T) {
	b := buildFixture(t)
	script := []byte(genScript(
		"mycli version",
		"stdout 'mycli 1.0'",
		"mycli add 500",
		"stdout 'big 500'",
	))
	ctx := context.Background()

	first, err := AddCoverComments(ctx, b, script)
	if err != nil {
		t.Fatalf("AddCoverComments (1st): %v", err)
	}
	second, err := AddCoverComments(ctx, b, script)
	if err != nil {
		t.Fatalf("AddCoverComments (2nd): %v", err)
	}
	if !bytes.Equal(first, second) {
		t.Fatalf("AddCoverComments not deterministic:\n--- first ---\n%s\n--- second ---\n%s", first, second)
	}
	idempotent, err := AddCoverComments(ctx, b, first)
	if err != nil {
		t.Fatalf("AddCoverComments (idempotent): %v", err)
	}
	if !bytes.Equal(first, idempotent) {
		t.Fatalf("AddCoverComments not idempotent:\n--- first ---\n%s\n--- re-annotated ---\n%s", first, idempotent)
	}
	if !IsGenerated(first) {
		t.Errorf("annotated script lost GeneratedHeader:\n%s", first)
	}

	coversRE := regexp.MustCompile(`^# covers: \S+ \S+:L\d+-L\d+$`)
	var coversLines []string
	for _, line := range strings.Split(string(first), "\n") {
		if strings.HasPrefix(line, "# covers: ") {
			coversLines = append(coversLines, line)
			if !coversRE.MatchString(line) {
				t.Errorf("malformed covers line: %q", line)
			}
		}
	}
	if len(coversLines) == 0 {
		t.Fatalf("no # covers: header lines in:\n%s", first)
	}
	if !slices.ContainsFunc(coversLines, func(l string) bool {
		return strings.Contains(l, "main.main main.go:L")
	}) {
		t.Errorf("covers lines %v missing main.main main.go:L...", coversLines)
	}

	// Batched suite call works with multiple scripts in one covdata textfmt invocation.
	other := []byte(genScript("! mycli fail"))
	suiteCovers, err := CoverComments(ctx, b, script, other)
	if err != nil {
		t.Fatalf("CoverComments suite: %v", err)
	}
	if len(suiteCovers) == 0 {
		t.Fatal("CoverComments suite returned no lines")
	}

	// Annotated script runs cleanly under StockEngine().
	dir := t.TempDir()
	path := filepath.Join(dir, "annotated.txt")
	if err := os.WriteFile(path, first, 0o644); err != nil {
		t.Fatal(err)
	}
	env := []string{"PATH=" + os.Getenv("PATH")}
	rscscripttest.Test(t, ctx, b.StockEngine(), env, path)
}
