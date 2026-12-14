//go:build darwin

package macostest_test

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"runtime"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/tmc/apple/appkit"
	"github.com/tmc/apple/corefoundation"
	"github.com/tmc/apple/foundation"
	"github.com/tmc/fuzztape"
	"github.com/tmc/fuzztape-ext/macostest"
)

func TestMain(m *testing.M) {
	if os.Getenv("MACOSTEST_HELPER_APP") == "1" {
		runHelperApp(os.Getenv("MACOSTEST_BUG"))
		os.Exit(0)
	}
	os.Exit(m.Run())
}

// runHelperApp launches a minimal native AppKit window with four buttons
// (+1, -1, Lock, Reset) and two labels (display, status). It never activates
// itself, so it does not steal focus from other desktop windows.
func runHelperApp(bug string) {
	runtime.LockOSThread()

	app := appkit.GetNSApplicationClass().SharedApplication()
	app.SetActivationPolicy(appkit.NSApplicationActivationPolicyAccessory)

	delegate := appkit.NewNSApplicationDelegate(appkit.NSApplicationDelegateConfig{
		ShouldTerminateAfterLastWindowClosed: func(_ appkit.NSApplication) bool { return true },
		DidFinishLaunching: func(_ foundation.NSNotification) {
			buildHelperWindow(bug)
		},
	})
	app.SetDelegate(delegate)
	app.Run()
}

func buildHelperWindow(bug string) {
	window := appkit.NewWindowWithContentRectStyleMaskBackingDefer(
		corefoundation.CGRect{
			Origin: corefoundation.CGPoint{X: 80, Y: 80},
			Size:   corefoundation.CGSize{Width: 320, Height: 220},
		},
		appkit.NSWindowStyleMaskTitled|appkit.NSWindowStyleMaskClosable,
		appkit.NSBackingStoreBuffered,
		false,
	)
	window.SetTitle("macostest counter")

	count := 0
	locked := false

	display := appkit.NewTextFieldLabelWithString("0")
	display.SetAccessibilityIdentifier("display")

	status := appkit.NewTextFieldLabelWithString("unlocked")
	status.SetAccessibilityIdentifier("status")

	syncUI := func() {
		display.SetStringValue(strconv.Itoa(count))
		if locked {
			status.SetStringValue("locked")
		} else {
			status.SetStringValue("unlocked")
		}
	}

	inc := appkit.NewButtonWithTitleTargetAction("+1", nil, 0)
	inc.SetAccessibilityIdentifier("inc")
	inc.SetActionHandler(func() {
		if locked {
			return
		}
		if bug == "overflow-skip" && count == 4 {
			count = 6 // planted bug: skips 5
		} else {
			count++
		}
		syncUI()
	})

	dec := appkit.NewButtonWithTitleTargetAction("-1", nil, 0)
	dec.SetAccessibilityIdentifier("dec")
	dec.SetActionHandler(func() {
		if locked {
			if bug == "lock-leak" {
				// planted bug: decrements even while locked
				if count > 0 {
					count--
				} else {
					count = -1
				}
				syncUI()
			}
			return
		}
		if count > 0 {
			count--
		}
		syncUI()
	})

	lockBtn := appkit.NewButtonWithTitleTargetAction("Lock", nil, 0)
	lockBtn.SetAccessibilityIdentifier("lock")
	lockBtn.SetActionHandler(func() {
		locked = !locked
		syncUI()
	})

	reset := appkit.NewButtonWithTitleTargetAction("Reset", nil, 0)
	reset.SetAccessibilityIdentifier("reset")
	reset.SetActionHandler(func() {
		count = 0
		if bug != "reset-stale" {
			locked = false
		}
		syncUI()
	})

	stack := appkit.NewNSStackView()
	stack.SetOrientation(appkit.NSUserInterfaceLayoutOrientationVertical)
	stack.SetAlignment(appkit.NSLayoutAttributeCenterX)
	stack.SetSpacing(8)
	stack.SetEdgeInsets(foundation.NSEdgeInsets{Top: 12, Left: 12, Bottom: 12, Right: 12})
	stack.AddArrangedSubview(display)
	stack.AddArrangedSubview(status)
	stack.AddArrangedSubview(inc)
	stack.AddArrangedSubview(dec)
	stack.AddArrangedSubview(lockBtn)
	stack.AddArrangedSubview(reset)
	stack.SetTranslatesAutoresizingMaskIntoConstraints(false)

	cv := window.ContentView()
	cv.AddSubview(stack)
	stack.LeadingAnchor().ConstraintEqualToAnchor(cv.LeadingAnchor()).SetActive(true)
	stack.TrailingAnchor().ConstraintEqualToAnchor(cv.TrailingAnchor()).SetActive(true)
	stack.TopAnchor().ConstraintEqualToAnchor(cv.TopAnchor()).SetActive(true)
	stack.BottomAnchor().ConstraintEqualToAnchor(cv.BottomAnchor()).SetActive(true)

	// Show without activating so we never steal focus from other windows.
	window.OrderFrontRegardless()
}

