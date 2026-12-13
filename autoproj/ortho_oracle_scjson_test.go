package autoproj

import (
	"encoding/json"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"testing"

	"github.com/charmbracelet/bubbles/list"
	"github.com/charmbracelet/bubbles/viewport"
	tea "github.com/charmbracelet/bubbletea"
	"github.com/tmc/fuzztape"
)

func verifySCJSONBytes(t *testing.T, label string, data []byte) scDocument {
	t.Helper()
	var doc scDocument
	if err := json.Unmarshal(data, &doc); err != nil {
		t.Fatalf("%s: invalid JSON: %v\n%s", label, err, string(data))
	}
	if doc.Name == "" {
		t.Fatalf("%s: empty name", label)
	}
	if doc.RootState.Label == "" || doc.RootState.Type == "" {
		t.Fatalf("%s: invalid rootState: %+v", label, doc.RootState)
	}
	if len(doc.Transitions) == 0 {
		t.Fatalf("%s: expected non-empty transitions", label)
	}
	if len(doc.Events) == 0 {
		t.Fatalf("%s: expected non-empty declared events", label)
	}

	// Verify events are sorted and cover all transition events.
	declared := make(map[string]bool, len(doc.Events))
	eventNames := make([]string, len(doc.Events))
	for i, ev := range doc.Events {
		if ev.Label == "" {
			t.Fatalf("%s: empty event label at %d", label, i)
		}
		declared[ev.Label] = true
		eventNames[i] = ev.Label
	}
	if !sort.StringsAreSorted(eventNames) {
		t.Fatalf("%s: events not sorted: %v", label, eventNames)
	}
	for i, tr := range doc.Transitions {
		if tr.Event != "" && !declared[tr.Event] {
			t.Fatalf("%s: transition %d references undeclared event %q", label, i, tr.Event)
		}
		if len(tr.From) == 0 || len(tr.To) == 0 {
			t.Fatalf("%s: transition %d has empty from/to: %+v", label, i, tr)
		}
	}
	return doc
}

func TestFactorRegionsAndSCJSON(t *testing.T) {
	tmpDir := t.TempDir()

	t.Run("bubbles/list.Model", func(t *testing.T) {
		chart := LearnAndVerify(t, LearnConfig[list.Model]{
			Init:   newTestList,
			Update: func(m list.Model, msg tea.Msg) (list.Model, tea.Cmd) { return m.Update(msg) },
		})

		oc := FactorRegions(chart)
		oc.Name = "bubbles_list_ortho"

		if len(oc.Regions) < 2 {
			t.Fatalf("expected >=2 orthogonal regions for list.Model (FilterState x Help.ShowAll), got %d:\n%s",
				len(oc.Regions), oc.String())
		}

		// Expect a Help.ShowAll region and a FilterState region.
		var hasHelp, hasFilter, hasCrossGuard bool
		for _, r := range oc.Regions {
			if r.Name == "Help.ShowAll" {
				hasHelp = true
			}
			if r.Name == "FilterState" {
				hasFilter = true
			}
			for _, tr := range r.Transitions {
				if strings.Contains(tr.CrossGuard.Expr, "in(") {
					hasCrossGuard = true
				}
			}
		}
		for _, tr := range oc.SuperTransitions {
			if strings.Contains(tr.CrossGuard.Expr, "in(") {
				hasCrossGuard = true
			}
		}
		if !hasHelp || !hasFilter {
			t.Fatalf("expected FilterState and Help.ShowAll regions, got:\n%s", oc.String())
		}
		if !hasCrossGuard {
			t.Fatalf("expected at least one cross-region guard in(...) / !in(...), got:\n%s", oc.Mermaid())
		}

		mermaid := oc.Mermaid()
		if !strings.Contains(mermaid, "stateDiagram-v2") || !strings.Contains(mermaid, "--") {
			t.Fatalf("unexpected orthogonal Mermaid:\n%s", mermaid)
		}

		flatJSON, err := chart.SCJSON()
		if err != nil {
			t.Fatalf("chart.SCJSON(): %v", err)
		}
		verifySCJSONBytes(t, "list flat", flatJSON)
		if err := os.WriteFile(filepath.Join(tmpDir, "list_flat.scjson"), flatJSON, 0o644); err != nil {
			t.Fatal(err)
		}

		orthoJSON, err := oc.SCJSON()
		if err != nil {
			t.Fatalf("oc.SCJSON(): %v", err)
		}
		doc := verifySCJSONBytes(t, "list ortho", orthoJSON)
		if doc.RootState.Children[0].Type != "STATE_TYPE_AND" {
			t.Fatalf("expected Active to be STATE_TYPE_AND, got %s", doc.RootState.Children[0].Type)
		}
		if err := os.WriteFile(filepath.Join(tmpDir, "list_ortho.scjson"), orthoJSON, 0o644); err != nil {
			t.Fatal(err)
		}

		t.Logf("%s", oc.String())
		t.Logf("\n%s", mermaid)
	})

	t.Run("bubbles/viewport.Model", func(t *testing.T) {
		chart := LearnAndVerify(t, LearnConfig[viewport.Model]{
			Init:   newTestViewport,
			Update: func(m viewport.Model, msg tea.Msg) (viewport.Model, tea.Cmd) { return m.Update(msg) },
		})

		oc := FactorRegions(chart)
		oc.Name = "bubbles_viewport_ortho"
		if len(oc.Regions) == 0 {
			t.Fatalf("expected >=1 region for viewport.Model, got 0")
		}

		flatJSON, err := chart.SCJSON()
		if err != nil {
			t.Fatalf("chart.SCJSON(): %v", err)
		}
		verifySCJSONBytes(t, "viewport flat", flatJSON)
		if err := os.WriteFile(filepath.Join(tmpDir, "viewport_flat.scjson"), flatJSON, 0o644); err != nil {
			t.Fatal(err)
		}

		orthoJSON, err := oc.SCJSON()
		if err != nil {
			t.Fatalf("oc.SCJSON(): %v", err)
		}
		verifySCJSONBytes(t, "viewport ortho", orthoJSON)
		if err := os.WriteFile(filepath.Join(tmpDir, "viewport_ortho.scjson"), orthoJSON, 0o644); err != nil {
			t.Fatal(err)
		}

		t.Logf("%s", oc.String())
	})
}

