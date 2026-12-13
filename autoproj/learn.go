package autoproj

import (
	"fmt"
	"hash/fnv"
	"math/rand/v2"
	"reflect"
	"runtime"
	"sort"
	"strings"
	"testing"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/tmc/fuzztape"
)

// Session wraps any Bubble Tea component M for deterministic in-process driving
// and tracks tea.QuitMsg without requiring M to store quitting state itself.
type Session[M any] struct {
	Model    M
	Quitting bool
	Update   func(M, tea.Msg) (M, tea.Cmd)
	Proj     Projector

	hasCached bool
	lastMode  string
	lastCtx   map[string]int
}

// Project returns the current control mode and numeric ctx of the session.
func (s *Session[M]) Project() (string, map[string]int) {
	if s.hasCached {
		return s.lastMode, s.lastCtx
	}
	if s.Quitting {
		s.lastMode = "Quit"
		s.lastCtx = nil
		s.hasCached = true
		return s.lastMode, s.lastCtx
	}
	s.lastMode, s.lastCtx = s.Proj.Project(s.Model)
	s.hasCached = true
	return s.lastMode, s.lastCtx
}

// Send dispatches msg to Model and drains synchronous tea.Cmd results,
// skipping async timer/blink commands.
func (s *Session[M]) Send(msg tea.KeyMsg) {
	if s.Quitting {
		return
	}
	s.hasCached = false
	var cmd tea.Cmd
	s.Model, cmd = s.Update(s.Model, msg)
	s.drainCmd(cmd, 0)
}

func (s *Session[M]) drainCmd(cmd tea.Cmd, depth int) {
	if cmd == nil || depth > 4 || s.Quitting {
		return
	}
	fn := runtime.FuncForPC(reflect.ValueOf(cmd).Pointer())
	if fn != nil {
		name := fn.Name()
		if strings.Contains(name, "Blink") || strings.Contains(name, "Tick") || strings.Contains(name, "After") {
			return
		}
	}
	s.handleMsg(cmd(), depth+1)
}

func (s *Session[M]) handleMsg(msg tea.Msg, depth int) {
	if msg == nil {
		return
	}
	switch v := msg.(type) {
	case tea.QuitMsg:
		s.Quitting = true
	case tea.BatchMsg:
		for _, sub := range v {
			s.drainCmd(sub, depth)
		}
	default:
		var next tea.Cmd
		s.Model, next = s.Update(s.Model, msg)
		s.drainCmd(next, depth)
	}
}

// Sample records one observed transition (From, Key, Ctx) -> To.
type Sample struct {
	From string
	Key  string
	Ctx  map[string]int
	To   string
}

// Predicate is a candidate guard over a generic ctx map.
type Predicate struct {
	Name string
	Cost int
	Eval func(map[string]int) bool
}

// LearnedEdge is a transition in the synthesized EFSM statechart.
type LearnedEdge struct {
	From    string
	Key     string
	To      string
	Guard   string
	Pred    func(map[string]int) bool
	Count   int
	Witness []byte
	Token   string
}

// Statechart holds the learned EFSM for a Bubble Tea model.
type Statechart struct {
	Modes    []string
	Edges    []LearnedEdge
	Alphabet []KeySpec
	Samples  int
}

func hashKey(s string) uint64 {
	h := fnv.New64a()
	_, _ = h.Write([]byte(s))
	return h.Sum64()
}