var (
	selDisplay = macostest.Selector{Role: "AXStaticText", Identifier: "display"}
	selStatus  = macostest.Selector{Role: "AXStaticText", Identifier: "status"}
	selInc     = macostest.Selector{Role: "AXButton", Identifier: "inc"}
	selDec     = macostest.Selector{Role: "AXButton", Identifier: "dec"}
	selLock    = macostest.Selector{Role: "AXButton", Identifier: "lock"}
	selReset   = macostest.Selector{Role: "AXButton", Identifier: "reset"}
)

func launchHelper(tb testing.TB, bug string) *macostest.App {
	tb.Helper()
	if !macostest.Trusted() {
		tb.Skip("macOS Accessibility permission not granted")
	}
	exe, err := os.Executable()
	if err != nil {
		tb.Fatalf("os.Executable: %v", err)
	}
	env := []string{"MACOSTEST_HELPER_APP=1"}
	if bug != "" {
		env = append(env, "MACOSTEST_BUG="+bug)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	app, err := macostest.Launch(ctx, macostest.Config{
		Path:    exe,
		Env:     env,
		Timeout: 15 * time.Second,
		Settle:  10 * time.Millisecond,
	})
	if err != nil {
		tb.Fatalf("Launch helper app: %v", err)
	}
	tb.Cleanup(func() { _ = app.Close() })
	return app
}

type counterState struct {
	app    *macostest.App
	count  int
	locked bool
}

func counterMachine(app *macostest.App, bug string) fuzztape.Machine[*counterState] {
	return fuzztape.Machine[*counterState]{
		Init: func(t *fuzztape.T) *counterState {
			// Reset app state cheaply between cases without relaunching.
			if err := app.Press(selReset); err != nil {
				t.Fatalf("reset: %v", err)
			}
			// If testing reset-stale, ensure we start from an unlocked state
			// before the case begins.
			if bug == "reset-stale" {
				st, err := app.Value(selStatus)
				if err == nil && st == "locked" {
					_ = app.Press(selLock)
				}
			}
			return &counterState{app: app}
		},
		Ops: []fuzztape.Op[*counterState]{
			{
				Name: "inc",
				Apply: func(t *fuzztape.T, s *counterState) {
					if err := s.app.Press(selInc); err != nil {
						t.Fatalf("press inc: %v", err)
					}
					if !s.locked {
						s.count++
					}
				},
			},
			{
				Name: "dec",
				Apply: func(t *fuzztape.T, s *counterState) {
					if err := s.app.Press(selDec); err != nil {
						t.Fatalf("press dec: %v", err)
					}
					if !s.locked && s.count > 0 {
						s.count--
					}
				},
			},
			{
				Name: "lock",
				Apply: func(t *fuzztape.T, s *counterState) {
					if err := s.app.Press(selLock); err != nil {
						t.Fatalf("press lock: %v", err)
					}
					s.locked = !s.locked
				},
			},
			{
				Name: "reset",
				Apply: func(t *fuzztape.T, s *counterState) {
					if err := s.app.Press(selReset); err != nil {
						t.Fatalf("press reset: %v", err)
					}
					s.count = 0
					s.locked = false
				},
			},
		},
		Check: func(t *fuzztape.T, s *counterState) {
			gotCount, err := s.app.Value(selDisplay)
			if err != nil {
				t.Fatalf("read display: %v", err)
			}
			wantCount := strconv.Itoa(s.count)
			if gotCount != wantCount {
				t.Fatalf("display mismatch: got %q, want %q\n%v", gotCount, wantCount, s.app)
			}
			gotStatus, err := s.app.Value(selStatus)
			if err != nil {
				t.Fatalf("read status: %v", err)
			}
			wantStatus := "unlocked"
			if s.locked {
				wantStatus = "locked"
			}
			if gotStatus != wantStatus {
				t.Fatalf("status mismatch: got %q, want %q\n%v", gotStatus, wantStatus, s.app)
			}
		},
	}
}

func TestCounterClean(t *testing.T) {
	if testing.Short() {
		t.Skip("skipping AppKit GUI test in short mode")
	}
	if os.Getenv("MACOSTEST_GUI") != "1" {
		t.Skip("set MACOSTEST_GUI=1 to run AppKit GUI tests")
	}
	app := launchHelper(t, "")
	t.Logf("AX tree:\n%v", app)

	// Measure per-case reset cost.
	start := time.Now()
	const resets = 10
	for range resets {
		if err := app.Press(selReset); err != nil {
			t.Fatalf("reset: %v", err)
		}
	}
	t.Logf("reset cost: %v/reset (%d resets)", time.Since(start)/resets, resets)

	m := counterMachine(app, "")
	m.MaxOps = 10
	m.Run(t, 20)
}

func TestPlantedBugChild(t *testing.T) {
	bug := os.Getenv("MACOSTEST_RUN_BUG")
	if bug == "" {
		t.Skip("child helper for TestPlantedBugsCaught")
	}
	t.Chdir(t.TempDir())
	app := launchHelper(t, bug)
	m := counterMachine(app, bug)
	m.MaxOps = 12
	m.Run(t, 60)
}

func TestPlantedBugsCaught(t *testing.T) {
	if testing.Short() {
		t.Skip("skipping AppKit GUI test in short mode")
	}
	if os.Getenv("MACOSTEST_GUI") != "1" {
		t.Skip("set MACOSTEST_GUI=1 to run AppKit GUI tests")
	}
	if !macostest.Trusted() {
		t.Skip("macOS Accessibility permission not granted")
	}
	exe, err := os.Executable()
	if err != nil {
		t.Fatalf("os.Executable: %v", err)
	}
	for _, bug := range []string{"overflow-skip", "lock-leak", "reset-stale"} {
		t.Run(bug, func(t *testing.T) {
			cmd := exec.Command(exe, "-test.v", "-test.run=^TestPlantedBugChild$", "-fuzztape.seed=42")
			cmd.Env = append(os.Environ(), "MACOSTEST_RUN_BUG="+bug)
			out, err := cmd.CombinedOutput()
			if err == nil {
				t.Fatalf("expected planted bug %q to fail, but test passed:\n%s", bug, out)
			}
			s := string(out)
			if !strings.Contains(s, "fuzztape: replay:") {
				t.Fatalf("missing ft1_ replay token for %q:\n%s", bug, s)
			}
			t.Logf("caught %s:\n%s", bug, extractSummary(s))
		})
	}
}

func extractSummary(out string) string {
	var lines []string
	for _, line := range strings.Split(out, "\n") {
		if strings.Contains(line, "mismatch:") ||
			strings.Contains(line, "fuzztape: op sequence") ||
			strings.Contains(line, "fuzztape: replay:") ||
			strings.HasPrefix(strings.TrimSpace(line), "0:") ||
			strings.HasPrefix(strings.TrimSpace(line), "1:") ||
			strings.HasPrefix(strings.TrimSpace(line), "2:") ||
			strings.HasPrefix(strings.TrimSpace(line), "3:") ||
			strings.HasPrefix(strings.TrimSpace(line), "4:") {
			lines = append(lines, line)
		}
	}
	if len(lines) == 0 {
		return fmt.Sprintf("(no summary lines; %d bytes)", len(out))
	}
	return strings.Join(lines, "\n")
}