// listTeaModel wraps list.Model as a tea.Model with an optional planted mutant.
type listTeaModel struct {
	list.Model
	mutant string
}

func (a listTeaModel) Init() tea.Cmd { return nil }
func (a listTeaModel) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	if km, ok := msg.(tea.KeyMsg); ok {
		switch a.mutant {
		case "help_in_filtering":
			if a.FilterState() == list.Filtering && km.String() == "?" {
				a.Help.ShowAll = !a.Help.ShowAll
				return a, nil
			}
		case "swallow_help":
			if km.String() == "?" {
				return a, nil
			}
		}
	}
	var cmd tea.Cmd
	a.Model, cmd = a.Model.Update(msg)
	return a, cmd
}

// viewportTeaModel wraps viewport.Model as a tea.Model with an optional planted mutant.
type viewportTeaModel struct {
	viewport.Model
	mutant string
}

func (a viewportTeaModel) Init() tea.Cmd { return nil }
func (a viewportTeaModel) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	if km, ok := msg.(tea.KeyMsg); ok {
		switch a.mutant {
		case "swallow_pgdown":
			if km.Type == tea.KeyPgDown {
				return a, nil
			}
		}
	}
	var cmd tea.Cmd
	a.Model, cmd = a.Model.Update(msg)
	return a, cmd
}

