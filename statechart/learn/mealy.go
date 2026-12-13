package learn

import (
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/tmc/fuzztape-exp/statechart"
)

// A System is one instance of a system under learning, seen through a
// mapper: Step applies one concrete event and returns the abstract
// observation that follows it. A mapper that keeps the system inside a
// bounded domain may refuse an event, leave the system unchanged, and
// return a fixed refusal output such as "⊥".
type System interface {
	Step(e statechart.Event) string
}

// A Mealy machine is a learned hypothesis: from each state, each input
// of Inputs leads to a state and an output. State 0 is initial.
type Mealy struct {
	Inputs []statechart.Event
	Trans  [][]Transition // Trans[state][input]
	Access [][]int        // a shortest input word reaching each state
}

// A Transition is a Mealy transition's target state and output.
type Transition struct {
	Target int
	Output string
}

// Run returns the outputs of m on word, a list of input indices.
func (m *Mealy) Run(word []int) []string {
	out := make([]string, len(word))
	s := 0
	for i, a := range word {
		tr := m.Trans[s][a]
		s, out[i] = tr.Target, tr.Output
	}
	return out
}

// StateOf returns the state m reaches on word.
func (m *Mealy) StateOf(word []int) int {
	s := 0
	for _, a := range word {
		s = m.Trans[s][a].Target
	}
	return s
}

// Events returns the inputs word names.
func (m *Mealy) Events(word []int) []statechart.Event {
	evs := make([]statechart.Event, len(word))
	for i, a := range word {
		evs[i] = m.Inputs[a]
	}
	return evs
}

// An Oracle answers equivalence queries: it returns an input word on
// which the system's outputs differ from h's, or nil if it found none.
type Oracle interface {
	Counterexample(h *Mealy) ([]int, error)
}

// Config configures [Learn].
type Config struct {
	Inputs    []statechart.Event
	New       func() System
	Oracle    Oracle
	MaxStates int // stop when the table holds more states; 0 means 1000
	MaxRounds int // stop after this many equivalence queries; 0 means 100
}

// Stats counts the work of a learning run.
type Stats struct {
	Rounds          int
	Converged       bool
	CappedStates    bool
	MQWords         int // membership words sent to the system
	MQSteps         int // events those words applied
	CacheHits       int
	Counterexamples [][]statechart.Event
	Elapsed         time.Duration
}

// ErrNondeterministic reports that the system answered one input word
// two ways, so the mapper hides a distinction the learner needs.
var ErrNondeterministic = errors.New("system is nondeterministic under the mapper")

// Learn runs Mealy L* (Shahbaz and Groz's observation table, with
// Rivest and Schapire's counterexample analysis) and returns the last
// hypothesis. It is the final hypothesis only if Stats.Converged.
func Learn(cfg Config) (*Mealy, Stats, error) {
	start := time.Now()
	if cfg.MaxStates <= 0 {
		cfg.MaxStates = 1000
	}
	if cfg.MaxRounds <= 0 {
		cfg.MaxRounds = 100
	}
	if len(cfg.Inputs) > 255 {
		return nil, Stats{}, fmt.Errorf("learn: %d inputs, at most 255", len(cfg.Inputs))
	}
	l := &table{cfg: cfg, cache: map[string]string{}, rows: [][]int{{}}, cols: map[string]bool{}}
	for a := range cfg.Inputs {
		l.addSuffix([]int{a})
	}
	var h *Mealy
	for {
		if err := l.close(); err != nil {
			if errors.Is(err, errCapped) {
				l.stats.CappedStates = true
				break
			}
			return nil, l.stats, err
		}
		var err error
		if h, err = l.hypothesis(); err != nil {
			return nil, l.stats, err
		}
		if l.stats.Rounds >= cfg.MaxRounds {
			break
		}
		l.stats.Rounds++
		ce, err := cfg.Oracle.Counterexample(h)
		if err != nil {
			return h, l.stats, fmt.Errorf("equivalence query %d: %w", l.stats.Rounds, err)
		}
		if ce == nil {
			l.stats.Converged = true
			break
		}
		l.stats.Counterexamples = append(l.stats.Counterexamples, h.Events(ce))
		if err := l.refine(h, ce); err != nil {
			return h, l.stats, err
		}
	}
	if h == nil {
		h, _ = l.hypothesis()
	}
	l.stats.Elapsed = time.Since(start)
	return h, l.stats, nil
}

var errCapped = errors.New("state cap")

type table struct {
	cfg      Config
	cache    map[string]string // input word -> output of its last input
	rows     [][]int           // access words, one per state
	suffixes [][]int
	cols     map[string]bool
	stats    Stats
}

func key(w []int) string {
	b := make([]byte, len(w))
	for i, a := range w {
		b[i] = byte(a)
	}
	return string(b)
}

