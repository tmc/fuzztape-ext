package clitest

import (
	"bufio"
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"math"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"sync"
	"time"

	"golang.org/x/tools/txtar"
	"rsc.io/script"
	rscscripttest "rsc.io/script/scripttest"

	"github.com/tmc/fuzztape"
	"github.com/tmc/fuzztape-ext/clitest/internal/covcounter"
)

// DistillOptions configures [Distill].
type DistillOptions struct {
	Runs int // profiling runs per script; 0 means 2
}

// A ScriptProfile describes one script in a corpus.
type ScriptProfile struct {
	Path       string
	Generated  bool          // the script was written by [Emit]
	Features   int           // blocks and script features stable across all runs
	MedianTime time.Duration // median run time
}

// A HumanSuggestion reports a hand-written script whose features other
// scripts already cover. Distill never changes such a script.
type HumanSuggestion struct {
	Path      string
	CoveredBy []string // kept scripts that share features with it
	Note      string
}

// A DistillReport is the result of [Distill].
type DistillReport struct {
	Keep           []ScriptProfile // scripts that together reach every feature
	Redundant      []ScriptProfile // generated scripts the kept ones make unnecessary
	HumanRedundant []HumanSuggestion
	TotalFeatures  int // features reached by any script
	KeptFeatures   int // features reached by the kept scripts
}

// profile is a script with the features it reaches.
type profile struct {
	ScriptProfile
	data  []byte
	feats map[string]struct{}
}

// Distill chooses a smallest, fastest-first subset of the scripts in dir and
// dir/gen (files named *.txt) that reaches every feature the whole corpus
// reaches.
//
// A feature is a coverage block or a script feature of the form
// "cmd:name:exit=N", reached in each of opts.Runs runs of a script in a fresh
// $WORK directory. Scripts are chosen greedily by new features per second of
// median run time.
//
// Distill reads and runs scripts but never modifies the corpus. A
// hand-written script, one that [IsGenerated] rejects, that is not needed is
// listed in HumanRedundant instead of Redundant: its assertions may catch
// bugs that coverage does not show.
func Distill(ctx context.Context, b *Binaries, dir string, opts DistillOptions) (*DistillReport, error) {
	rep, _, err := distill(ctx, b, dir, opts)
	return rep, err
}

func distill(ctx context.Context, b *Binaries, dir string, opts DistillOptions) (*DistillReport, []*profile, error) {
	runs := opts.Runs
	if runs <= 0 {
		runs = 2
	}
	paths, err := corpusPaths(dir)
	if err != nil {
		return nil, nil, err
	}
	var profs []*profile
	total := make(map[string]struct{})
	for _, path := range paths {
		data, err := os.ReadFile(path)
		if err != nil {
			return nil, nil, err
		}
		p, err := profileScript(ctx, b, path, data, runs)
		if err != nil {
			return nil, nil, err
		}
		for f := range p.feats {
			total[f] = struct{}{}
		}
		profs = append(profs, p)
	}

	// Greedy weighted set cover.
	covered := make(map[string]struct{})
	selected := make([]bool, len(profs))
	var order []int
	for {
		best, bestScore := -1, 0.0
		for i, p := range profs {
			if selected[i] {
				continue
			}
			gain := gainOf(p.feats, covered)
			if gain == 0 {
				continue
			}
			score := float64(gain) / math.Max(p.MedianTime.Seconds(), 0.001)
			if best < 0 || better(score, p, bestScore, profs[best]) {
				best, bestScore = i, score
			}
		}
		if best < 0 {
			break
		}
		selected[best] = true
		order = append(order, best)
		for f := range profs[best].feats {
			covered[f] = struct{}{}
		}
	}

	// Drop picks that later picks made unnecessary, generated ones first.
	count := make(map[string]int)
	for _, i := range order {
		for f := range profs[i].feats {
			count[f]++
		}
	}
	for _, wantGenerated := range []bool{true, false} {
		for _, i := range order {
			if !selected[i] || profs[i].Generated != wantGenerated {
				continue
			}
			needed := false
			for f := range profs[i].feats {
				if count[f] == 1 {
					needed = true
					break
				}
			}
			if needed {
				continue
			}
			selected[i] = false
			for f := range profs[i].feats {
				count[f]--
			}
		}
	}

	rep := &DistillReport{TotalFeatures: len(total), KeptFeatures: len(covered)}
	var kept []*profile
	for i, p := range profs {
		switch {
		case selected[i]:
			rep.Keep = append(rep.Keep, p.ScriptProfile)
			kept = append(kept, p)
		case p.Generated:
			rep.Redundant = append(rep.Redundant, p.ScriptProfile)
		}
	}
	for i, p := range profs {
		if selected[i] || p.Generated {
			continue
		}
		var by []string
		for _, k := range kept {
			if gainOf(p.feats, complement(p.feats, k.feats)) > 0 {
				by = append(by, k.Path)
			}
		}
		note := "hand-written script: reported only, never changed; its assertions need a mutant-kill check, not just coverage"
		if len(p.feats) == 0 {
			note = "hand-written script reaches no features; " + note
		}
		rep.HumanRedundant = append(rep.HumanRedundant, HumanSuggestion{Path: p.Path, CoveredBy: by, Note: note})
	}
	return rep, kept, nil
}

