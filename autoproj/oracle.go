package autoproj

import (
	"fmt"
	"math/rand/v2"
	"sort"
	"strings"
	"testing"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/tmc/fuzztape"
)

// ChartDiff is a PR-style transition diff between a baseline Statechart and
// a candidate Statechart.
type ChartDiff struct {
	Removed []LearnedEdge
	Added   []LearnedEdge
}

// Empty reports whether no transitions were removed or added.
func (d ChartDiff) Empty() bool {
	return len(d.Removed) == 0 && len(d.Added) == 0
}

// DiffCharts computes the transitions removed from baseline and added in candidate.
func DiffCharts(baseline, candidate *Statechart) ChartDiff {
	sig := func(e LearnedEdge) string {
		return e.From + "|" + e.Key + "|" + e.Guard + "|" + e.To
	}
	oldMap := make(map[string]LearnedEdge)
	if baseline != nil {
		for _, e := range baseline.Edges {
			oldMap[sig(e)] = e
		}
	}
	newMap := make(map[string]LearnedEdge)
	if candidate != nil {
		for _, e := range candidate.Edges {
			newMap[sig(e)] = e
		}
	}

	var diff ChartDiff
	for k, e := range oldMap {
		if _, ok := newMap[k]; !ok {
			diff.Removed = append(diff.Removed, e)
		}
	}
	for k, e := range newMap {
		if _, ok := oldMap[k]; !ok {
			diff.Added = append(diff.Added, e)
		}
	}

	sortEdges := func(edges []LearnedEdge) {
		sort.Slice(edges, func(i, j int) bool {
			if edges[i].From != edges[j].From {
				return edges[i].From < edges[j].From
			}
			if edges[i].Key != edges[j].Key {
				return edges[i].Key < edges[j].Key
			}
			if edges[i].Guard != edges[j].Guard {
				return edges[i].Guard < edges[j].Guard
			}
			return edges[i].To < edges[j].To
		})
	}
	sortEdges(diff.Removed)
	sortEdges(diff.Added)
	return diff
}

// String formats the diff as a PR-style transition list (`- old` / `+ new`),
// compacting mode strings to only attributes that vary across the diff.
func (d ChartDiff) String() string {
	return d.Format(nil)
}

// Format renders the diff as `- old` / `+ new` lines. If ref is non-nil, mode
// names are compacted with ref.ShortMode; otherwise attributes constant across
// the diff are elided.
func (d ChartDiff) Format(ref *Statechart) string {
	if d.Empty() {
		return "  (no statechart transitions changed)"
	}
	short := func(m string) string {
		if ref != nil {
			return ref.ShortMode(m)
		}
		return m
	}
	if ref == nil {
		// Build a minimal synthetic Statechart of modes appearing in the diff
		// so ShortMode elides constant fields.
		seen := make(map[string]bool)
		var modes []string
		add := func(m string) {
			if !seen[m] {
				seen[m] = true
				modes = append(modes, m)
			}
		}
		for _, e := range d.Removed {
			add(e.From)
			add(e.To)
		}
		for _, e := range d.Added {
			add(e.From)
			add(e.To)
		}
		tmp := &Statechart{Modes: modes}
		short = tmp.ShortMode
	}

	formatEdge := func(e LearnedEdge) string {
		from, to := short(e.From), short(e.To)
		if e.Guard != "" && e.Guard != "true" {
			return fmt.Sprintf("%s --[%s | %s]--> %s", from, e.Key, e.Guard, to)
		}
		return fmt.Sprintf("%s --[%s]--> %s", from, e.Key, to)
	}

	var b strings.Builder
	for _, e := range d.Removed {
		fmt.Fprintf(&b, "- %s\n", formatEdge(e))
	}
	for _, e := range d.Added {
		fmt.Fprintf(&b, "+ %s\n", formatEdge(e))
	}
	return strings.TrimRight(b.String(), "\n")
}

