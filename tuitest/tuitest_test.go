package tuitest_test

import (
	"context"
	"fmt"
	"os"
	"os/signal"
	"strings"
	"sync"
	"syscall"
	"testing"
	"unsafe"

	"github.com/tmc/fuzztape"
	"github.com/tmc/fuzztape-ext/tuitest"
)

// TestMain dispatches into a tiny in-process interactive TUI app when
// FUZTAPE_TUI_HELPER=1 is set, avoiding any external binary or extra
// dependencies in tui/go.mod.
func TestMain(m *testing.M) {
	if os.Getenv("FUZZTAPE_TUI_HELPER") == "1" {
		runHelperTUI()
		return
	}
	os.Exit(m.Run())
}

// runHelperTUI implements a minimal interactive list/filter/help TUI with
// selectable planted bugs controlled by FUZZTAPE_TUI_BUG:
//   - "resize-corrupt": shrinking to rows<=6 corrupts the selected item index.
//   - "modal-leak": opening help ('?') and closing ('esc') fails to clear the help overlay.
//   - "filter-stale": pressing '/' + filter text + 'esc' fails to restore all items.
//   - "restore-altscreen": exits without leaving alt-screen (\x1b[?1049l).
func runHelperTUI() {
	bug := os.Getenv("FUZZTAPE_TUI_BUG")
	items := []string{"alpha", "beta", "gamma", "delta"}
	sel := 0
	help := false
	filtering := false
	filter := ""

	// Enter alt-screen and hide cursor.
	fmt.Print("\x1b[?1049h\x1b[?25l")
	defer func() {
		fmt.Print("\x1b[?25h")
		if bug != "restore-altscreen" {
			fmt.Print("\x1b[?1049l")
		}
	}()

	// Put stdin into raw-ish non-canonical/no-echo mode.
	fd := int(os.Stdin.Fd())
	restoreRaw := makeRaw(fd)
	defer restoreRaw()

	render := func() {
		var b strings.Builder
		b.WriteString("\x1b[?2026h\x1b[2J\x1b[H")
		if help {
			b.WriteString("HELP: j/k move, / filter, ? help, q quit\r\n")
		}
		if filtering {
			fmt.Fprintf(&b, "FILTER: %s\r\n", filter)
		}
		for i, it := range items {
			if filter != "" && !strings.Contains(it, filter) {
				continue
			}
			marker := "  "
			if i == sel {
				marker = "> "
			}
			fmt.Fprintf(&b, "%s%s\r\n", marker, it)
		}
		b.WriteString("\x1b[?2026l")
		fmt.Print(b.String())
	}

	// The SIGWINCH goroutine and the input loop both change state and
	// draw. Hold mu across each change and its draw, so a frame drawn
	// for old state cannot land after a newer one.
	var mu sync.Mutex
	sigCh := make(chan os.Signal, 4)
	signal.Notify(sigCh, syscall.SIGWINCH)
	go func() {
		for range sigCh {
			mu.Lock()
			var ws struct{ Row, Col, X, Y uint16 }
			_, _, _ = syscall.Syscall6(syscall.SYS_IOCTL, uintptr(fd), uintptr(syscall.TIOCGWINSZ), uintptr(unsafe.Pointer(&ws)), 0, 0, 0)
			if bug == "resize-corrupt" && ws.Row <= 6 {
				sel = len(items) - 1
			}
			render()
			mu.Unlock()
		}
	}()

	mu.Lock()
	render()
	mu.Unlock()
	buf := make([]byte, 16)
	for {
		n, err := os.Stdin.Read(buf)
		if err != nil || n == 0 {
			return
		}
		s := string(buf[:n])
		mu.Lock()
		switch s {
		case "q", "\x03":
			return
		case "j", "\x1b[B":
			if !help && !filtering && sel < len(items)-1 {
				sel++
			}
		case "k", "\x1b[A":
			if !help && !filtering && sel > 0 {
				sel--
			}
		case "?":
			if !filtering {
				help = true
			}
		case "/":
			if !help {
				filtering = true
				filter = ""
			}
		case "\x1b":
			if help {
				if bug != "modal-leak" {
					help = false
				}
			}
			if filtering {
				filtering = false
				if bug != "filter-stale" {
					filter = ""
				}
			}
		default:
			if filtering && len(s) == 1 && s[0] >= 'a' && s[0] <= 'z' {
				filter += s
			}
		}
		render()
		mu.Unlock()
	}
}

func startHelper(t *fuzztape.T, bug string) *tuitest.Term {
	exe, err := os.Executable()
	if err != nil {
		t.Fatalf("executable: %v", err)
	}
	tm, err := tuitest.Start(context.Background(), tuitest.Config{
		Cols: 80,
		Rows: 24,
		Env:  []string{"FUZZTAPE_TUI_HELPER=1", "FUZZTAPE_TUI_BUG=" + bug},
	}, exe)
	if err != nil {
		t.Fatalf("start helper: %v", err)
	}
	t.Cleanup(func() { _ = tm.Close() })
	return tm
}

