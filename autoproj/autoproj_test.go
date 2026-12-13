package autoproj

import (
	"fmt"
	"math/rand/v2"
	"strings"
	"testing"

	"github.com/charmbracelet/bubbles/list"
	"github.com/charmbracelet/bubbles/paginator"
	"github.com/charmbracelet/bubbles/viewport"
	tea "github.com/charmbracelet/bubbletea"
	"github.com/tmc/fuzztape"
)

type testItem struct {
	title, desc string
}

func (i testItem) Title() string       { return i.title }
func (i testItem) Description() string { return i.desc }
func (i testItem) FilterValue() string { return i.title }

func newTestList() list.Model {
	items := []list.Item{
		testItem{"apple", "crisp red fruit"},
		testItem{"apricot", "sweet orange fruit"},
		testItem{"banana", "yellow tropical"},
		testItem{"blueberry", "small blue berry"},
		testItem{"cherry", "tart red drupe"},
		testItem{"date", "sweet palm fruit"},
		testItem{"elderberry", "dark purple berry"},
		testItem{"fig", "soft seeded fruit"},
		testItem{"grape", "vine cluster"},
		testItem{"honeydew", "green melon"},
		testItem{"kiwi", "fuzzy green fruit"},
		testItem{"lemon", "sour yellow citrus"},
	}
	m := list.New(items, list.NewDefaultDelegate(), 60, 14)
	m.Title = "Fruits"
	m.SetShowStatusBar(true)
	m.SetFilteringEnabled(true)
	return m
}

func newTestViewport() viewport.Model {
	m := viewport.New(40, 5)
	lines := make([]string, 20)
	for i := range lines {
		lines[i] = fmt.Sprintf("line %02d: scrollable viewport content", i+1)
	}
	m.SetContent(strings.Join(lines, "\n"))
	return m
}

func hasKey(alpha []KeySpec, name string) bool {
	for _, k := range alpha {
		if k.Name == name {
			return true
		}
	}
	return false
}

func TestProjectAndExtractKeyAlphabet(t *testing.T) {
	lm := newTestList()
	lMode, lCtx := Project(lm)
	lAlpha := ExtractKeyAlphabet(lm)
	if !strings.Contains(lMode, "FilterState=unfiltered") {
		t.Fatalf("list mode missing FilterState=unfiltered: %s", lMode)
	}
	if _, ok := lCtx["Paginator.TotalPages"]; !ok {
		t.Fatalf("list ctx missing Paginator.TotalPages: %+v", lCtx)
	}
	for _, wantKey := range []string{"/", "enter", "esc", "?", "q", "up", "down", "pgdown"} {
		if !hasKey(lAlpha, wantKey) {
			t.Fatalf("list alphabet missing %q: %+v", wantKey, lAlpha)
		}
	}

	vm := newTestViewport()
	vMode, vCtx := Project(vm)
	vAlpha := ExtractKeyAlphabet(vm)
	if !strings.Contains(vMode, "AtTop=true") || !strings.Contains(vMode, "AtBottom=false") {
		t.Fatalf("viewport mode missing AtTop/AtBottom: %s", vMode)
	}
	if vCtx["lines.len"] != 20 || vCtx["Height"] != 5 {
		t.Fatalf("viewport ctx unexpected: %+v", vCtx)
	}
	for _, wantKey := range []string{"pgdown", "space", "f", "pgup", "b", "u", "d", "up", "down"} {
		if !hasKey(vAlpha, wantKey) {
			t.Fatalf("viewport alphabet missing %q: %+v", wantKey, vAlpha)
		}
	}

	pm := paginator.New(paginator.WithTotalPages(4))
	pMode, pCtx := Project(pm)
	pAlpha := ExtractKeyAlphabet(pm)
	if !strings.Contains(pMode, "OnFirstPage=true") {
		t.Fatalf("paginator mode missing OnFirstPage=true: %s", pMode)
	}
	if pCtx["TotalPages"] != 4 {
		t.Fatalf("paginator ctx unexpected: %+v", pCtx)
	}
	for _, wantKey := range []string{"pgup", "left", "h", "pgdown", "right", "l"} {
		if !hasKey(pAlpha, wantKey) {
			t.Fatalf("paginator alphabet missing %q: %+v", wantKey, pAlpha)
		}
	}
}

