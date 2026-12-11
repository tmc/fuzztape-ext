package mutant_test

import (
	"container/list"
	"slices"
	"testing"

	"github.com/tmc/fuzztape"
	"github.com/tmc/fuzztape-exp/mutant"
)

func TestScoreBaseFails(t *testing.T) {
	rep := mutant.Score(stackMachine(true), 100, 1,
		mutant.Plant[*stack]{Name: "unreachable", Machine: stackMachine(true)},
	)
	if rep.Base == nil {
		t.Fatal("expected non-nil Base failure")
	}
	if len(rep.BaseTape) == 0 {
		t.Fatal("expected non-empty BaseTape")
	}
	if len(rep.Plants) != 0 {
		t.Fatalf("expected 0 plants when Base fails, got %d", len(rep.Plants))
	}
	if rep.KillRate() != 0 {
		t.Fatalf("expected KillRate 0 when Base fails, got %v", rep.KillRate())
	}
}

func TestScoreEmptyPlants(t *testing.T) {
	rep := mutant.Score(stackMachine(false), 20, 1)
	if rep.Base != nil {
		t.Fatalf("unexpected Base failure: %v", rep.Base)
	}
	if rep.KillRate() != 0 {
		t.Fatalf("expected KillRate 0 for empty plants, got %v", rep.KillRate())
	}
	if len(rep.Survivors()) != 0 {
		t.Fatalf("expected no survivors, got %v", rep.Survivors())
	}
}

// lruCache is a bounded LRU cache used as a realistic proving case for
// mutant.Score: weak oracles miss subtle eviction/accounting bugs that a
// full model oracle kills 100%.
type lruCache struct {
	cap   int
	bug   string
	items map[string]*list.Element
	order *list.List // front = MRU, back = LRU
}

type lruEntry struct {
	key string
	val int
}

func newLRU(cap int, bug string) *lruCache {
	return &lruCache{
		cap:   cap,
		bug:   bug,
		items: make(map[string]*list.Element),
		order: list.New(),
	}
}

func (c *lruCache) Get(k string) (int, bool) {
	el, ok := c.items[k]
	if !ok {
		return 0, false
	}
	if c.bug != "no-touch-on-get" {
		c.order.MoveToFront(el)
	}
	return el.Value.(*lruEntry).val, true
}

func (c *lruCache) Put(k string, v int) {
	if el, ok := c.items[k]; ok {
		el.Value.(*lruEntry).val = v
		if c.bug != "overwrite-no-promote" {
			c.order.MoveToFront(el)
		}
		return
	}
	if c.order.Len() >= c.cap {
		var victim *list.Element
		if c.bug == "evict-mru" {
			victim = c.order.Front()
		} else {
			victim = c.order.Back()
		}
		if victim != nil {
			c.order.Remove(victim)
			delete(c.items, victim.Value.(*lruEntry).key)
		}
	}
	el := c.order.PushFront(&lruEntry{key: k, val: v})
	c.items[k] = el
}

func (c *lruCache) Delete(k string) {
	el, ok := c.items[k]
	if !ok {
		return
	}
	delete(c.items, k)
	if c.bug != "delete-leaks-len" {
		c.order.Remove(el)
	}
}

func (c *lruCache) Len() int { return len(c.items) }

type lruState struct {
	sut   *lruCache
	model *lruCache
}

var lruKeys = []string{"a", "b", "c", "d", "e"}