// OracleConfig configures living mutation oracle verification against a
// learned baseline Statechart.
type OracleConfig struct {
	// Projector configures reflection projection (defaults to DefaultProjector).
	Projector Projector
	// Cases is the number of mutated/random tapes checked after baseline edge
	// witnesses (defaults to 2000).
	Cases int
	// Seed seeds the deterministic PRNG (defaults to 42).
	Seed uint64
	// LearnDiffRuns controls how many exploration runs synthesize a candidate
	// Statechart for the PR-style ChartDiff on divergence (defaults to 600).
	LearnDiffRuns int
	// TestName is embedded in emitted ft1_ replay tokens (defaults to "VerifyOracle").
	TestName string
}

// OracleResult summarizes a living oracle check against a candidate model.
type OracleResult struct {
	Passed       bool
	CasesChecked int
	RawLen       int
	Shrunk       []byte
	Token        string
	Failure      string
	Diff         ChartDiff
}

// VerifyOracle checks a candidate tea.Model against a learned baseline
// Statechart. It replays baseline edge witnesses first and then explores
// spliced and random tapes. On divergence, it fails t with a shrunk
// counterexample, an ft1_ replay token, and a PR-style ChartDiff.
func VerifyOracle(t *testing.T, chart *Statechart, sutInit func() tea.Model, cfg OracleConfig) {
	t.Helper()
	if cfg.TestName == "" {
		cfg.TestName = t.Name()
	}
	res := CheckOracle(chart, sutInit, cfg)
	if !res.Passed {
		t.Fatalf("oracle divergence after %d cases (shrunk %d->%d B)\n  token: %s\n  fail:  %s\n  diff:\n%s",
			res.CasesChecked, res.RawLen, len(res.Shrunk), res.Token, res.Failure, res.Diff.Format(chart))
	}
}

// CheckOracle runs the living mutation oracle for a tea.Model and returns the
// structured OracleResult without failing a test directly.
func CheckOracle(chart *Statechart, sutInit func() tea.Model, cfg OracleConfig) OracleResult {
	return CheckOracleModel(chart, sutInit, func(m tea.Model, msg tea.Msg) (tea.Model, tea.Cmd) {
		return m.Update(msg)
	}, cfg)
}