// BuildMachine constructs a fuzztape.Machine driven by an auto-extracted key
// alphabet and automatic reflection projection.
func BuildMachine[M any](
	initModel func() M,
	update func(M, tea.Msg) (M, tea.Cmd),
	proj Projector,
	alphabet []KeySpec,
	onStep func(t *fuzztape.T, from, key string, ctx map[string]int, to string),
) fuzztape.Machine[*Session[M]] {
	ops := make([]fuzztape.Op[*Session[M]], 0, len(alphabet))
	for _, ks := range alphabet {
		ks := ks
		ops = append(ops, fuzztape.Op[*Session[M]]{
			Name: ks.Name,
			Apply: func(t *fuzztape.T, s *Session[M]) {
				from, ctx := s.Project()
				s.Send(ks.Msg)
				to, _ := s.Project()
				t.Feature("sc-mode", hashKey(to))
				t.Feature("sc-edge", hashKey(from+"|"+ks.Name+"|"+to))
				if onStep != nil {
					onStep(t, from, ks.Name, ctx, to)
				}
			},
		})
	}
	return fuzztape.Machine[*Session[M]]{
		Init: func(*fuzztape.T) *Session[M] {
			return &Session[M]{
				Model:  initModel(),
				Update: update,
				Proj:   proj,
			}
		},
		Ops: ops,
		Health: fuzztape.Health{
			MaxOverrun:     -1,
			AllowUnapplied: []string{"*"},
		},
	}
}

// SynthesizeChart builds a Statechart with automatically inferred threshold and
// boolean guards over the projected ctx maps.
func SynthesizeChart(
	samples []Sample,
	witnesses map[string][]byte,
	alphabet []KeySpec,
	encodeToken func([]byte) string,
) *Statechart {
	type fk struct {
		from string
		key  string
	}
	grouped := make(map[fk][]Sample)
	modeSet := make(map[string]bool)
	for _, s := range samples {
		modeSet[s.From] = true
		modeSet[s.To] = true
		k := fk{s.From, s.Key}
		grouped[k] = append(grouped[k], s)
	}

	var edges []LearnedEdge
	for k, listSamples := range grouped {
		byTo := make(map[string][]Sample)
		for _, s := range listSamples {
			byTo[s.To] = append(byTo[s.To], s)
		}
		if len(byTo) == 1 {
			for to, ss := range byTo {
				wkey := k.from + "|" + k.key + "|" + to
				w := witnesses[wkey]
				tok := ""
				if len(w) > 0 && encodeToken != nil {
					tok = encodeToken(w)
				}
				edges = append(edges, LearnedEdge{
					From:    k.from,
					Key:     k.key,
					To:      to,
					Guard:   "true",
					Pred:    func(map[string]int) bool { return true },
					Count:   len(ss),
					Witness: w,
					Token:   tok,
				})
			}
			continue
		}

		for to, pos := range byTo {
			best := synthesizeGuard(listSamples, to)
			wkey := k.from + "|" + k.key + "|" + to
			w := witnesses[wkey]
			tok := ""
			if len(w) > 0 && encodeToken != nil {
				tok = encodeToken(w)
			}
			edges = append(edges, LearnedEdge{
				From:    k.from,
				Key:     k.key,
				To:      to,
				Guard:   best.Name,
				Pred:    best.Eval,
				Count:   len(pos),
				Witness: w,
				Token:   tok,
			})
		}
	}

	modes := make([]string, 0, len(modeSet))
	for md := range modeSet {
		modes = append(modes, md)
	}
	sort.Strings(modes)
	sort.Slice(edges, func(i, j int) bool {
		if edges[i].From != edges[j].From {
			return edges[i].From < edges[j].From
		}
		if edges[i].Key != edges[j].Key {
			return edges[i].Key < edges[j].Key
		}
		return edges[i].To < edges[j].To
	})

	return &Statechart{
		Modes:    modes,
		Edges:    edges,
		Alphabet: alphabet,
		Samples:  len(samples),
	}
}

