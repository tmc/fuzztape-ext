package clitest

import (
	"fmt"
	"math/rand/v2"
	"os"
	"path/filepath"
	"slices"

	"github.com/tmc/fuzztape"
	"github.com/tmc/fuzztape-ext/clitest/internal/covcounter"
	"github.com/tmc/fuzztape-ext/clitest/internal/scriptemit"
)

// SynthOptions configures [Synthesize].
type SynthOptions struct {
	Seed         int64  // seed for tape generation
	Cases        int    // tapes to try; 0 means 200
	ShrinkBudget int    // executions per tape shrink; 0 means the default (200)
	Dir          string // directory for written scripts
	Write        bool   // write the scripts to Dir
	// Logf, if non-nil (for example t.Logf), receives [Suite.RegenSummary]
	// when Write is true. Provisional.
	Logf func(format string, args ...any)
}

// A SynthScript is one synthesized script and the tape it came from.
type SynthScript struct {
	Name    string // file name without extension
	Tape    []byte // shrunk tape
	Text    []byte // txtar script
	Blocks  int    // blocks assigned to this script
	OrigLen int    // length of the tape before shrinking
}

// A Suite is the result of [Synthesize].
type Suite struct {
	Scripts     []SynthScript
	TotalBlocks int // stable blocks reached by any explored tape
	Written     int // scripts whose files were created or changed by Write
	Unchanged   int // scripts whose files already held the same bytes
}

// RegenSummary returns a one-line summary of the files written by [Synthesize]
// in the form "<unchanged> unchanged, <rewritten> rewritten". Provisional.
func (s *Suite) RegenSummary() string {
	if s == nil {
		return "0 unchanged, 0 rewritten"
	}
	return fmt.Sprintf("%d unchanged, %d rewritten", s.Unchanged, s.Written)
}

type archived struct {
	tape   []byte
	blocks *covcounter.BitSet // stable blocks
	ops    int
}

// measure executes tape once and reports the blocks it ran.
func measure[S any](m fuzztape.Machine[S], b *Binaries, tape []byte) (blocks *covcounter.BitSet, ops int, ok bool) {
	var res fuzztape.Result
	rec := b.Record(func() { res = m.Exec(tape) })
	if res.Failure != nil || rec.Err != nil || len(rec.Steps) == 0 {
		return nil, 0, false
	}
	return rec.Blocks, len(res.Records), true
}

// stableBlocks returns the blocks tape reaches in two executions.
func stableBlocks[S any](m fuzztape.Machine[S], b *Binaries, tape []byte) (*covcounter.BitSet, int, bool) {
	b1, ops, ok := measure(m, b, tape)
	if !ok {
		return nil, 0, false
	}
	b2, _, ok := measure(m, b, tape)
	if !ok {
		return nil, 0, false
	}
	return b1.Intersect(b2), ops, true
}

