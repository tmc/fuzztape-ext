package learn

import (
	"cmp"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/tmc/fuzztape-ext/statechart"
)

// Diff returns a shortest input word on which a and b, machines over
// the same inputs, give different outputs, or nil if they agree on
// every word.
func Diff(a, b *Mealy) []int {
	type pair struct{ x, y int }
	type node struct {
		p    pair
		prev int
		in   int
	}
	seen := map[pair]bool{{0, 0}: true}
	queue := []node{{p: pair{0, 0}, prev: -1}}
	for i := 0; i < len(queue); i++ {
		n := queue[i]
		for in := range a.Inputs {
			ta, tb := a.Trans[n.p.x][in], b.Trans[n.p.y][in]
			if ta.Output != tb.Output {
				w := []int{in}
				for j := i; queue[j].prev >= 0; j = queue[j].prev {
					w = append(w, queue[j].in)
				}
				slices.Reverse(w)
				return w
			}
			np := pair{ta.Target, tb.Target}
			if !seen[np] {
				seen[np] = true
				queue = append(queue, node{p: np, prev: i, in: in})
			}
		}
	}
	return nil
}

// Isomorphic reports whether a and b are equivalent and have the same
// number of states (so, both being minimal, isomorphic).
func Isomorphic(a, b *Mealy) bool {
	return len(a.Trans) == len(b.Trans) && Diff(a, b) == nil
}

// Coverage returns how often traces take each transition of h, by
// state and input.
func (h *Mealy) Coverage(traces []Trace) [][]int {
	idx := map[string]int{}
	for i, e := range h.Inputs {
		idx[e.String()] = i
	}
	c := make([][]int, len(h.Trans))
	for i := range c {
		c[i] = make([]int, len(h.Inputs))
	}
	for _, tr := range traces {
		s := 0
		for _, e := range tr.Events {
			a := idx[e.String()]
			c[s][a]++
			s = h.Trans[s][a].Target
		}
	}
	return c
}

// A Packet is the review packet for one learned chart. Nothing in it is
// accepted automatically: it is evidence for a human reviewer.
type Packet struct {
	Name    string
	Target  string // what was learned, and through which mapper
	Final   *Mealy
	Stats   Stats
	Oracle  *RunOracle
	Refused string // the mapper's refusal output, if any

	HeldOut       []Trace
	ConformOK     bool
	ConformOutput string

	// Rounds are the hypotheses the oracle was asked about, in order.
	Rounds []*Mealy
	// Seeds are the final hypotheses of other runs, by name.
	Seeds map[string]*Mealy

	Mutants []Mutant
	Extra   []string // further findings, one Markdown paragraph each
}

// A Mutant is a planted change to the system and whether the learned
// chart's checks see it.
type Mutant struct {
	Name          string
	RunCE         []statechart.Event // Machine.Run counterexample, nil if none
	RunErr        error
	ConformFailed bool
	ConformLine   string
}