// complement returns the features of all that are not in sub.
func complement(all, sub map[string]struct{}) map[string]struct{} {
	out := make(map[string]struct{})
	for f := range all {
		if _, ok := sub[f]; !ok {
			out[f] = struct{}{}
		}
	}
	return out
}

// gainOf returns the number of features not in covered.
func gainOf(feats, covered map[string]struct{}) int {
	n := 0
	for f := range feats {
		if _, ok := covered[f]; !ok {
			n++
		}
	}
	return n
}

// better reports whether candidate p with score beats the current best.
func better(score float64, p *profile, bestScore float64, best *profile) bool {
	if score != bestScore {
		return score > bestScore
	}
	if p.MedianTime != best.MedianTime {
		return p.MedianTime < best.MedianTime
	}
	return p.Path < best.Path
}

// corpusPaths returns the *.txt files of dir and dir/gen, sorted.
func corpusPaths(dir string) ([]string, error) {
	var paths []string
	for _, d := range []string{dir, filepath.Join(dir, "gen")} {
		m, err := filepath.Glob(filepath.Join(d, "*.txt"))
		if err != nil {
			return nil, err
		}
		paths = append(paths, m...)
	}
	sort.Strings(paths)
	return slices.Compact(paths), nil
}

// profileScript runs data runs times and returns the features common to all
// runs and the median run time.
func profileScript(ctx context.Context, b *Binaries, path string, data []byte, runs int) (*profile, error) {
	p := &profile{ScriptProfile: ScriptProfile{Path: path, Generated: IsGenerated(data)}, data: data}
	var times []time.Duration
	for i := range runs {
		feats, d, err := runScript(ctx, b, path, data)
		if err != nil {
			return nil, fmt.Errorf("scripttest: profile %s: %w", path, err)
		}
		times = append(times, d)
		if i == 0 {
			p.feats = feats
			continue
		}
		for f := range p.feats {
			if _, ok := feats[f]; !ok {
				delete(p.feats, f)
			}
		}
	}
	slices.Sort(times)
	p.MedianTime = times[len(times)/2]
	p.Features = len(p.feats)
	return p, nil
}

// featureCmd records the exit status of the program it wraps.
type featureCmd struct {
	inner script.Cmd
	name  string
	mu    *sync.Mutex
	feats map[string]struct{}
}

func (c *featureCmd) Usage() *script.CmdUsage { return c.inner.Usage() }

func (c *featureCmd) Run(s *script.State, args ...string) (script.WaitFunc, error) {
	wait, err := c.inner.Run(s, args...)
	if err != nil || wait == nil {
		return wait, err
	}
	return func(s *script.State) (string, string, error) {
		stdout, stderr, err := wait(s)
		exit := 0
		var ee *exec.ExitError
		switch {
		case err == nil:
		case errors.As(err, &ee):
			exit = ee.ExitCode()
		default:
			exit = -1
		}
		c.mu.Lock()
		c.feats[fmt.Sprintf("cmd:%s:exit=%d", c.name, exit)] = struct{}{}
		c.mu.Unlock()
		return stdout, stderr, err
	}, nil
}

