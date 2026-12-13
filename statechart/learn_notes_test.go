package statechart_test

import (
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/tmc/fuzztape-ext/statechart"
	"github.com/tmc/fuzztape-ext/statechart/learn"
)

// TestLearnChild is the child side of the RunOracles below; LEARN_BUG
// plants a bug in the server.
func TestLearnChild(t *testing.T) {
	m := &notesMapper{creates: notesCreates, bug: bug(os.Getenv("LEARN_BUG"))}
	if !learn.ServeRun(t, m.new) {
		t.Skip("not a child")
	}
}

// notesCreates is PREREG.md's create bound.
const notesCreates = 3

// TestLearnNotes is Target 2: it learns noteServer through its resp
// observation with creates bounded, and scores the result as PREREG.md
// says. LEARN_SEEDS sets the number of seeds (default 1); LEARN_OUT
// keeps the artifacts; SC names an sc binary.
func TestLearnNotes(t *testing.T) {
	sc := os.Getenv("SC")
	if sc == "" {
		t.Skip("SC (the path of an sc binary) not set")
	}
	n, _ := strconv.Atoi(os.Getenv("LEARN_SEEDS"))
	from, _ := strconv.Atoi(os.Getenv("LEARN_SEED_FROM"))
	from = max(from, 1)
	inputs := parse(t, notesChart).Events()
	m := &notesMapper{creates: notesCreates}
	exact, reached := minimalMealy(m.new, notesClone, notesKey, inputs)
	t.Logf("yardstick: %d states reached, %d minimal", reached, len(exact.Trans))
	finals := map[string]*learn.Mealy{}
	var first *learn.Packet
	var firstDir string
	for s := from; s < from+max(n, 1); s++ {
		dir := t.TempDir()
		if d := os.Getenv("LEARN_OUT"); d != "" {
			dir = filepath.Join(d, fmt.Sprintf("notes/seed%d", s))
		}
		p := &learn.Pipeline{
			Test: "TestLearnChild", Dir: dir, Seed: int64(1000 * s), Cases: 1000, MaxOps: 12,
			SC: sc, HeldOut: 2000, HeldSeed: uint64(100 + s),
		}
		var muts []learn.Mutation
		for _, b := range []bug{noOwner, reuseID} {
			bm := &notesMapper{creates: notesCreates, bug: b}
			muts = append(muts, learn.Mutation{Name: string(b), New: bm.new, Env: []string{"LEARN_BUG=" + string(b)}})
		}
		pk, err := p.Learn(learn.Target{
			Name:        "NoteServer",
			Description: fmt.Sprintf("noteServer (net/http handler, the bridge's notes fixture) through resp only; creates bounded: after %d responses of 201 every create is refused (⊥); inputs are the notes chart's 48 events", notesCreates),
			Inputs:      inputs, New: m.new, Refused: notesRefused, Mutants: muts,
		})
		if err != nil {
			t.Fatalf("seed %d: %v", s, err)
		}
		h := pk.Final
		agree := h.Agreement(pk.HeldOut)
		diff := learn.Diff(h, exact)
		caught := 0
		for _, mu := range pk.Mutants {
			if mu.RunCE != nil && mu.ConformFailed {
				caught++
			}
		}
		t.Logf("seed %d: converged=%v states=%d equivalent-to-yardstick=%v heldout=%d/%d conform=%v (%s) mutants=%d/%d rounds=%d ces=%d mq=%d/%d eq-steps=%d eq-wall=%v learn-wall=%v",
			s, pk.Stats.Converged, len(h.Trans), diff == nil, agree, len(pk.HeldOut), pk.ConformOK, strings.TrimSpace(lastLine(pk.ConformOutput)),
			caught, len(pk.Mutants), pk.Stats.Rounds, len(pk.Stats.Counterexamples), pk.Stats.MQWords, pk.Stats.MQSteps, pk.Oracle.Steps, pk.Oracle.Wall, pk.Stats.Elapsed)
		if diff != nil {
			t.Logf("seed %d: differs from the yardstick on %v", s, h.Events(diff))
		}
		if !pk.Stats.Converged || len(h.Trans) != len(exact.Trans) || diff != nil || agree != len(pk.HeldOut) || !pk.ConformOK || caught != len(pk.Mutants) {
			t.Errorf("seed %d misses the preregistered bar", s)
		}
		finals[fmt.Sprintf("seed %d", s)] = h
		if first == nil {
			first, firstDir = pk, dir
			first.Extra = append(first.Extra,
				fmt.Sprintf("**Yardstick.** White-box BFS over the server's state with the same mapper reaches %d states; their minimal machine has %d. The learned chart is %s.", reached, len(exact.Trans), map[bool]string{true: "equivalent to it", false: "NOT equivalent to it"}[diff == nil]),
				"**No data guards.** The chart's only context is out, the last response. Its guards test event arguments only; whether a note exists or who owns it is spread over states, one per store content the bound allows. A chart with notesChart's one state needs registers for the store.")
		}
	}
	delete(finals, fmt.Sprintf("seed %d", from))
	first.Seeds = finals
	if err := os.WriteFile(filepath.Join(firstDir, "PACKET.md"), []byte(first.Markdown()), 0o644); err != nil {
		t.Fatal(err)
	}
}