func cat(a, b []int) []int { return append(append(make([]int, 0, len(a)+len(b)), a...), b...) }

func (l *table) addSuffix(e []int) bool {
	k := key(e)
	if l.cols[k] {
		return false
	}
	l.cols[k] = true
	l.suffixes = append(l.suffixes, append([]int(nil), e...))
	return true
}

// query returns the system's output on the last input of w, running w
// from a fresh system unless the cache knows it, and checking every
// prefix output against the cache.
func (l *table) query(w []int) (string, error) {
	k := key(w)
	if out, ok := l.cache[k]; ok {
		l.stats.CacheHits++
		return out, nil
	}
	sys := l.cfg.New()
	l.stats.MQWords++
	var out string
	for i, a := range w {
		out = sys.Step(l.cfg.Inputs[a])
		l.stats.MQSteps++
		pk := key(w[:i+1])
		if old, ok := l.cache[pk]; ok && old != out {
			return "", fmt.Errorf("%w: %v gave %q, earlier %q", ErrNondeterministic, eventsOf(l.cfg.Inputs, w[:i+1]), out, old)
		}
		l.cache[pk] = out
	}
	return out, nil
}

func eventsOf(in []statechart.Event, w []int) []statechart.Event {
	evs := make([]statechart.Event, len(w))
	for i, a := range w {
		evs[i] = in[a]
	}
	return evs
}

func (l *table) row(u []int) (string, error) {
	var b strings.Builder
	for i, e := range l.suffixes {
		if i > 0 {
			b.WriteByte(0x1f)
		}
		out, err := l.query(cat(u, e))
		if err != nil {
			return "", err
		}
		b.WriteString(out)
	}
	return b.String(), nil
}

// close extends rows until every one-input extension of a row has the
// signature of some row.
func (l *table) close() error {
	for {
		sigs := map[string]bool{}
		for _, u := range l.rows {
			s, err := l.row(u)
			if err != nil {
				return err
			}
			sigs[s] = true
		}
		added := false
		for i := 0; i < len(l.rows); i++ {
			for a := range l.cfg.Inputs {
				ua := cat(l.rows[i], []int{a})
				s, err := l.row(ua)
				if err != nil {
					return err
				}
				if !sigs[s] {
					sigs[s] = true
					l.rows = append(l.rows, ua)
					added = true
					if len(l.rows) > l.cfg.MaxStates {
						return errCapped
					}
				}
			}
		}
		if !added {
			return nil
		}
	}
}

func (l *table) hypothesis() (*Mealy, error) {
	sigs := map[string]int{}
	for i, u := range l.rows {
		s, err := l.row(u)
		if err != nil {
			return nil, err
		}
		if _, ok := sigs[s]; !ok {
			sigs[s] = i
		}
	}
	h := &Mealy{Inputs: l.cfg.Inputs, Trans: make([][]Transition, len(l.rows))}
	for i, u := range l.rows {
		h.Access = append(h.Access, u)
		h.Trans[i] = make([]Transition, len(l.cfg.Inputs))
		for a := range l.cfg.Inputs {
			ua := cat(u, []int{a})
			out, err := l.query(ua)
			if err != nil {
				return nil, err
			}
			s, err := l.row(ua)
			if err != nil {
				return nil, err
			}
			t, ok := sigs[s]
			if !ok {
				t = 0 // only when capped mid-closure
			}
			h.Trans[i][a] = Transition{Target: t, Output: out}
		}
	}
	return h, nil
}

// refine adds to the suffixes the distinguishing suffix that Rivest and
// Schapire's binary search finds in the counterexample ce.
func (l *table) refine(h *Mealy, ce []int) error {
	got := make([]string, len(ce))
	for i := range ce {
		out, err := l.query(ce[:i+1])
		if err != nil {
			return err
		}
		got[i] = out
	}
	want := h.Run(ce)
	k := -1
	for i := range ce {
		if got[i] != want[i] {
			k = i + 1
			break
		}
	}
	if k < 0 {
		return fmt.Errorf("counterexample %v agrees with the hypothesis", h.Events(ce))
	}
	w := ce[:k]
	if k == 1 {
		l.addSuffix(w)
		return nil
	}
	hyp := want[k-1]
	lo, hi := 0, k-1
	for hi-lo > 1 {
		mid := (lo + hi) / 2
		u := l.rows[h.StateOf(w[:mid])]
		out, err := l.query(cat(u, w[mid:]))
		if err != nil {
			return err
		}
		if out != hyp {
			lo = mid
		} else {
			hi = mid
		}
	}
	if !l.addSuffix(w[lo+1:]) {
		return fmt.Errorf("counterexample %v gave a known suffix", h.Events(ce))
	}
	return nil
}
