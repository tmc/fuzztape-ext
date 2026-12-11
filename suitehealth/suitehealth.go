package suitehealth

import (
	"bufio"
	"bytes"
	"context"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"
)

// DefaultRuns is the default number of repeated runs per test for flake checks.
const DefaultRuns = 3

// ReportOnlyNote is attached to every Report and formatted summary to make
// explicit that coverage overlap alone never justifies deleting a test.
const ReportOnlyNote = "coverage overlap is informational only; mutant-kill evidence is required for any deletion decision (never from coverage alone)"

// BlockKey identifies one instrumented basic block in a Go coverprofile.
type BlockKey struct {
	File      string `json:"file"`
	StartLine int    `json:"start_line"`
	StartCol  int    `json:"start_col"`
	EndLine   int    `json:"end_line"`
	EndCol    int    `json:"end_col"`
	NumStmt   int    `json:"num_stmt"`
}

func (b BlockKey) String() string {
	return fmt.Sprintf("%s:%d.%d,%d.%d %d", b.File, b.StartLine, b.StartCol, b.EndLine, b.EndCol, b.NumStmt)
}

func blockLess(a, b BlockKey) bool {
	if a.File != b.File {
		return a.File < b.File
	}
	if a.StartLine != b.StartLine {
		return a.StartLine < b.StartLine
	}
	if a.StartCol != b.StartCol {
		return a.StartCol < b.StartCol
	}
	if a.EndLine != b.EndLine {
		return a.EndLine < b.EndLine
	}
	return a.EndCol < b.EndCol
}

// Profile holds parsed coverage counts for a single run.
type Profile struct {
	Mode   string
	Blocks map[BlockKey]int
}

// TestRun records the parsed coverprofiles from repeated runs of one test.
type TestRun struct {
	Name         string
	Profiles     []*Profile
	RunDurations []time.Duration
}

// TestStats summarizes one test's coverage blocks and stability.
type TestStats struct {
	Name          string          `json:"name"`
	CoveredBlocks int             `json:"covered_blocks"`
	UniqueBlocks  int             `json:"unique_blocks"`
	UniqueStmts   int             `json:"unique_stmts"`
	OverlapBlocks int             `json:"overlap_blocks"`
	Flaky         bool            `json:"flaky"`
	FlakyBlocks   []BlockKey      `json:"flaky_blocks,omitempty"`
	RunDurations  []time.Duration `json:"run_durations,omitempty"`
}

// Report aggregates suite-level health metrics for one package.
type Report struct {
	Pkg              string        `json:"pkg"`
	Mode             string        `json:"mode"`
	Runs             int           `json:"runs"`
	BaseRef          string        `json:"base_ref,omitempty"`
	RunPattern       string        `json:"run_pattern,omitempty"`
	CompileTime      time.Duration `json:"compile_time"`
	TotalTime        time.Duration `json:"total_time"`
	TotalBlocks      int           `json:"total_blocks"`
	CoveredBlocks    int           `json:"covered_blocks"`
	Tests            []TestStats   `json:"tests"`
	OverlapOnlyCount int           `json:"overlap_only_count"`
	FlakyCount       int           `json:"flaky_count"`
	UncoveredBlocks  []BlockKey    `json:"uncovered_blocks,omitempty"`
	Note             string        `json:"note"`
}

// Options configures CheckPackage.
type Options struct {
	Dir         string
	Runs        int
	RunPattern  string
	ChangedBase string
}