// Markdown renders p.
func (p *Packet) Markdown() string {
	var b strings.Builder
	h := p.Final
	pf := func(format string, args ...any) { fmt.Fprintf(&b, format, args...) }
	pf("# Review packet: %s\n\n", p.Name)
	pf("**Status: SUGGESTION. Not accepted.** A learned chart is evidence for review; accepting it is a human decision.\n\n")
	pf("Target: %s\n\n", p.Target)
	pf("## Result\n\n")
	pf("- states: %d; inputs: %d; converged: %v (rounds %d, state cap hit: %v)\n", len(h.Trans), len(h.Inputs), p.Stats.Converged, p.Stats.Rounds, p.Stats.CappedStates)
	agree := h.Agreement(p.HeldOut)
	pf("- held-out agreement: %d/%d traces\n", agree, len(p.HeldOut))
	verdict := "FAIL"
	if p.ConformOK {
		verdict = "pass"
	}
	pf("- sc conform on the held-out traces: %s (%s)\n\n", verdict, lastLineOf(p.ConformOutput))

	pf("## Queries and time\n\n")
	pf("| membership words | membership steps | cache hits | equivalence queries | Run child steps | Run wall | learn wall |\n|---|---|---|---|---|---|---|\n")
	var eqSteps int64
	var eqWall time.Duration
	eqN := p.Stats.Rounds
	if p.Oracle != nil {
		eqSteps, eqWall = p.Oracle.Steps, p.Oracle.Wall
	}
	pf("| %d | %d | %d | %d | %d | %v | %v |\n\n", p.Stats.MQWords, p.Stats.MQSteps, p.Stats.CacheHits, eqN, eqSteps, eqWall.Round(time.Millisecond), p.Stats.Elapsed.Round(time.Millisecond))
	if len(p.Stats.Counterexamples) > 0 {
		pf("Counterexamples from Machine.Run, by round:\n\n")
		for i, ce := range p.Stats.Counterexamples {
			pf("%d. `%s`\n", i+1, words(ce))
		}
		pf("\n")
	}

	pf("## Disagreement walks\n\n")
	pf("Shortest input words on which another hypothesis disagrees with this one. An empty list means every other hypothesis agrees on every word.\n\n")
	for i, r := range p.Rounds {
		if w := Diff(r, h); w != nil {
			pf("- round %d hypothesis (%d states): `%s`, it says %q, final says %q\n", i+1, len(r.Trans), words(h.Events(w)), r.Run(w)[len(w)-1], h.Run(w)[len(w)-1])
		} else {
			pf("- round %d hypothesis (%d states): agrees\n", i+1, len(r.Trans))
		}
	}
	for _, name := range sortedKeys(p.Seeds) {
		o := p.Seeds[name]
		if w := Diff(o, h); w != nil {
			pf("- %s (%d states): `%s`, it says %q, this says %q\n", name, len(o.Trans), words(h.Events(w)), o.Run(w)[len(w)-1], h.Run(w)[len(w)-1])
		} else {
			pf("- %s (%d states): agrees on every word\n", name, len(o.Trans))
		}
	}
	pf("\n## Mutations\n\n| mutant | Machine.Run counterexample | sc conform on mutant traces |\n|---|---|---|\n")
	caught := 0
	for _, m := range p.Mutants {
		run := "none (MISSED)"
		if m.RunErr != nil {
			run = "error: " + m.RunErr.Error()
		} else if m.RunCE != nil {
			run = "`" + words(m.RunCE) + "`"
		}
		conf := "passes (MISSED)"
		if m.ConformFailed {
			conf = "fails: " + m.ConformLine
		}
		if m.RunCE != nil && m.ConformFailed {
			caught++
		}
		pf("| %s | %s | %s |\n", m.Name, run, conf)
	}
	pf("\nCaught by both checks: %d of %d.\n\n", caught, len(p.Mutants))

	pf("## Transitions to review first\n\n")
	pf("Ranked: never exercised by the held-out traces first, then by fewest held-out steps; flags break ties. Flags: **arg-split** (the transition covers some values of an event's arguments and a sibling the rest, so a bug could hide in one value), **refusal** (the mapper's domain bound, not the system), **unexercised** (no held-out step takes it).\n\n")
	cov := h.Coverage(p.HeldOut)
	type row struct {
		label, guard, flags string
		n                   int
		out                 string
	}
	var rows []row
	for s := range h.Trans {
		gs := h.groups(s)
		for _, g := range gs {
			n := 0
			for _, a := range g.inputs {
				n += cov[s][a]
			}
			var fl []string
			if n == 0 {
				fl = append(fl, "unexercised")
			}
			siblings := 0
			for _, o := range gs {
				if o.event == g.event {
					siblings++
				}
			}
			if siblings > 1 && len(h.Inputs[g.inputs[0]].Args) > 0 {
				fl = append(fl, "arg-split")
			}
			if p.Refused != "" && g.tr.Output == p.Refused {
				fl = append(fl, "refusal")
			}
			guard := g.guard
			if guard == "" && siblings > 1 {
				guard = "(fallback)"
			}
			rows = append(rows, row{fmt.Sprintf("S%d -%s-> S%d", s, g.event, g.tr.Target), guard, strings.Join(fl, ", "), n, g.tr.Output})
		}
	}
	slices.SortStableFunc(rows, func(x, y row) int {
		if c := cmp.Compare(x.n, y.n); c != 0 {
			return c
		}
		return cmp.Compare(len(y.flags), len(x.flags))
	})
	flagged := 0
	for _, r := range rows {
		if r.flags != "" {
			flagged++
		}
	}
	pf("%d transitions, %d flagged. Top 20:\n\n| transition | guard | output | held-out steps | flags |\n|---|---|---|---|---|\n", len(rows), flagged)
	for _, r := range rows[:min(20, len(rows))] {
		pf("| %s | `%s` | %q | %d | %s |\n", r.label, r.guard, r.out, r.n, r.flags)
	}
	pf("\n")
	for _, x := range p.Extra {
		pf("%s\n\n", x)
	}
	pf("## Chart\n\nThe learned chart is in the file next to this packet. Its observation `out` is the mapper's abstract output, set by each transition's action.\n")
	return b.String()
}

func words(evs []statechart.Event) string {
	s := make([]string, len(evs))
	for i, e := range evs {
		s[i] = e.String()
	}
	return strings.Join(s, " ")
}

func sortedKeys[V any](m map[string]V) []string {
	var k []string
	for x := range m {
		k = append(k, x)
	}
	slices.Sort(k)
	return k
}

func lastLineOf(s string) string {
	s = strings.TrimSpace(s)
	if i := strings.LastIndexByte(s, '\n'); i >= 0 {
		return s[i+1:]
	}
	return s
}