// CheckOracleModel runs the living mutation oracle for any Bubble Tea model
// type M against a learned baseline Statechart.
func CheckOracleModel[M any](
	chart *Statechart,
	initFn func() M,
	updateFn func(M, tea.Msg) (M, tea.Cmd),
	cfg OracleConfig,
) OracleResult {
	if chart == nil {
		return OracleResult{Passed: false, Failure: "autoproj: nil baseline statechart"}
	}
	if cfg.Cases <= 0 {
		cfg.Cases = 2000
	}
	if cfg.Seed == 0 {
		cfg.Seed = 42
	}
	if cfg.LearnDiffRuns <= 0 {
		cfg.LearnDiffRuns = 600
	}
	if cfg.TestName == "" {
		cfg.TestName = "VerifyOracle"
	}
	proj := cfg.Projector
	if proj.MaxDepth <= 0 {
		proj.MaxDepth = DefaultMaxDepth
	}

	alphabet := chart.Alphabet
	if len(alphabet) == 0 {
		alphabet = proj.ExtractKeyAlphabet(initFn())
	}

	type fk struct{ from, key string }
	hasRule := make(map[fk]bool, len(chart.Edges))
	for _, e := range chart.Edges {
		hasRule[fk{e.From, e.Key}] = true
	}

	verifyM := BuildMachine(initFn, updateFn, proj, alphabet, func(ft *fuzztape.T, from, key string, ctx map[string]int, to string) {
		pred, ok := chart.Predict(from, key, ctx)
		if ok {
			if pred != to {
				ft.Fatalf("oracle mismatch: %s --[%s]--> %s (baseline predicted %s)",
					chart.ShortMode(from), key, chart.ShortMode(to), chart.ShortMode(pred))
			}
			return
		}
		// Unhandled events that leave the mode unchanged are standard statechart
		// stuttering (no-op) unless the baseline explicitly had a rule for (from, key).
		if to != from || hasRule[fk{from, key}] {
			ft.Fatalf("oracle mismatch: %s --[%s]--> %s (no matching baseline transition)",
				chart.ShortMode(from), key, chart.ShortMode(to))
		}
	})

	// Collect baseline edge witnesses shortest-first.
	var witnesses [][]byte
	seenWitness := make(map[string]bool)
	for _, e := range chart.Edges {
		if len(e.Witness) == 0 {
			continue
		}
		k := string(e.Witness)
		if !seenWitness[k] {
			seenWitness[k] = true
			witnesses = append(witnesses, e.Witness)
		}
	}
	sort.Slice(witnesses, func(i, j int) bool {
		if len(witnesses[i]) != len(witnesses[j]) {
			return len(witnesses[i]) < len(witnesses[j])
		}
		return string(witnesses[i]) < string(witnesses[j])
	})

	tryTape := func(data []byte, caseNum int) (OracleResult, bool) {
		r := verifyM.Exec(data)
		if r.Failure == nil {
			return OracleResult{}, false
		}
		shrunk := verifyM.Shrink(data, nil)
		failMsg := r.Failure.Message
		if sr := verifyM.Exec(shrunk); sr.Failure != nil {
			failMsg = sr.Failure.Message
		} else {
			shrunk = append([]byte(nil), data...)
		}
		tok := verifyM.EncodeReplayToken(cfg.TestName, shrunk)
		cand := learnCandidateChart(initFn, updateFn, proj, alphabet, witnesses, shrunk, cfg.LearnDiffRuns, cfg.Seed)
		diff := DiffCharts(chart, cand)
		return OracleResult{
			Passed:       false,
			CasesChecked: caseNum,
			RawLen:       len(data),
			Shrunk:       shrunk,
			Token:        tok,
			Failure:      failMsg,
			Diff:         diff,
		}, true
	}

	checked := 0
	for _, w := range witnesses {
		checked++
		if res, caught := tryTape(w, checked); caught {
			return res
		}
	}

	rng := rand.New(rand.NewPCG(cfg.Seed, 99))
	for i := 1; i <= cfg.Cases; i++ {
		checked++
		var data []byte
		if len(witnesses) > 0 && i%2 == 0 {
			base := witnesses[rng.IntN(len(witnesses))]
			data = make([]byte, len(base)+1+rng.IntN(8))
			copy(data, base)
			for j := len(base); j < len(data); j++ {
				data[j] = byte(rng.Uint32())
			}
		} else {
			data = make([]byte, 4+rng.IntN(28))
			for j := range data {
				data[j] = byte(rng.Uint32())
			}
		}
		if res, caught := tryTape(data, checked); caught {
			return res
		}
	}

	return OracleResult{
		Passed:       true,
		CasesChecked: checked,
	}
}

func learnCandidateChart[M any](
	initFn func() M,
	updateFn func(M, tea.Msg) (M, tea.Cmd),
	proj Projector,
	alphabet []KeySpec,
	seeds [][]byte,
	counterexample []byte,
	runs int,
	seed uint64,
) *Statechart {
	var samples []Sample
	witnesses := make(map[string][]byte)
	var curData []byte

	learnM := BuildMachine(initFn, updateFn, proj, alphabet, func(_ *fuzztape.T, from, key string, ctx map[string]int, to string) {
		samples = append(samples, Sample{From: from, Key: key, Ctx: ctx, To: to})
		wkey := from + "|" + key + "|" + to
		if prev, ok := witnesses[wkey]; !ok || len(curData) < len(prev) {
			witnesses[wkey] = append([]byte(nil), curData...)
		}
	})

	runTape := func(data []byte) {
		if len(data) == 0 {
			return
		}
		curData = data
		_ = learnM.Exec(data)
	}

	runTape(counterexample)
	for _, s := range seeds {
		runTape(s)
	}

	rng := rand.New(rand.NewPCG(seed+101, 17))
	for range runs {
		data := make([]byte, 4+rng.IntN(48))
		for i := range data {
			data[i] = byte(rng.Uint32())
		}
		runTape(data)
	}

	return SynthesizeChart(samples, witnesses, alphabet, nil)
}