// ParseProfile parses a Go coverprofile produced by -coverprofile.
func ParseProfile(r io.Reader) (*Profile, error) {
	sc := bufio.NewScanner(r)
	sc.Buffer(make([]byte, 0, 64*1024), 4*1024*1024)

	p := &Profile{Blocks: make(map[BlockKey]int)}
	lineNo := 0
	for sc.Scan() {
		lineNo++
		line := strings.TrimSpace(sc.Text())
		if line == "" {
			continue
		}
		if lineNo == 1 {
			mode, ok := strings.CutPrefix(line, "mode: ")
			if !ok {
				return nil, fmt.Errorf("parse coverprofile: line 1 missing mode header: %q", line)
			}
			p.Mode = strings.TrimSpace(mode)
			continue
		}
		fields := strings.Fields(line)
		if len(fields) != 3 {
			return nil, fmt.Errorf("parse coverprofile: line %d: expected 3 fields, got %d (%q)", lineNo, len(fields), line)
		}
		loc, stmtStr, cntStr := fields[0], fields[1], fields[2]
		colon := strings.LastIndexByte(loc, ':')
		if colon < 0 {
			return nil, fmt.Errorf("parse coverprofile: line %d: missing colon in %q", lineNo, loc)
		}
		file := loc[:colon]
		span := loc[colon+1:]
		startStr, endStr, ok := strings.Cut(span, ",")
		if !ok {
			return nil, fmt.Errorf("parse coverprofile: line %d: missing comma in %q", lineNo, span)
		}
		sl, scCol, err := parseLineCol(startStr)
		if err != nil {
			return nil, fmt.Errorf("parse coverprofile: line %d: %w", lineNo, err)
		}
		el, ecCol, err := parseLineCol(endStr)
		if err != nil {
			return nil, fmt.Errorf("parse coverprofile: line %d: %w", lineNo, err)
		}
		numStmt, err := strconv.Atoi(stmtStr)
		if err != nil {
			return nil, fmt.Errorf("parse coverprofile: line %d: numStmt: %w", lineNo, err)
		}
		cnt, err := strconv.Atoi(cntStr)
		if err != nil {
			return nil, fmt.Errorf("parse coverprofile: line %d: count: %w", lineNo, err)
		}
		bk := BlockKey{
			File:      file,
			StartLine: sl,
			StartCol:  scCol,
			EndLine:   el,
			EndCol:    ecCol,
			NumStmt:   numStmt,
		}
		p.Blocks[bk] += cnt
	}
	if err := sc.Err(); err != nil {
		return nil, fmt.Errorf("parse coverprofile: %w", err)
	}
	if p.Mode == "" {
		return nil, fmt.Errorf("parse coverprofile: empty profile")
	}
	return p, nil
}

func parseLineCol(s string) (int, int, error) {
	lStr, cStr, ok := strings.Cut(s, ".")
	if !ok {
		return 0, 0, fmt.Errorf("invalid line.col %q", s)
	}
	l, err := strconv.Atoi(lStr)
	if err != nil {
		return 0, 0, err
	}
	c, err := strconv.Atoi(cStr)
	if err != nil {
		return 0, 0, err
	}
	return l, c, nil
}

// Analyze computes per-test covered blocks, unique blocks, overlap blocks, and
// binary block-set flake metrics across repeated runs.
func Analyze(pkg string, runs []TestRun) *Report {
	rep := &Report{
		Pkg:  pkg,
		Mode: "set",
		Note: ReportOnlyNote,
	}
	if len(runs) > 0 {
		rep.Runs = len(runs[0].Profiles)
	}

	allBlocks := make(map[BlockKey]struct{})
	testUnions := make([]map[BlockKey]struct{}, len(runs))
	coverCount := make(map[BlockKey]int)

	for i, tr := range runs {
		u := make(map[BlockKey]struct{})
		for _, p := range tr.Profiles {
			if p == nil {
				continue
			}
			for b, c := range p.Blocks {
				allBlocks[b] = struct{}{}
				if c > 0 {
					u[b] = struct{}{}
				}
			}
		}
		testUnions[i] = u
		for b := range u {
			coverCount[b]++
		}
	}

	rep.TotalBlocks = len(allBlocks)
	rep.CoveredBlocks = len(coverCount)

	for b := range allBlocks {
		if coverCount[b] == 0 {
			rep.UncoveredBlocks = append(rep.UncoveredBlocks, b)
		}
	}
	sort.Slice(rep.UncoveredBlocks, func(i, j int) bool {
		return blockLess(rep.UncoveredBlocks[i], rep.UncoveredBlocks[j])
	})

	rep.Tests = make([]TestStats, len(runs))
	for i, tr := range runs {
		ts := TestStats{
			Name:          tr.Name,
			CoveredBlocks: len(testUnions[i]),
			RunDurations:  tr.RunDurations,
		}
		for b := range testUnions[i] {
			if coverCount[b] == 1 {
				ts.UniqueBlocks++
				ts.UniqueStmts += b.NumStmt
			}
		}
		ts.OverlapBlocks = ts.CoveredBlocks - ts.UniqueBlocks
		if ts.UniqueBlocks == 0 {
			rep.OverlapOnlyCount++
		}

		// Compare repeated runs for binary block-set nondeterminism.
		if len(tr.Profiles) >= 2 {
			var flaky []BlockKey
			for b := range allBlocks {
				firstHit := tr.Profiles[0] != nil && tr.Profiles[0].Blocks[b] > 0
				for r := 1; r < len(tr.Profiles); r++ {
					hit := tr.Profiles[r] != nil && tr.Profiles[r].Blocks[b] > 0
					if hit != firstHit {
						flaky = append(flaky, b)
						break
					}
				}
			}
			if len(flaky) > 0 {
				sort.Slice(flaky, func(a, b int) bool { return blockLess(flaky[a], flaky[b]) })
				ts.Flaky = true
				ts.FlakyBlocks = flaky
				rep.FlakyCount++
			}
		}

		rep.Tests[i] = ts
	}

	return rep
}