// runScript runs the txtar script data once in a fresh $WORK directory and
// returns the features it reached and how long it took.
func runScript(ctx context.Context, b *Binaries, name string, data []byte) (map[string]struct{}, time.Duration, error) {
	work, err := os.MkdirTemp("", "scripttest-distill-*")
	if err != nil {
		return nil, 0, err
	}
	defer os.RemoveAll(work)
	if real, err := filepath.EvalSymlinks(work); err == nil {
		work = real
	}
	if err := os.Mkdir(filepath.Join(work, "tmp"), 0o755); err != nil {
		return nil, 0, err
	}
	ar := txtar.Parse(data)
	for _, f := range ar.Files {
		if !filepath.IsLocal(f.Name) {
			return nil, 0, fmt.Errorf("file %q is not a local path", f.Name)
		}
		path := filepath.Join(work, f.Name)
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			return nil, 0, err
		}
		if err := os.WriteFile(path, f.Data, 0o644); err != nil {
			return nil, 0, err
		}
	}

	feats := make(map[string]struct{})
	mu := new(sync.Mutex)
	eng := &script.Engine{
		Cmds:  rscscripttest.DefaultCmds(),
		Conds: rscscripttest.DefaultConds(),
	}
	b.Install(eng)
	for _, bb := range b.bins {
		eng.Cmds[bb.Name] = &featureCmd{inner: eng.Cmds[bb.Name], name: bb.Name, mu: mu, feats: feats}
	}
	env := []string{
		"PATH=" + os.Getenv("PATH"),
		"HOME=" + work,
		"WORK=" + work,
		"TMPDIR=" + filepath.Join(work, "tmp"),
	}
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	st, err := script.NewState(ctx, work, env)
	if err != nil {
		return nil, 0, err
	}
	var execErr error
	var blocks *covcounter.BitSet
	start := time.Now()
	rec := b.Record(func() {
		execErr = eng.Execute(st, name, bufio.NewReader(bytes.NewReader(ar.Comment)), io.Discard)
		st.CloseAndWait(io.Discard)
	})
	elapsed := time.Since(start)
	if execErr != nil {
		return nil, 0, execErr
	}
	blocks = rec.Blocks
	for id := range uint32(b.universe.Len()) {
		if blocks.Has(id) {
			feats[fmt.Sprintf("b:%d", id)] = struct{}{}
		}
	}
	return feats, elapsed, nil
}

// ReduceOptions configures [ReduceAndDistill].
type ReduceOptions struct {
	Runs          int // profiling runs per script; 0 means 2
	ShrinkBudget  int // executions per shrink; 0 means the [fuzztape.Machine.Minimize] default
	CleanupBudget int // executions per [CleanupTape]; 0 means 200
	MaxRounds     int // most distill and shrink rounds; 0 means 3
}

// ReduceAndDistill alternates [Distill] with shrinking until nothing
// changes or opts.MaxRounds rounds have run.
//
// Each round deletes the generated scripts, and their sibling .tape files,
// that Distill finds redundant. It then shrinks the tape beside each kept
// generated script (the path with .txt replaced by .tape) with
// [fuzztape.Machine.Minimize] and [CleanupTape] while the script keeps the
// features no other kept script reaches, re-emits the script with [Emit] and
// rewrites both files with [WriteIfChanged]. A script whose tape shrank is
// renamed when the derived name is free. Hand-written scripts and
// generated scripts without a tape are never changed or deleted.
//
// The returned report describes the corpus after the last round, with
// Redundant listing all generated scripts removed across rounds.
func ReduceAndDistill[S any](ctx context.Context, m fuzztape.Machine[S], b *Binaries, dir string, opts ReduceOptions) (*DistillReport, error) {
	rounds := opts.MaxRounds
	if rounds <= 0 {
		rounds = 3
	}
	cleanup := opts.CleanupBudget
	if cleanup <= 0 {
		cleanup = 200
	}
	dopts := DistillOptions{Runs: opts.Runs}
	var removed []ScriptProfile
	for round := 0; ; round++ {
		rep, kept, err := distill(ctx, b, dir, dopts)
		if err != nil {
			return nil, err
		}
		if round == rounds {
			rep.Redundant = append(removed, rep.Redundant...)
			return rep, nil
		}
		changed := false
		for _, r := range rep.Redundant {
			if err := removeScript(r.Path); err != nil {
				return nil, err
			}
			removed = append(removed, r)
			changed = true
		}

		// Features only one kept script reaches.
		count := make(map[string]int)
		for _, p := range kept {
			for f := range p.feats {
				count[f]++
			}
		}
		for _, p := range kept {
			if !p.Generated {
				continue
			}
			tapePath := strings.TrimSuffix(p.Path, ".txt") + ".tape"
			tape, err := os.ReadFile(tapePath)
			if err != nil {
				continue
			}
			unique := make(map[string]struct{})
			for f := range p.feats {
				if count[f] == 1 {
					unique[f] = struct{}{}
				}
			}
			ok, err := reduceOne(m, b, p, tapePath, tape, unique, opts.ShrinkBudget, cleanup, opts.Runs)
			if err != nil {
				return nil, err
			}
			changed = changed || ok
		}
		if !changed {
			rep.Redundant = removed
			return rep, nil
		}
	}
}