// Synthesize explores m and returns scripts that together reach every block
// the exploration reached stably.
//
// It executes seeded random tapes and mutations of the tapes it kept, and
// keeps a tape if two executions agree that it reaches a block no earlier tape
// did. It then selects tapes greedily by new blocks per op, shortest tape on
// ties, assigns each selected tape the blocks it was first to cover, shrinks
// shrinks it while those blocks stay covered, and
// emits it with [Emit]. If opts.Write is set and opts.Dir is not empty, the
// scripts are written with [WriteIfChanged] to opts.Dir/gen/name.txt, each
// beside its tape in name.tape; the tape is not part of the script. Each tape
// is also tidied with [CleanupTape].
func Synthesize[S any](m fuzztape.Machine[S], b *Binaries, opts SynthOptions) (*Suite, error) {
	cases := opts.Cases
	if cases <= 0 {
		cases = 200
	}
	rng := rand.New(rand.NewPCG(uint64(opts.Seed), 0x9e3779b97f4a7c15))

	var archive []archived
	covered := new(covcounter.BitSet)
	for range cases {
		tape := nextTape(rng, archive)
		blocks, ops, ok := measure(m, b, tape)
		if !ok || blocks.Diff(covered) == 0 {
			continue
		}
		stable, _, ok := stableBlocks(m, b, tape)
		if !ok || stable.Diff(covered) == 0 {
			continue
		}
		archive = append(archive, archived{tape, stable, ops})
		covered.Union(stable)
	}
	suite := &Suite{TotalBlocks: covered.Count()}

	// Greedy set cover.
	type pick struct {
		a        archived
		assigned *covcounter.BitSet
	}
	var picks []pick
	have := new(covcounter.BitSet)
	used := make([]bool, len(archive))
	for {
		best, bestNew := -1, 0
		for i, a := range archive {
			if used[i] {
				continue
			}
			n := a.blocks.Diff(have)
			if n == 0 {
				continue
			}
			if best < 0 {
				best, bestNew = i, n
				continue
			}
			// Compare n/ops against bestNew/bestOps without division.
			l, r := n*max(archive[best].ops, 1), bestNew*max(a.ops, 1)
			if l > r || l == r && len(a.tape) < len(archive[best].tape) {
				best, bestNew = i, n
			}
		}
		if best < 0 {
			break
		}
		used[best] = true
		assigned := archive[best].blocks.Clone()
		assigned = b.subtract(assigned, have)
		have.Union(archive[best].blocks)
		picks = append(picks, pick{archive[best], assigned})
	}

	used2 := make(map[string]bool)
	for i, p := range picks {
		tape := p.a.tape
		shrunk := shrink(m, b, tape, p.assigned, opts.ShrinkBudget)
		text, err := Emit(m, b, shrunk, CharacterizationNote, fmt.Sprintf("covers %d blocks", p.assigned.Count()))
		if err != nil && !slices.Equal(shrunk, tape) {
			shrunk = tape
			text, err = Emit(m, b, shrunk, CharacterizationNote, fmt.Sprintf("covers %d blocks", p.assigned.Count()))
		}
		if err != nil {
			return nil, fmt.Errorf("scripttest: emit script %d: %w", i, err)
		}
		steps, ops := tapeStepsAndOps(m, b, shrunk)
		text = AnnotateScript(text, ops, "")
		name := uniqueName(used2, scriptName(steps, shrunk))
		suite.Scripts = append(suite.Scripts, SynthScript{
			Name:    name,
			Tape:    shrunk,
			Text:    text,
			Blocks:  p.assigned.Count(),
			OrigLen: len(tape),
		})
	}
	if opts.Write && opts.Dir != "" {
		gen := filepath.Join(opts.Dir, "gen")
		if err := os.MkdirAll(gen, 0o755); err != nil {
			return nil, err
		}
		for _, s := range suite.Scripts {
			c1, err := WriteIfChanged(filepath.Join(gen, s.Name+".txt"), s.Text)
			if err != nil {
				return nil, err
			}
			c2, err := WriteIfChanged(filepath.Join(gen, s.Name+".tape"), s.Tape)
			if err != nil {
				return nil, err
			}
			if c1 || c2 {
				suite.Written++
			} else {
				suite.Unchanged++
			}
		}
		if opts.Logf != nil {
			opts.Logf("%s", suite.RegenSummary())
		}
	}
	return suite, nil
}

// uniqueName returns name, or name with a numeric suffix, not yet in used,
// and records it.
func uniqueName(used map[string]bool, name string) string {
	n := name
	for i := 2; used[n]; i++ {
		n = fmt.Sprintf("%s_%d", name, i)
	}
	used[n] = true
	return n
}

// tapeSteps returns the program invocations tape makes.
func tapeSteps[S any](m fuzztape.Machine[S], b *Binaries, tape []byte) []scriptemit.Step {
	steps, _ := tapeStepsAndOps(m, b, tape)
	return steps
}