// CheckPackage compiles pkg's test binary once with -covermode=set and runs
// each selected test opts.Runs times (default DefaultRuns).
func CheckPackage(ctx context.Context, pkg string, opts Options) (*Report, error) {
	if opts.Dir == "" {
		opts.Dir = "."
	}
	if opts.Runs < 1 {
		opts.Runs = DefaultRuns
	}
	var runRe *regexp.Regexp
	if opts.RunPattern != "" {
		var err error
		runRe, err = regexp.Compile(opts.RunPattern)
		if err != nil {
			return nil, fmt.Errorf("invalid -run pattern %q: %w", opts.RunPattern, err)
		}
	}

	totalStart := time.Now()

	pkgDir, err := resolvePkgDir(ctx, opts.Dir, pkg)
	if err != nil {
		return nil, err
	}

	var changedAll bool
	var changedNames map[string]bool
	if opts.ChangedBase != "" {
		changedAll, changedNames, err = ChangedTests(ctx, pkgDir, opts.ChangedBase)
		if err != nil {
			return nil, err
		}
		if !changedAll && len(changedNames) == 0 {
			rep := Analyze(pkg, nil)
			rep.Mode = "set"
			rep.Runs = opts.Runs
			rep.BaseRef = opts.ChangedBase
			rep.RunPattern = opts.RunPattern
			rep.TotalTime = time.Since(totalStart)
			return rep, nil
		}
	}

	tmpDir, err := os.MkdirTemp("", "suitehealth-*")
	if err != nil {
		return nil, err
	}
	defer os.RemoveAll(tmpDir)

	binPath := filepath.Join(tmpDir, "pkg.test")
	compileStart := time.Now()
	buildCmd := exec.CommandContext(ctx, "go", "test", "-c", "-cover", "-covermode=set", "-o", binPath, pkg)
	buildCmd.Dir = opts.Dir
	buildCmd.Env = append(os.Environ(), "GOTOOLCHAIN=local", "GOPROXY=off")
	if out, err := buildCmd.CombinedOutput(); err != nil {
		return nil, fmt.Errorf("compile %s: %w\n%s", pkg, err, out)
	}
	compileTime := time.Since(compileStart)

	if _, err := os.Stat(binPath); os.IsNotExist(err) {
		// Package has no test files.
		rep := Analyze(pkg, nil)
		rep.Mode = "set"
		rep.Runs = opts.Runs
		rep.BaseRef = opts.ChangedBase
		rep.RunPattern = opts.RunPattern
		rep.CompileTime = compileTime
		rep.TotalTime = time.Since(totalStart)
		return rep, nil
	}

	listCmd := exec.CommandContext(ctx, binPath, "-test.list", ".")
	listCmd.Dir = pkgDir
	listOut, err := listCmd.CombinedOutput()
	if err != nil {
		return nil, fmt.Errorf("list tests %s: %w\n%s", pkg, err, listOut)
	}

	var testNames []string
	sc := bufio.NewScanner(bytes.NewReader(listOut))
	for sc.Scan() {
		name := strings.TrimSpace(sc.Text())
		if !strings.HasPrefix(name, "Test") && !strings.HasPrefix(name, "Example") {
			continue
		}
		if opts.ChangedBase != "" && !changedAll && !changedNames[name] {
			continue
		}
		if runRe != nil && !runRe.MatchString(name) {
			continue
		}
		testNames = append(testNames, name)
	}
	sort.Strings(testNames)

	testRuns := make([]TestRun, 0, len(testNames))
	for i, name := range testNames {
		tr := TestRun{
			Name:         name,
			Profiles:     make([]*Profile, 0, opts.Runs),
			RunDurations: make([]time.Duration, 0, opts.Runs),
		}
		pat := "^" + regexp.QuoteMeta(name) + "$"
		for r := 0; r < opts.Runs; r++ {
			covPath := filepath.Join(tmpDir, fmt.Sprintf("t_%d_%d.cov", i, r))
			t0 := time.Now()
			runCmd := exec.CommandContext(ctx, binPath, "-test.run="+pat, "-test.coverprofile="+covPath)
			runCmd.Dir = pkgDir
			if out, err := runCmd.CombinedOutput(); err != nil {
				return nil, fmt.Errorf("run %s %s (run %d): %w\n%s", pkg, name, r, err, out)
			}
			tr.RunDurations = append(tr.RunDurations, time.Since(t0))
			prof, err := parseProfileFile(covPath)
			if err != nil {
				return nil, fmt.Errorf("parse %s %s (run %d): %w", pkg, name, r, err)
			}
			tr.Profiles = append(tr.Profiles, prof)
		}
		testRuns = append(testRuns, tr)
	}

	rep := Analyze(pkg, testRuns)
	rep.Mode = "set"
	rep.Runs = opts.Runs
	rep.BaseRef = opts.ChangedBase
	rep.RunPattern = opts.RunPattern
	rep.CompileTime = compileTime
	rep.TotalTime = time.Since(totalStart)
	return rep, nil
}