// reduceOne shrinks the tape of p and rewrites its files. It reports whether
// the tape changed.
func reduceOne[S any](m fuzztape.Machine[S], b *Binaries, p *profile, tapePath string, tape []byte, unique map[string]struct{}, shrinkBudget, cleanupBudget, runs int) (bool, error) {
	if runs <= 0 {
		runs = 2
	}
	blocks := new(covcounter.BitSet)
	var cmds []string
	for f := range unique {
		var id uint32
		if _, err := fmt.Sscanf(f, "b:%d", &id); err == nil && strings.HasPrefix(f, "b:") {
			blocks.Add(id)
		} else {
			cmds = append(cmds, f)
		}
	}
	reaches := func(r *Recording) bool {
		if !r.Blocks.Contains(blocks) {
			return false
		}
		for _, c := range cmds {
			found := false
			for _, st := range r.Steps {
				if fmt.Sprintf("cmd:%s:exit=%d", st.Args[0], st.Exit) == c {
					found = true
					break
				}
			}
			if !found {
				return false
			}
		}
		return true
	}
	cand := shrinkWhile(m, b, tape, shrinkBudget, cleanupBudget, reaches, func(s *covcounter.BitSet) bool { return s.Contains(blocks) })
	if slices.Equal(cand, tape) || len(cand) > len(tape) ||
		len(cand) == len(tape) && ReadabilityScore(cand) <= ReadabilityScore(tape) {
		return false, nil
	}
	var comments []string
	if h := regenerateHint(p.data); h != "" {
		comments = append(comments, "Regenerate: "+h)
	}
	comments = append(comments, fmt.Sprintf("covers %d unique features", len(unique)))
	text, err := Emit(m, b, cand, comments...)
	if err != nil {
		return false, nil // keep the old files
	}
	np, err := profileScript(context.Background(), b, p.Path, text, runs)
	if err != nil || gainOf(unique, np.feats) > 0 {
		return false, nil
	}
	path := p.Path
	if name := scriptName(tapeSteps(m, b, cand), cand); name != "" {
		alt := filepath.Join(filepath.Dir(p.Path), name+".txt")
		if _, err := os.Stat(alt); alt != p.Path && os.IsNotExist(err) {
			path = alt
		}
	}
	if _, err := WriteIfChanged(path, text); err != nil {
		return false, err
	}
	if _, err := WriteIfChanged(strings.TrimSuffix(path, ".txt")+".tape", cand); err != nil {
		return false, err
	}
	if path != p.Path {
		if err := removeScript(p.Path); err != nil {
			return false, err
		}
	}
	return true, nil
}

// regenerateHint returns the text of the "# Regenerate: " line of a script.
func regenerateHint(data []byte) string {
	for _, line := range strings.Split(string(data), "\n") {
		if !strings.HasPrefix(line, "#") {
			break
		}
		if h, ok := strings.CutPrefix(line, "# Regenerate: "); ok {
			return strings.TrimSuffix(h, "\r")
		}
	}
	return ""
}

// removeScript deletes a generated script and its sibling tape.
func removeScript(path string) error {
	if err := os.Remove(path); err != nil {
		return err
	}
	if err := os.Remove(strings.TrimSuffix(path, ".txt") + ".tape"); err != nil && !os.IsNotExist(err) {
		return err
	}
	return nil
}
