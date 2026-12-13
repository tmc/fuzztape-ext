package nvbitcover

import (
	"fmt"

	"github.com/tmc/fuzztape/exp/extcoverage"
)

//go:generate go run github.com/tmc/fuzztape/exp/cmd/covgen -n 4096 -o znvbitcov.go nvbitCov

// DefaultExtCovSlots is the capacity of the generated extcoverage table
// backing [NewExtCovTable].
const DefaultExtCovSlots = 4096

// ExtCovLayout returns an [extcoverage.Layout] for m with slots counters and
// m's static CFG layout digest ("sha256:<hex>").
func (m *CoverageMap) ExtCovLayout(slots int) extcoverage.Layout {
	return extcoverage.Layout{
		Counters: slots,
		Digest:   "sha256:" + m.Digest(),
	}
}

// NewExtCovTable binds the package's generated [extcoverage.Table] to runtime
// layout l. l.Counters must be in [0, DefaultExtCovSlots].
func NewExtCovTable(l extcoverage.Layout) (*extcoverage.Table, error) {
	tab, err := nvbitCov.WithLayout(l)
	if err != nil {
		return nil, fmt.Errorf("nvbitcover: bind extcoverage table: %w", err)
	}
	return tab, nil
}

// MarkCoverage folds m into tab.Layout().Counters bucketed counters and replays
// them into tab via [extcoverage.Table.Mark]. It fails closed without marking
// any counter when m's CFG digest differs from tab.Layout().Digest.
//
// Call MarkCoverage before the fuzz function returns (in a fuzztape.Machine,
// inside an op, Check, or fuzztape.T.Cleanup — never testing.T.Cleanup).
func MarkCoverage(tab *extcoverage.Table, m *CoverageMap) error {
	if tab == nil {
		return fmt.Errorf("nvbitcover: mark coverage: nil table")
	}
	if m == nil {
		return fmt.Errorf("nvbitcover: mark coverage: nil coverage map")
	}
	slots := tab.Layout().Counters
	counters := m.FoldCounters(slots)
	if err := tab.Mark(m.ExtCovLayout(slots), counters); err != nil {
		return fmt.Errorf("nvbitcover: mark coverage: %w", err)
	}
	return nil
}