// notesRefused is the output of an event the notes mapper refuses.
const notesRefused = "⊥"

// A notesMapper bounds noteServer to at most creates successful
// creates: once it has seen that many 201 responses it refuses every
// create. The observation is the canonical resp alone; the store
// observation is white-box and is used only for scoring.
type notesMapper struct {
	creates int
	bug     bug
}

type notesSystem struct {
	m    *notesMapper
	n    *notes
	made int // 201 responses seen
}

func (m *notesMapper) new() learn.System {
	return &notesSystem{m: m, n: (&notesAdapter{bug: m.bug}).Init(nil)}
}

func (s *notesSystem) Step(e statechart.Event) string {
	if e.Name == "create" && s.made >= s.m.creates {
		return notesRefused
	}
	s.n.do(e)
	if strings.HasPrefix(s.n.resp, "201:") {
		s.made++
	}
	return s.n.resp
}

func notesClone(s learn.System) learn.System {
	ns := s.(*notesSystem)
	srv := &noteServer{bug: ns.n.srv.bug, next: ns.n.srv.next, notes: maps.Clone(ns.n.srv.notes)}
	return &notesSystem{m: ns.m, made: ns.made, n: &notes{srv: srv, h: srv.handler(), resp: ns.n.resp}}
}

func notesKey(s learn.System) string {
	ns := s.(*notesSystem)
	var b strings.Builder
	fmt.Fprintf(&b, "%d|%d|", ns.made, ns.n.srv.next)
	for _, id := range slices.Sorted(maps.Keys(ns.n.srv.notes)) {
		n := ns.n.srv.notes[id]
		fmt.Fprintf(&b, "%d=%s:%s;", id, n.Owner, n.Body)
	}
	return b.String()
}

// TestNotesExact reports, per create bound, the notes states reached
// and the size of the minimal Mealy machine over resp: the yardstick
// for L*. White-box; run with LEARN_SWEEP=1.
func TestNotesExact(t *testing.T) {
	if os.Getenv("LEARN_SWEEP") == "" {
		t.Skip("LEARN_SWEEP not set")
	}
	inputs := parse(t, notesChart).Events()
	for _, b := range []int{1, 2, 3, 4} {
		m := &notesMapper{creates: b}
		r, n := minimalStates(m.new, notesClone, notesKey, inputs)
		t.Logf("creates=%d: reachable %d, minimal Mealy %d", b, r, n)
	}
}

// minimalStates enumerates the states newSys reaches on inputs and
// returns the size of the minimal Mealy machine over the outputs, by
// partition refinement. key must identify a system's full state.
func minimalStates(newSys func() learn.System, clone func(learn.System) learn.System, key func(learn.System) string, inputs []statechart.Event) (reached, minimal int) {
	q, r := minimalMealy(newSys, clone, key, inputs)
	return r, len(q.Trans)
}

// minimalMealy is minimalStates returning the minimal machine, its
// state 0 the block of the initial state, and the states reached.
func minimalMealy(newSys func() learn.System, clone func(learn.System) learn.System, key func(learn.System) string, inputs []statechart.Event) (*learn.Mealy, int) {
	idx := map[string]int{}
	var sys []learn.System
	var next [][]int
	var outs [][]string
	add := func(s learn.System) int {
		k := key(s)
		if i, ok := idx[k]; ok {
			return i
		}
		idx[k] = len(sys)
		sys = append(sys, s)
		return len(sys) - 1
	}
	add(newSys())
	for i := 0; i < len(sys); i++ {
		var nx []int
		var os []string
		for _, e := range inputs {
			c := clone(sys[i])
			os = append(os, c.Step(e))
			nx = append(nx, add(c))
		}
		next, outs = append(next, nx), append(outs, os)
	}
	block := make([]int, len(sys))
	for n := 1; ; {
		sig := map[string]int{}
		nb := make([]int, len(sys))
		for i := range sys {
			k := fmt.Sprint(block[i], outs[i], mapInts(next[i], block))
			j, ok := sig[k]
			if !ok {
				j = len(sig)
				sig[k] = j
			}
			nb[i] = j
		}
		block = nb
		if len(sig) == n {
			break
		}
		n = len(sig)
	}
	// Renumber blocks so that the initial state's block is 0.
	ren := map[int]int{block[0]: 0}
	for _, b := range block {
		if _, ok := ren[b]; !ok {
			ren[b] = len(ren)
		}
	}
	q := &learn.Mealy{Inputs: inputs, Trans: make([][]learn.Transition, len(ren))}
	for i := range sys {
		b := ren[block[i]]
		if q.Trans[b] != nil {
			continue
		}
		for a := range inputs {
			q.Trans[b] = append(q.Trans[b], learn.Transition{Target: ren[block[next[i][a]]], Output: outs[i][a]})
		}
	}
	return q, len(sys)
}

func mapInts(xs, m []int) []int {
	out := make([]int, len(xs))
	for i, x := range xs {
		out[i] = m[x]
	}
	return out
}

func lastLine(s string) string {
	lines := strings.Split(strings.TrimSpace(s), "\n")
	return lines[len(lines)-1]
}