func synthesizeGuard(samples []Sample, targetTo string) Predicate {
	atoms := buildSplitAtoms(samples, targetTo)
	for _, p := range atoms {
		if matchesAll(samples, targetTo, p.Eval) {
			return p
		}
	}

	// Bound pairwise search to top atoms by separation accuracy so synthesis
	// stays sub-millisecond even when many ctx features vary.
	const maxPairAtoms = 24
	ranked := rankAtoms(samples, targetTo, atoms)
	if len(ranked) > maxPairAtoms {
		ranked = ranked[:maxPairAtoms]
	}

	for i := range ranked {
		for j := i + 1; j < len(ranked); j++ {
			a, b := ranked[i], ranked[j]
			andPred := Predicate{
				Name: a.Name + " && " + b.Name,
				Cost: 2,
				Eval: func(c map[string]int) bool { return a.Eval(c) && b.Eval(c) },
			}
			if matchesAll(samples, targetTo, andPred.Eval) {
				return andPred
			}
			orPred := Predicate{
				Name: a.Name + " || " + b.Name,
				Cost: 2,
				Eval: func(c map[string]int) bool { return a.Eval(c) || b.Eval(c) },
			}
			if matchesAll(samples, targetTo, orPred.Eval) {
				return orPred
			}
		}
	}

	// Fallback: greedy 3-way conjunction if needed.
	for i := range ranked {
		for j := i + 1; j < len(ranked); j++ {
			for k := j + 1; k < len(ranked); k++ {
				a, b, c := ranked[i], ranked[j], ranked[k]
				p := Predicate{
					Name: a.Name + " && " + b.Name + " && " + c.Name,
					Cost: 3,
					Eval: func(ctx map[string]int) bool { return a.Eval(ctx) && b.Eval(ctx) && c.Eval(ctx) },
				}
				if matchesAll(samples, targetTo, p.Eval) {
					return p
				}
			}
		}
	}

	return Predicate{
		Name: "UNKNOWN",
		Cost: 999,
		Eval: func(map[string]int) bool { return false },
	}
}

func matchesAll(samples []Sample, targetTo string, eval func(map[string]int) bool) bool {
	for _, s := range samples {
		if eval(s.Ctx) != (s.To == targetTo) {
			return false
		}
	}
	return true
}

func rankAtoms(samples []Sample, targetTo string, atoms []Predicate) []Predicate {
	type scored struct {
		p     Predicate
		score int
	}
	list := make([]scored, 0, len(atoms))
	for _, p := range atoms {
		hits := 0
		for _, s := range samples {
			if p.Eval(s.Ctx) == (s.To == targetTo) {
				hits++
			}
		}
		list = append(list, scored{p: p, score: hits})
	}
	sort.SliceStable(list, func(i, j int) bool {
		if list[i].score != list[j].score {
			return list[i].score > list[j].score
		}
		if list[i].p.Cost != list[j].p.Cost {
			return list[i].p.Cost < list[j].p.Cost
		}
		return list[i].p.Name < list[j].p.Name
	})
	out := make([]Predicate, len(list))
	for i, item := range list {
		out[i] = item.p
	}
	return out
}