func TestOracleCatchesPlantedMutants(t *testing.T) {
	t.Run("bubbles/list.Model", func(t *testing.T) {
		cleanInit := func() tea.Model { return listTeaModel{Model: newTestList()} }
		proj := Projector{KeyDepth: 3}
		baseline := LearnAndVerify(t, LearnConfig[tea.Model]{
			Init:      cleanInit,
			Update:    func(m tea.Model, msg tea.Msg) (tea.Model, tea.Cmd) { return m.Update(msg) },
			Projector: proj,
		})

		// Unmodified model MUST pass VerifyOracle.
		VerifyOracle(t, baseline, cleanInit, OracleConfig{
			Projector: proj,
			Cases:     500,
		})

		// Planted mutants MUST be killed with a decodable ft1_ token and non-empty ChartDiff.
		for _, mutant := range []string{"swallow_help", "help_in_filtering"} {
			t.Run(mutant, func(t *testing.T) {
				mutantInit := func() tea.Model { return listTeaModel{Model: newTestList(), mutant: mutant} }
				res := CheckOracle(baseline, mutantInit, OracleConfig{
					Projector:     proj,
					Cases:         1500,
					LearnDiffRuns: 500,
					TestName:      t.Name(),
				})
				if res.Passed {
					t.Fatalf("oracle failed to catch planted mutant %q after %d cases", mutant, res.CasesChecked)
				}
				if _, _, err := fuzztape.DecodeReplayToken(res.Token); err != nil {
					t.Fatalf("mutant %q: invalid ft1_ token %q: %v", mutant, res.Token, err)
				}
				if res.Diff.Empty() {
					t.Fatalf("mutant %q: expected non-empty ChartDiff", mutant)
				}
				t.Logf("[%s] KILLED in %d cases (shrunk %d->%d B)\n  token: %s\n  fail:  %s\n  diff:\n%s",
					mutant, res.CasesChecked, res.RawLen, len(res.Shrunk), res.Token, res.Failure, res.Diff.Format(baseline))
			})
		}
	})

	t.Run("bubbles/viewport.Model", func(t *testing.T) {
		cleanInit := func() tea.Model { return viewportTeaModel{Model: newTestViewport()} }
		proj := Projector{KeyDepth: 3}
		baseline := LearnAndVerify(t, LearnConfig[tea.Model]{
			Init:        cleanInit,
			Update:      func(m tea.Model, msg tea.Msg) (tea.Model, tea.Cmd) { return m.Update(msg) },
			Projector:   proj,
			ExploreRuns: 4000,
			VerifyCases: 4000,
		})

		// Unmodified model MUST pass VerifyOracle.
		VerifyOracle(t, baseline, cleanInit, OracleConfig{
			Projector: proj,
			Cases:     500,
		})

		// Planted mutant MUST be killed with a decodable ft1_ token and non-empty ChartDiff.
		mutantInit := func() tea.Model { return viewportTeaModel{Model: newTestViewport(), mutant: "swallow_pgdown"} }
		res := CheckOracle(baseline, mutantInit, OracleConfig{
			Projector:     proj,
			Cases:         1000,
			LearnDiffRuns: 400,
			TestName:      t.Name(),
		})
		if res.Passed {
			t.Fatalf("oracle failed to catch planted mutant swallow_pgdown after %d cases", res.CasesChecked)
		}
		if _, _, err := fuzztape.DecodeReplayToken(res.Token); err != nil {
			t.Fatalf("invalid ft1_ token %q: %v", res.Token, err)
		}
		if res.Diff.Empty() {
			t.Fatal("expected non-empty ChartDiff for swallow_pgdown mutant")
		}
		t.Logf("[swallow_pgdown] KILLED in %d cases (shrunk %d->%d B)\n  token: %s\n  fail:  %s\n  diff:\n%s",
			res.CasesChecked, res.RawLen, len(res.Shrunk), res.Token, res.Failure, res.Diff.Format(baseline))
	})
}

func TestDiffChartsTable(t *testing.T) {
	e1 := LearnedEdge{From: "A=0", Key: "k", To: "A=1", Guard: "true"}
	e2 := LearnedEdge{From: "A=1", Key: "k", To: "A=0", Guard: "true"}
	e3 := LearnedEdge{From: "A=1", Key: "k", To: "Quit", Guard: "true"}

	cases := []struct {
		name        string
		base, cand  *Statechart
		wantRemoved int
		wantAdded   int
	}{
		{
			name:        "identical",
			base:        &Statechart{Modes: []string{"A=0", "A=1"}, Edges: []LearnedEdge{e1, e2}},
			cand:        &Statechart{Modes: []string{"A=0", "A=1"}, Edges: []LearnedEdge{e1, e2}},
			wantRemoved: 0,
			wantAdded:   0,
		},
		{
			name:        "edge_replaced",
			base:        &Statechart{Modes: []string{"A=0", "A=1"}, Edges: []LearnedEdge{e1, e2}},
			cand:        &Statechart{Modes: []string{"A=0", "A=1", "Quit"}, Edges: []LearnedEdge{e1, e3}},
			wantRemoved: 1,
			wantAdded:   1,
		},
		{
			name:        "nil_baseline",
			base:        nil,
			cand:        &Statechart{Modes: []string{"A=0", "A=1"}, Edges: []LearnedEdge{e1}},
			wantRemoved: 0,
			wantAdded:   1,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			d := DiffCharts(tc.base, tc.cand)
			if len(d.Removed) != tc.wantRemoved || len(d.Added) != tc.wantAdded {
				t.Fatalf("got (-%d, +%d), want (-%d, +%d):\n%s",
					len(d.Removed), len(d.Added), tc.wantRemoved, tc.wantAdded, d.String())
			}
			if (tc.wantRemoved == 0 && tc.wantAdded == 0) != d.Empty() {
				t.Fatalf("Empty() = %v, mismatch", d.Empty())
			}
		})
	}
}