func verifyChartTokens(t *testing.T, name string, chart *Statechart) {
	t.Helper()
	nonTrivial := 0
	guarded := 0
	for _, e := range chart.Edges {
		if e.Token != "" {
			if _, _, err := fuzztape.DecodeReplayToken(e.Token); err != nil {
				t.Fatalf("%s: DecodeReplayToken(%s->%s via %s): %v", name, e.From, e.To, e.Key, err)
			}
		}
		if e.From != e.To {
			nonTrivial++
		}
		if e.Guard != "true" {
			guarded++
		}
	}
	if len(chart.Modes) < 3 {
		t.Fatalf("%s: expected >=3 modes, got %d", name, len(chart.Modes))
	}
	if guarded == 0 {
		t.Fatalf("%s: expected >=1 autolearned guarded edge, got 0", name)
	}
	keyNames := make([]string, len(chart.Alphabet))
	for i, k := range chart.Alphabet {
		keyNames[i] = k.Name
	}
	t.Logf("%s: keys(%d)=%v", name, len(keyNames), keyNames)
	t.Logf("%s: %d modes, %d edges (%d non-self-loop, %d guarded), %d samples",
		name, len(chart.Modes), len(chart.Edges), nonTrivial, guarded, chart.Samples)
	for _, m := range chart.Modes {
		t.Logf("  [MODE] %s", chart.ShortMode(m))
	}
	for _, e := range chart.Edges {
		if e.Guard != "true" {
			t.Logf("  [GUARDED] %s --[%s | %s]--> %s (count=%d, tok=%s)",
				chart.ShortMode(e.From), e.Key, e.Guard, chart.ShortMode(e.To), e.Count, e.Token)
		}
	}
	t.Logf("\n%s", chart.RenderMermaid())
}

func TestAutoLearnBubblesListStatechart(t *testing.T) {
	chart := LearnAndVerify(t, LearnConfig[list.Model]{
		Init:   newTestList,
		Update: func(m list.Model, msg tea.Msg) (list.Model, tea.Cmd) { return m.Update(msg) },
	})
	verifyChartTokens(t, "bubbles/list.Model", chart)
}

func TestAutoLearnBubblesViewportStatechart(t *testing.T) {
	chart := LearnAndVerify(t, LearnConfig[viewport.Model]{
		Init:   newTestViewport,
		Update: func(m viewport.Model, msg tea.Msg) (viewport.Model, tea.Cmd) { return m.Update(msg) },
	})
	verifyChartTokens(t, "bubbles/viewport.Model", chart)
}

func TestFailFirstDetectsBrokenGuard(t *testing.T) {
	checkFailFirst := func(t *testing.T, label string, initFn func() any) {}
	_ = checkFailFirst

	runFailFirst(t, "list.Model", newTestList, func(m list.Model, msg tea.Msg) (list.Model, tea.Cmd) { return m.Update(msg) })
	runFailFirst(t, "viewport.Model", newTestViewport, func(m viewport.Model, msg tea.Msg) (viewport.Model, tea.Cmd) { return m.Update(msg) })
}

func runFailFirst[M any](t *testing.T, name string, initFn func() M, updateFn func(M, tea.Msg) (M, tea.Cmd)) {
	t.Helper()
	t.Run(name, func(t *testing.T) {
		proj := DefaultProjector
		alphabet := proj.ExtractKeyAlphabet(initFn())
		var samples []Sample
		witnesses := make(map[string][]byte)
		learnM := BuildMachine(initFn, updateFn, proj, alphabet, func(_ *fuzztape.T, from, key string, ctx map[string]int, to string) {
			samples = append(samples, Sample{From: from, Key: key, Ctx: ctx, To: to})
		})
		learnM.Run(t, 800)
		chart := SynthesizeChart(samples, witnesses, alphabet, nil)

		corrupted := false
		for i := range chart.Edges {
			if chart.Edges[i].Guard != "true" {
				orig := chart.Edges[i].Pred
				chart.Edges[i].Pred = func(c map[string]int) bool { return !orig(c) }
				corrupted = true
				break
			}
		}
		if !corrupted {
			t.Fatalf("%s: expected at least one guarded edge to corrupt", name)
		}

		verifyM := BuildMachine(initFn, updateFn, proj, alphabet, func(ft *fuzztape.T, from, key string, ctx map[string]int, to string) {
			pred, ok := chart.Predict(from, key, ctx)
			if !ok || pred != to {
				ft.Fatalf("mismatch: from=%s key=%s got=%s pred=%s", chart.ShortMode(from), key, chart.ShortMode(to), chart.ShortMode(pred))
			}
		})
		caught := false
		rng := rand.New(rand.NewPCG(1, 2))
		for range 1000 {
			data := make([]byte, 16)
			for i := range data {
				data[i] = byte(rng.Uint32())
			}
			if r := verifyM.Exec(data); r.Failure != nil {
				caught = true
				shrunk := verifyM.Shrink(data, nil)
				t.Logf("%s fail-first caught corrupted guard (shrunk %d->%d B): %s", name, len(data), len(shrunk), r.Failure.Message)
				break
			}
		}
		if !caught {
			t.Fatalf("%s: CEGIS verifier failed to catch corrupted guard", name)
		}
	})
}

func newTestPaginator() paginator.Model {
	p := paginator.New()
	p.SetTotalPages(4)
	return p
}

// TestAutoLearnBubblesPaginatorStatechart learns the paginator's first/last
// page modes and their Page guards, and prints the chart as Mermaid with -v.
func TestAutoLearnBubblesPaginatorStatechart(t *testing.T) {
	chart := LearnAndVerify(t, LearnConfig[paginator.Model]{
		Init:   newTestPaginator,
		Update: func(m paginator.Model, msg tea.Msg) (paginator.Model, tea.Cmd) { return m.Update(msg) },
	})
	verifyChartTokens(t, "bubbles/paginator.Model", chart)
}