func buildSplitAtoms(samples []Sample, targetTo string) []Predicate {
	if len(samples) == 0 {
		return nil
	}
	keySet := make(map[string]bool)
	for _, s := range samples {
		for k := range s.Ctx {
			keySet[k] = true
		}
	}
	keys := make([]string, 0, len(keySet))
	for k := range keySet {
		keys = append(keys, k)
	}
	sort.Strings(keys)

	var atoms []Predicate
	for _, feat := range keys {
		feat := feat
		valSet := make(map[int]bool)
		minV, maxV := 0, 0
		first := true
		for _, s := range samples {
			v := s.Ctx[feat]
			valSet[v] = true
			if first {
				minV, maxV = v, v
				first = false
			} else {
				if v < minV {
					minV = v
				}
				if v > maxV {
					maxV = v
				}
			}
		}
		if minV == maxV {
			continue // constant across this split; cannot discriminate
		}

		vals := make([]int, 0, len(valSet))
		for v := range valSet {
			vals = append(vals, v)
		}
		sort.Ints(vals)

		if valSet[0] {
			if minV >= 0 {
				atoms = append(atoms,
					Predicate{Name: fmt.Sprintf("%s == 0", feat), Cost: 1, Eval: func(c map[string]int) bool { return c[feat] == 0 }},
					Predicate{Name: fmt.Sprintf("%s > 0", feat), Cost: 1, Eval: func(c map[string]int) bool { return c[feat] > 0 }},
				)
			}
		}

		seenThresh := make(map[int]bool)
		if valSet[0] && minV >= 0 {
			seenThresh[0] = true
		}
		for i := 0; i < len(vals)-1; i++ {
			lo, hi := vals[i], vals[i+1]
			mid := (lo + hi) / 2
			for _, t := range []int{mid, lo} {
				if seenThresh[t] {
					continue
				}
				seenThresh[t] = true
				thresh := t
				atoms = append(atoms,
					Predicate{Name: fmt.Sprintf("%s <= %d", feat, thresh), Cost: 1, Eval: func(c map[string]int) bool { return c[feat] <= thresh }},
					Predicate{Name: fmt.Sprintf("%s > %d", feat, thresh), Cost: 1, Eval: func(c map[string]int) bool { return c[feat] > thresh }},
				)
			}
		}

		if len(vals) <= 8 {
			for _, v := range vals {
				if v == 0 && valSet[0] && minV >= 0 {
					continue
				}
				val := v
				atoms = append(atoms,
					Predicate{Name: fmt.Sprintf("%s == %d", feat, val), Cost: 1, Eval: func(c map[string]int) bool { return c[feat] == val }},
					Predicate{Name: fmt.Sprintf("%s != %d", feat, val), Cost: 2, Eval: func(c map[string]int) bool { return c[feat] != val }},
				)
			}
		}
		_ = targetTo
	}

	sort.SliceStable(atoms, func(i, j int) bool {
		if atoms[i].Cost != atoms[j].Cost {
			return atoms[i].Cost < atoms[j].Cost
		}
		return len(atoms[i].Name) < len(atoms[j].Name)
	})
	return atoms
}

// Predict returns the predicted destination mode for (from, key, ctx).
func (sc *Statechart) Predict(from, key string, ctx map[string]int) (string, bool) {
	for _, e := range sc.Edges {
		if e.From == from && e.Key == key && e.Pred(ctx) {
			return e.To, true
		}
	}
	return "", false
}

// ShortMode returns a compact representation of mode keeping only fields that
// vary across the learned statechart's Modes.
func (sc *Statechart) ShortMode(mode string) string {
	if mode == "Quit" || len(sc.Modes) <= 1 {
		return mode
	}
	allVals := make(map[string]map[string]bool)
	for _, m := range sc.Modes {
		if m == "Quit" {
			continue
		}
		for _, part := range strings.Split(m, ",") {
			k, v, ok := strings.Cut(part, "=")
			if !ok {
				continue
			}
			if allVals[k] == nil {
				allVals[k] = make(map[string]bool)
			}
			allVals[k][v] = true
		}
	}
	var kept []string
	for _, part := range strings.Split(mode, ",") {
		k, _, ok := strings.Cut(part, "=")
		if !ok {
			kept = append(kept, part)
			continue
		}
		if len(allVals[k]) > 1 {
			kept = append(kept, part)
		}
	}
	if len(kept) == 0 {
		return mode
	}
	return strings.Join(kept, ",")
}

// RenderMermaid emits a valid Mermaid stateDiagram-v2 using compact mode labels.
func (sc *Statechart) RenderMermaid() string {
	var b strings.Builder
	b.WriteString("stateDiagram-v2\n")
	ids := make(map[string]string, len(sc.Modes))
	for i, m := range sc.Modes {
		id := fmt.Sprintf("M%d", i)
		ids[m] = id
		fmt.Fprintf(&b, "    state %q as %s\n", sc.ShortMode(m), id)
	}
	for _, e := range sc.Edges {
		if e.From == e.To && e.Guard == "true" {
			continue
		}
		label := e.Key
		if e.Guard != "true" {
			label = fmt.Sprintf("%s [%s]", e.Key, e.Guard)
		}
		fmt.Fprintf(&b, "    %s --> %s : %s\n", ids[e.From], ids[e.To], label)
	}
	return b.String()
}

