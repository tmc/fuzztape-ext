package nvbitcover

import (
	"slices"
	"strings"
	"testing"

	"github.com/tmc/fuzztape/exp/extcoverage"
)

func sampleCoverageMap(hits0, hits1 uint64, extraInstrs int) *CoverageMap {
	m := &CoverageMap{
		Kernels: []*KernelCoverage{
			{
				ID:       0,
				Name:     "nvbittest_ragged_tile",
				Launches: 1,
				Blocks: []BasicBlock{
					{Index: 0, Offset: 0x0, BlockID: BlockID("nvbittest_ragged_tile", 0), InstrCount: 6 + extraInstrs, Hits: hits0},
					{Index: 1, Offset: 0x60, BlockID: BlockID("nvbittest_ragged_tile", 1), InstrCount: 4, Hits: hits1},
				},
			},
		},
	}
	if hits0 > 0 {
		_, next := m.RecordEdge(0, "nvbittest_ragged_tile", 0)
		if hits1 > 0 {
			m.RecordEdge(next, "nvbittest_ragged_tile", 1)
		}
	}
	return m
}

func TestExtCovHappyPathAndSubCapacity(t *testing.T) {
	t.Parallel()

	cm1 := sampleCoverageMap(4, 0, 0)
	cm2 := sampleCoverageMap(1, 9, 0) // different dynamic hits, identical static CFG

	for _, slots := range []int{0, 512, DefaultExtCovSlots} {
		layout := cm1.ExtCovLayout(slots)
		if !strings.HasPrefix(layout.Digest, "sha256:") || len(layout.Digest) != len("sha256:")+64 {
			t.Fatalf("ExtCovLayout(%d).Digest = %q, want sha256:<64-hex>", slots, layout.Digest)
		}
		tab, err := NewExtCovTable(layout)
		if err != nil {
			t.Fatalf("NewExtCovTable(slots=%d): %v", slots, err)
		}
		if err := MarkCoverage(tab, cm1); err != nil {
			t.Fatalf("MarkCoverage(slots=%d, cm1): %v", slots, err)
		}
		if err := MarkCoverage(tab, cm2); err != nil {
			t.Fatalf("MarkCoverage(slots=%d, cm2): %v", slots, err)
		}
	}
}

func TestNewExtCovTableRejectsInvalidCapacity(t *testing.T) {
	t.Parallel()

	for _, slots := range []int{-1, DefaultExtCovSlots + 1} {
		if _, err := NewExtCovTable(extcoverage.Layout{Counters: slots, Digest: "sha256:deadbeef"}); err == nil {
			t.Fatalf("NewExtCovTable(slots=%d) succeeded unexpectedly", slots)
		}
	}
}

func TestMarkCoverageRejectsDigestMismatchAndNil(t *testing.T) {
	t.Parallel()

	cmOrig := sampleCoverageMap(4, 2, 0)
	cmChanged := sampleCoverageMap(4, 2, 1) // static CFG changed

	const slots = 256
	marked := make([]int, slots)
	spy := extcoverage.NewTable(cmOrig.ExtCovLayout(slots), func(i int) {
		marked[i]++
	})

	// Digest mismatch must fail closed without marking any counter.
	if err := MarkCoverage(spy, cmChanged); err == nil {
		t.Fatal("MarkCoverage with mismatched CFG digest succeeded unexpectedly")
	}
	for i, c := range marked {
		if c != 0 {
			t.Fatalf("MarkCoverage marked slot %d (%d times) on digest mismatch", i, c)
		}
	}

	// Nil guards.
	if err := MarkCoverage(nil, cmOrig); err == nil {
		t.Fatal("MarkCoverage(nil, cm) succeeded unexpectedly")
	}
	if err := MarkCoverage(spy, nil); err == nil {
		t.Fatal("MarkCoverage(tab, nil) succeeded unexpectedly")
	}
}

func TestMarkCoverageEmptyAndFoldCountersParity(t *testing.T) {
	t.Parallel()

	const slots = 512

	// Empty CoverageMap marks zero counters cleanly when bound to its own layout.
	var empty CoverageMap
	emptyMarks := 0
	emptySpy := extcoverage.NewTable(empty.ExtCovLayout(slots), func(int) {
		emptyMarks++
	})
	if err := MarkCoverage(emptySpy, &empty); err != nil {
		t.Fatalf("MarkCoverage(empty): %v", err)
	}
	if emptyMarks != 0 {
		t.Fatalf("MarkCoverage(empty) marked %d times, want 0", emptyMarks)
	}

	// Non-empty CoverageMap marks the exact set of nonzero indices from FoldCounters(slots).
	cm := sampleCoverageMap(12, 3, 0)
	wantFolded := cm.FoldCounters(slots)
	gotMarked := make([]bool, slots)
	spy := extcoverage.NewTable(cm.ExtCovLayout(slots), func(i int) {
		gotMarked[i] = true
	})
	if err := MarkCoverage(spy, cm); err != nil {
		t.Fatalf("MarkCoverage(cm): %v", err)
	}

	wantMarked := make([]bool, slots)
	nonZero := 0
	for i, b := range wantFolded {
		if b > 0 {
			wantMarked[i] = true
			nonZero++
		}
	}
	if nonZero == 0 {
		t.Fatal("FoldCounters produced zero nonzero slots for covered map")
	}
	if !slices.Equal(gotMarked, wantMarked) {
		t.Fatal("MarkCoverage marked slots diverged from FoldCounters nonzero slots")
	}
}