func lruMachine(bug string, fullOracle bool) fuzztape.Machine[*lruState] {
	return fuzztape.Machine[*lruState]{
		MaxOps: 24,
		Init: func(*fuzztape.T) *lruState {
			return &lruState{
				sut:   newLRU(3, bug),
				model: newLRU(3, ""),
			}
		},
		Ops: []fuzztape.Op[*lruState]{
			{
				Name: "put",
				Apply: func(t *fuzztape.T, s *lruState) {
					k := fuzztape.Pick(t, lruKeys)
					v := t.IntN(100)
					s.sut.Put(k, v)
					s.model.Put(k, v)
				},
			},
			{
				Name: "get",
				Apply: func(t *fuzztape.T, s *lruState) {
					k := fuzztape.Pick(t, lruKeys)
					gv, gok := s.sut.Get(k)
					mv, mok := s.model.Get(k)
					if fullOracle {
						if gok != mok || gv != mv {
							t.Fatalf("get(%q) = (%d,%v), want (%d,%v)", k, gv, gok, mv, mok)
						}
					} else if gok && mok && gv != mv {
						// Weak oracle: only checks value equality when both hit;
						// misses eviction-order and capacity-leak bugs.
						t.Fatalf("get(%q) value = %d, want %d", k, gv, mv)
					}
				},
			},
			{
				Name: "delete",
				Apply: func(t *fuzztape.T, s *lruState) {
					k := fuzztape.Pick(t, lruKeys)
					s.sut.Delete(k)
					s.model.Delete(k)
				},
			},
		},
		Check: func(t *fuzztape.T, s *lruState) {
			if s.sut.Len() > 3 {
				t.Fatalf("len %d exceeds capacity 3", s.sut.Len())
			}
			if fullOracle && s.sut.Len() != s.model.Len() {
				t.Fatalf("len = %d, want %d", s.sut.Len(), s.model.Len())
			}
		},
	}
}

func TestScoreLRUProvingCase(t *testing.T) {
	bugs := []string{
		"no-touch-on-get",
		"overwrite-no-promote",
		"evict-mru",
		"delete-leaks-len",
	}

	makePlants := func(fullOracle bool) []mutant.Plant[*lruState] {
		plants := make([]mutant.Plant[*lruState], len(bugs))
		for i, b := range bugs {
			plants[i] = mutant.Plant[*lruState]{Name: b, Machine: lruMachine(b, fullOracle)}
		}
		return plants
	}

	// 1. Weak oracle: base passes, but all 4 eviction/accounting bugs survive.
	weak := mutant.Score(lruMachine("", false), 200, 7, makePlants(false)...)
	if weak.Base != nil {
		t.Fatalf("weak base unexpectedly failed: %v", weak.Base)
	}
	if weak.KillRate() != 0 {
		t.Fatalf("weak oracle KillRate = %v, want 0 (survivors=%v)", weak.KillRate(), weak.Survivors())
	}
	if !slices.Equal(weak.Survivors(), bugs) {
		t.Fatalf("weak oracle Survivors = %v, want %v", weak.Survivors(), bugs)
	}
	t.Logf("weak oracle: kill_rate=%.0f%% survivors=%v", 100*weak.KillRate(), weak.Survivors())

	// 2. Full model oracle: kills all 4 bugs with verified shortest prefix tapes.
	strong := mutant.Score(lruMachine("", true), 200, 7, makePlants(true)...)
	if strong.Base != nil {
		t.Fatalf("strong base unexpectedly failed: %v", strong.Base)
	}
	if strong.KillRate() != 1.0 {
		t.Fatalf("strong oracle KillRate = %v, want 1.0 (survivors=%v)", strong.KillRate(), strong.Survivors())
	}
	for i, k := range strong.Plants {
		if !k.Killed || k.Failure == nil || len(k.Tape) == 0 {
			t.Fatalf("plant %q: invalid kill record %+v", k.Name, k)
		}
		// Verify k.Tape fails the plant and k.Tape[:len-1] passes (shortest prefix).
		m := lruMachine(bugs[i], true)
		if r := m.Exec(k.Tape); r.Failure == nil {
			t.Errorf("plant %q: shortest tape (%d bytes) did not fail on replay", k.Name, len(k.Tape))
		}
		if r := m.Exec(k.Tape[:len(k.Tape)-1]); r.Failure != nil {
			t.Errorf("plant %q: prefix of length %d also failed; tape (%d bytes) not minimal", k.Name, len(k.Tape)-1, len(k.Tape))
		}
		t.Logf("strong oracle killed %q after %d inputs (shortest tape %d bytes): %s", k.Name, k.Tried, len(k.Tape), k.Failure.Message)
	}
}