// LearnConfig configures automatic statechart learning and CEGIS verification.
type LearnConfig[M any] struct {
	Init         func() M
	Update       func(M, tea.Msg) (M, tea.Cmd)
	Projector    Projector
	ExploreRuns  int
	VerifyRounds int
	VerifyCases  int
	Seed         uint64
}

// LearnAndVerify runs T.Feature-guided exploration, guard synthesis, and active
// CEGIS verification for any Bubble Tea model with zero hand-written Mode/Ctx/Alphabet.
func LearnAndVerify[M any](t *testing.T, cfg LearnConfig[M]) *Statechart {
	t.Helper()
	if cfg.ExploreRuns <= 0 {
		cfg.ExploreRuns = 1500
	}
	if cfg.VerifyRounds <= 0 {
		cfg.VerifyRounds = 10
	}
	if cfg.VerifyCases <= 0 {
		cfg.VerifyCases = 2000
	}
	if cfg.Seed == 0 {
		cfg.Seed = 999
	}

	proj := cfg.Projector
	if proj.MaxDepth <= 0 {
		proj.MaxDepth = DefaultMaxDepth
	}
	alphabet := proj.ExtractKeyAlphabet(cfg.Init())
	if len(alphabet) == 0 {
		t.Fatalf("autoproj: ExtractKeyAlphabet found 0 keys on %T", cfg.Init())
	}

	var samples []Sample
	witnesses := make(map[string][]byte)
	var curData []byte

	learnM := BuildMachine(cfg.Init, cfg.Update, proj, alphabet, func(_ *fuzztape.T, from, key string, ctx map[string]int, to string) {
		samples = append(samples, Sample{From: from, Key: key, Ctx: ctx, To: to})
		wkey := from + "|" + key + "|" + to
		if prev, ok := witnesses[wkey]; !ok || len(curData) < len(prev) {
			witnesses[wkey] = append([]byte(nil), curData...)
		}
	})
	// Explore with Exec so each sample's witness is the input that produced it.
	erng := rand.New(rand.NewPCG(cfg.Seed, 7))
	for range cfg.ExploreRuns {
		curData = make([]byte, 4+erng.IntN(60))
		for i := range curData {
			curData[i] = byte(erng.Uint32())
		}
		learnM.Exec(curData)
	}

	encode := func(w []byte) string {
		return learnM.EncodeReplayToken(t.Name(), w)
	}
	chart := SynthesizeChart(samples, witnesses, alphabet, encode)

	var ceCount int
	for round := range cfg.VerifyRounds {
		ceCount = 0
		verifyM := BuildMachine(cfg.Init, cfg.Update, proj, alphabet, func(ft *fuzztape.T, from, key string, ctx map[string]int, to string) {
			pred, ok := chart.Predict(from, key, ctx)
			if !ok || pred != to {
				ft.Fatalf("chart mismatch: from=%s key=%s got=%s pred=%s(ok=%v)", chart.ShortMode(from), key, chart.ShortMode(to), chart.ShortMode(pred), ok)
			}
		})
		vrng := rand.New(rand.NewPCG(cfg.Seed+uint64(round), 13))
		for range cfg.VerifyCases {
			data := make([]byte, 4+vrng.IntN(28))
			for i := range data {
				data[i] = byte(vrng.Uint32())
			}
			r := verifyM.Exec(data)
			if r.Failure != nil {
				ceCount++
				shrunk := verifyM.Shrink(data, nil)
				t.Logf("CEGIS round %d counterexample (shrunk %d->%d B): %s", round, len(data), len(shrunk), r.Failure.Message)
				curData = shrunk
				_ = learnM.Exec(shrunk)
			}
		}
		if ceCount == 0 {
			t.Logf("CEGIS converged at round %d: 0 counterexamples across %d fresh cases", round, cfg.VerifyCases)
			break
		}
		chart = SynthesizeChart(samples, witnesses, alphabet, encode)
	}
	if ceCount != 0 {
		t.Fatalf("CEGIS did not converge after %d rounds: %d counterexamples remain", cfg.VerifyRounds, ceCount)
	}
	return chart
}