type helperState struct {
	tm   *tuitest.Term
	sel  int
	help bool
}

func (s *helperState) String() string { return s.tm.String() }

func helperMachine(bug string) fuzztape.Machine[*helperState] {
	return fuzztape.Machine[*helperState]{
		Init: func(t *fuzztape.T) *helperState {
			return &helperState{tm: startHelper(t, bug)}
		},
		Ops: []fuzztape.Op[*helperState]{
			{Name: "down", When: func(s *helperState) bool { return !s.help && s.sel < 3 }, Apply: func(t *fuzztape.T, s *helperState) {
				if err := s.tm.Send(tuitest.Key("down")); err != nil {
					t.Fatalf("down: %v", err)
				}
				s.sel++
			}},
			{Name: "up", When: func(s *helperState) bool { return !s.help && s.sel > 0 }, Apply: func(t *fuzztape.T, s *helperState) {
				if err := s.tm.Send(tuitest.Key("up")); err != nil {
					t.Fatalf("up: %v", err)
				}
				s.sel--
			}},
			{Name: "help-roundtrip", When: func(s *helperState) bool { return !s.help }, Apply: func(t *fuzztape.T, s *helperState) {
				if err := s.tm.Send(tuitest.Key("?")); err != nil {
					t.Fatalf("open help: %v", err)
				}
				if err := s.tm.Send(tuitest.Key("esc")); err != nil {
					t.Fatalf("close help: %v", err)
				}
			}},
			{Name: "filter-cancel", When: func(s *helperState) bool { return !s.help }, Apply: func(t *fuzztape.T, s *helperState) {
				if err := s.tm.Send(tuitest.Key("/")); err != nil {
					t.Fatalf("open filter: %v", err)
				}
				if err := s.tm.Type("z"); err != nil {
					t.Fatalf("type filter: %v", err)
				}
				if err := s.tm.Send(tuitest.Key("esc")); err != nil {
					t.Fatalf("cancel filter: %v", err)
				}
			}},
			{Name: "resize-roundtrip", Apply: func(t *fuzztape.T, s *helperState) {
				if err := s.tm.Resize(40, 6); err != nil {
					t.Fatalf("shrink: %v", err)
				}
				if err := s.tm.Resize(80, 24); err != nil {
					t.Fatalf("restore: %v", err)
				}
			}},
		},
		Check: func(t *fuzztape.T, s *helperState) {
			items := []string{"alpha", "beta", "gamma", "delta"}
			scr := s.tm.Screen()
			if strings.Contains(scr, "HELP:") {
				t.Fatalf("help modal leaked onto screen:\n%s", scr)
			}
			for _, it := range items {
				if !strings.Contains(scr, it) {
					t.Fatalf("item %q missing from screen:\n%s", it, scr)
				}
			}
			wantLine := "> " + items[s.sel]
			if !strings.Contains(scr, wantLine) {
				t.Fatalf("expected %q on screen, got:\n%s", wantLine, scr)
			}
		},
		MaxOps: 12,
	}
}

func TestHelperClean(t *testing.T) {
	helperMachine("").Run(t, 20)
}

func TestPlantedBugsCaught(t *testing.T) {
	for _, tc := range []struct {
		bug     string
		wantMsg string
	}{
		{"resize-corrupt", `expected "> alpha"`},
		{"modal-leak", "help modal leaked"},
		{"filter-stale", `item "alpha" missing`},
	} {
		t.Run(tc.bug, func(t *testing.T) {
			m := helperMachine(tc.bug)
			found := false
			for seed := int64(1); seed <= 20; seed++ {
				res := m.Exec([]byte{byte(seed), byte(seed * 3), byte(seed * 7), 0, 1, 2, 3, 4})
				if res.Failure != nil && strings.Contains(res.Failure.Message, tc.wantMsg) {
					found = true
					break
				}
			}
			if !found {
				t.Fatalf("did not catch planted bug %q", tc.bug)
			}
		})
	}
}

func TestRestoreAltScreenCaught(t *testing.T) {
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	tm, err := tuitest.Start(context.Background(), tuitest.Config{
		Cols: 80,
		Rows: 24,
		Env:  []string{"FUZZTAPE_TUI_HELPER=1", "FUZZTAPE_TUI_BUG=restore-altscreen"},
	}, exe)
	if err != nil {
		t.Fatal(err)
	}
	defer tm.Close()
	err = tm.Quit(context.Background(), tuitest.Key("q"))
	if err == nil || !strings.Contains(err.Error(), "alt-screen still active") {
		t.Fatalf("Quit = %v, want alt-screen restoration error", err)
	}
}