// FormatReport writes a report-only human-readable summary of rep to w.
func FormatReport(w io.Writer, rep *Report) error {
	if _, err := fmt.Fprintf(w, "health %s (mode=%s runs=%d tests=%d flaky=%d overlap_only=%d blocks=%d/%d)\n",
		rep.Pkg, rep.Mode, rep.Runs, len(rep.Tests), rep.FlakyCount, rep.OverlapOnlyCount, rep.CoveredBlocks, rep.TotalBlocks); err != nil {
		return err
	}
	if rep.BaseRef != "" {
		if _, err := fmt.Fprintf(w, "changed_base: %s\n", rep.BaseRef); err != nil {
			return err
		}
	}
	if rep.RunPattern != "" {
		if _, err := fmt.Fprintf(w, "run_filter: %s\n", rep.RunPattern); err != nil {
			return err
		}
	}
	if len(rep.Tests) == 0 {
		if _, err := fmt.Fprintln(w, "no matching tests"); err != nil {
			return err
		}
	} else {
		if _, err := fmt.Fprintf(w, "%-36s %8s %8s %8s %6s\n", "TEST", "COVERED", "UNIQUE", "OVERLAP", "FLAKY"); err != nil {
			return err
		}
		for _, ts := range rep.Tests {
			flakyStr := "no"
			if ts.Flaky {
				flakyStr = fmt.Sprintf("yes(%d)", len(ts.FlakyBlocks))
			}
			if _, err := fmt.Fprintf(w, "%-36s %8d %8d %8d %6s\n",
				ts.Name, ts.CoveredBlocks, ts.UniqueBlocks, ts.OverlapBlocks, flakyStr); err != nil {
				return err
			}
		}
		if rep.FlakyCount > 0 {
			if _, err := fmt.Fprintln(w, "flaky_blocks:"); err != nil {
				return err
			}
			for _, ts := range rep.Tests {
				if !ts.Flaky {
					continue
				}
				for _, b := range ts.FlakyBlocks {
					if _, err := fmt.Fprintf(w, "  %s: %s\n", ts.Name, b); err != nil {
						return err
					}
				}
			}
		}
	}
	note := rep.Note
	if note == "" {
		note = ReportOnlyNote
	}
	_, err := fmt.Fprintf(w, "note: %s\n", note)
	return err
}

func resolvePkgDir(ctx context.Context, dir, pkg string) (string, error) {
	cmd := exec.CommandContext(ctx, "go", "list", "-f", "{{.Dir}}", pkg)
	cmd.Dir = dir
	cmd.Env = append(os.Environ(), "GOTOOLCHAIN=local", "GOPROXY=off")
	out, err := cmd.CombinedOutput()
	if err != nil {
		return "", fmt.Errorf("go list %s: %w\n%s", pkg, err, out)
	}
	return strings.TrimSpace(string(out)), nil
}

func parseProfileFile(path string) (*Profile, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	return ParseProfile(f)
}