// tapeStepsAndOps returns the program invocations and op records tape makes.
func tapeStepsAndOps[S any](m fuzztape.Machine[S], b *Binaries, tape []byte) ([]scriptemit.Step, []fuzztape.Record) {
	var res fuzztape.Result
	rec := b.Record(func() { res = m.Exec(tape) })
	var steps []scriptemit.Step
	for _, st := range rec.Steps {
		steps = append(steps, scriptemit.Step{Args: st.Args})
	}
	return steps, res.Records
}

// subtract returns the elements of a not in c, among the blocks b knows.
func (b *Binaries) subtract(a, c *covcounter.BitSet) *covcounter.BitSet {
	out := new(covcounter.BitSet)
	for id := range uint32(b.universe.Len()) {
		if a.Has(id) && !c.Has(id) {
			out.Add(id)
		}
	}
	return out
}

// nextTape returns a random tape or a mutation of an archived one.
func nextTape(rng *rand.Rand, archive []archived) []byte {
	if len(archive) > 0 && rng.IntN(2) == 0 {
		t := slices.Clone(archive[rng.IntN(len(archive))].tape)
		switch rng.IntN(4) {
		case 0: // flip a byte
			if len(t) > 0 {
				t[rng.IntN(len(t))] = byte(rng.IntN(256))
			}
		case 1: // truncate
			if len(t) > 1 {
				t = t[:1+rng.IntN(len(t)-1)]
			}
		case 2: // append
			for range 1 + rng.IntN(8) {
				t = append(t, byte(rng.IntN(256)))
			}
		case 3: // splice with another tape
			o := archive[rng.IntN(len(archive))].tape
			if len(t) > 0 && len(o) > 0 {
				t = append(t[:rng.IntN(len(t))], o[rng.IntN(len(o)):]...)
			}
		}
		return t
	}
	t := make([]byte, 8+rng.IntN(120))
	for i := range t {
		t[i] = byte(rng.IntN(256))
	}
	return t
}

// shrink returns a tape no longer than tape that, in two executions, still
// reaches every block of assigned. It then tidies the tape with
// [CleanupTape] under the same condition.
func shrink[S any](m fuzztape.Machine[S], b *Binaries, tape []byte, assigned *covcounter.BitSet, budget int) []byte {
	return shrinkWhile(m, b, tape, budget, 0,
		func(r *Recording) bool { return r.Blocks.Contains(assigned) },
		func(blocks *covcounter.BitSet) bool { return blocks.Contains(assigned) })
}

// shrinkWhile shrinks and cleans tape while ok accepts each run's recording,
// and returns the original tape unless two executions of the result agree on
// stable blocks accepted by stable.
func shrinkWhile[S any](m fuzztape.Machine[S], b *Binaries, tape []byte, budget, cleanup int, ok func(*Recording) bool, stable func(*covcounter.BitSet) bool) []byte {
	keep := recKeep(b, ok)
	b.swapRec()
	shrunk := minimizeTape(m, tape, budget, keep)
	if cleanup <= 0 {
		cleanup = 40
	}
	cleaned := CleanupTape(m, shrunk, cleanup, keep, nil)
	b.mu.Lock()
	b.rec = nil
	b.mu.Unlock()
	for _, cand := range [][]byte{cleaned, shrunk} {
		if st, _, good := stableBlocks(m, b, cand); good && stable(st) {
			return cand
		}
	}
	return tape
}

// recKeep returns a keep function for Minimize or CleanupTape that judges the
// recording of the execution it follows. The caller must have called swapRec
// before the first execution.
func recKeep(b *Binaries, ok func(*Recording) bool) func(fuzztape.Result) bool {
	return func(r fuzztape.Result) bool {
		rec := b.swapRec()
		return r.Failure == nil && rec.Err == nil && len(rec.Steps) > 0 && ok(rec)
	}
}
