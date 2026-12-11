package tviewtest

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/gdamore/tcell/v2"
	"github.com/rivo/tview"
	"github.com/tmc/fuzztape"
	"github.com/tmc/fuzztape-exp/tuitest"
)

func TestMain(m *testing.M) {
	if os.Getenv("FUZZTAPE_TVIEW_APP") == "1" {
		runTviewApp()
		return
	}
	os.Exit(m.Run())
}

// runTviewApp runs a real rivo/tview application (List + Pages help modal)
// with an optional planted bug (FUZZTAPE_TVIEW_BUG=help-stuck).
func runTviewApp() {
	bug := os.Getenv("FUZZTAPE_TVIEW_BUG")
	app := tview.NewApplication()
	list := tview.NewList().
		AddItem("alpha", "", 0, nil).
		AddItem("beta", "", 0, nil).
		AddItem("gamma", "", 0, nil).
		AddItem("delta", "", 0, nil)
	list.ShowSecondaryText(false)
	list.SetBorder(true).SetTitle("Items")

	modal := tview.NewModal().
		SetText("HELP: press Esc to close").
		AddButtons([]string{"Close"}).
		SetDoneFunc(func(int, string) {})

	pages := tview.NewPages().
		AddPage("main", list, true, true).
		AddPage("help", modal, true, false)

	inHelp := false
	app.SetInputCapture(func(ev *tcell.EventKey) *tcell.EventKey {
		switch {
		case ev.Key() == tcell.KeyCtrlC || (!inHelp && ev.Rune() == 'q'):
			app.Stop()
			return nil
		case !inHelp && ev.Rune() == '?':
			inHelp = true
			pages.ShowPage("help")
			return nil
		case inHelp && ev.Key() == tcell.KeyEscape:
			if bug != "help-stuck" {
				inHelp = false
				pages.HidePage("help")
			}
			return nil
		}
		return ev
	})

	if err := app.SetRoot(pages, true).Run(); err != nil {
		fmt.Fprintf(os.Stderr, "tview: %v\n", err)
		os.Exit(1)
	}
}

type tviewState struct {
	tm *tuitest.Term
}

func (s *tviewState) String() string { return s.tm.String() }

func tviewMachine(bug string) fuzztape.Machine[*tviewState] {
	return fuzztape.Machine[*tviewState]{
		Init: func(t *fuzztape.T) *tviewState {
			exe, err := os.Executable()
			if err != nil {
				t.Fatalf("executable: %v", err)
			}
			tm, err := tuitest.Start(context.Background(), tuitest.Config{
				Cols: 80,
				Rows: 24,
				Env:  []string{"FUZZTAPE_TVIEW_APP=1", "FUZZTAPE_TVIEW_BUG=" + bug},
			}, exe)
			if err != nil {
				t.Fatalf("start tview: %v", err)
			}
			t.Cleanup(func() { _ = tm.Close() })
			return &tviewState{tm: tm}
		},
		Ops: []fuzztape.Op[*tviewState]{
			tuitest.KeyOp("nav", func(s *tviewState) *tuitest.Term { return s.tm }, "down", "up"),
			{Name: "help-roundtrip", Apply: func(t *fuzztape.T, s *tviewState) {
				if err := s.tm.Send(tuitest.Key("?")); err != nil {
					t.Fatalf("open help: %v", err)
				}
				if err := s.tm.Send(tuitest.Key("esc")); err != nil {
					t.Fatalf("close help: %v", err)
				}
			}},
			{Name: "resize-roundtrip", Apply: func(t *fuzztape.T, s *tviewState) {
				if err := s.tm.Resize(60, 14); err != nil {
					t.Fatalf("shrink: %v", err)
				}
				if err := s.tm.Resize(80, 24); err != nil {
					t.Fatalf("restore: %v", err)
				}
			}},
		},
		Check: func(t *fuzztape.T, s *tviewState) {
			scr := s.tm.Screen()
			if strings.Contains(scr, "HELP: press Esc") {
				t.Fatalf("help modal stuck on screen:\n%s", scr)
			}
			if !strings.Contains(scr, "Items") || !strings.Contains(scr, "alpha") {
				t.Fatalf("main list missing from screen:\n%s", scr)
			}
		},
		MaxOps: 10,
	}
}

func TestTviewClean(t *testing.T) {
	start := time.Now()
	tviewMachine("").Run(t, 20)
	t.Logf("tview clean: 20 cases in %v (%v/case)", time.Since(start), time.Since(start)/20)
}

func TestTviewShrinkChild(t *testing.T) {
	bug := os.Getenv("FUZZTAPE_TVIEW_SHRINK_BUG")
	if bug == "" {
		t.Skip("child helper for TestTviewPlantedBugShrinks")
	}
	t.Chdir(t.TempDir())
	tviewMachine(bug).Run(t, 30)
}

func TestTviewPlantedBugShrinks(t *testing.T) {
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	opsRE := regexp.MustCompile(`op sequence \((\d+) ops\):`)
	const seeds = 5
	detected := 0
	var lens []int
	var totalWall time.Duration
	for s := 1; s <= seeds; s++ {
		start := time.Now()
		cmd := exec.Command(exe, "-test.run=^TestTviewShrinkChild$", "-test.v", fmt.Sprintf("-fuzztape.seed=%d", s))
		cmd.Env = append(os.Environ(), "FUZZTAPE_TVIEW_SHRINK_BUG=help-stuck")
		outBytes, err := cmd.CombinedOutput()
		totalWall += time.Since(start)
		out := string(outBytes)
		if err != nil && strings.Contains(out, "help modal stuck") {
			detected++
			if m := opsRE.FindStringSubmatch(out); m != nil {
				nOps, _ := strconv.Atoi(m[1])
				lens = append(lens, nOps)
			}
		}
	}
	if detected != seeds {
		t.Fatalf("tview help-stuck: detected %d/%d", detected, seeds)
	}
	slices.Sort(lens)
	t.Logf("tview help-stuck: detected=%d/%d median_shrunk_ops=%d lens=%v avg_wall=%v",
		detected, seeds, lens[len(lens)/2], lens, totalWall/seeds)
}
