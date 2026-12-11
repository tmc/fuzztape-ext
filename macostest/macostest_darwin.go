//go:build darwin

package macostest

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/tmc/apple/x/axuiautomation"
)

const (
	defaultTimeout = 5 * time.Second
	defaultSettle  = 25 * time.Millisecond
	maxTreeDepth   = 6
	maxTreeNodes   = 80
)

// Trusted reports whether the current process has macOS Accessibility
// permission without prompting the user.
func Trusted() bool {
	return axuiautomation.IsTrustedFresh(false)
}

// App owns a launched macOS application and its accessibility handle.
// The zero value is not usable; construct one with [Launch] and release it
// with [App.Close].
type App struct {
	mu       sync.Mutex
	ax       *axuiautomation.Application
	cache    map[Selector]*axuiautomation.Element
	cmd      *exec.Cmd
	bundleID string
	pid      int32
	timeout  time.Duration
	settle   time.Duration
	closed   bool
}

// Launch starts the application described by cfg, waits for its first window
// to appear in the accessibility tree, and returns an [App] handle.
// Callers must call [App.Close] to quit the launched application.
func Launch(ctx context.Context, cfg Config) (*App, error) {
	if !Trusted() {
		return nil, ErrNotTrusted
	}
	if (cfg.BundleID == "" && cfg.Path == "") || (cfg.BundleID != "" && cfg.Path != "") {
		return nil, errors.New("macostest: launch: set exactly one of BundleID or Path")
	}
	timeout := cfg.Timeout
	if timeout <= 0 {
		timeout = defaultTimeout
	}
	settle := cfg.Settle
	if settle <= 0 {
		settle = defaultSettle
	}

	a := &App{
		cache:    make(map[Selector]*axuiautomation.Element),
		bundleID: cfg.BundleID,
		timeout:  timeout,
		settle:   settle,
	}

	if cfg.Path != "" {
		cmd := exec.Command(cfg.Path, cfg.Args...)
		if len(cfg.Env) > 0 {
			cmd.Env = append(os.Environ(), cfg.Env...)
		}
		if err := cmd.Start(); err != nil {
			return nil, fmt.Errorf("macostest: launch %q: %w", cfg.Path, err)
		}
		a.cmd = cmd
		a.pid = int32(cmd.Process.Pid)
		a.ax = axuiautomation.NewApplicationFromPID(a.pid)
		if a.ax == nil {
			_ = a.Close()
			return nil, fmt.Errorf("macostest: launch %q: create AX application for pid %d", cfg.Path, a.pid)
		}
	} else {
		// Launch in background (-g) so we do not steal focus from other windows.
		if err := exec.CommandContext(ctx, "open", "-g", "-b", cfg.BundleID).Run(); err != nil {
			return nil, fmt.Errorf("macostest: launch bundle %q: %w", cfg.BundleID, err)
		}
		deadline := time.Now().Add(timeout)
		for {
			axApp, err := axuiautomation.NewApplication(cfg.BundleID)
			if err == nil && axApp != nil {
				a.ax = axApp
				a.pid = axApp.PID()
				break
			}
			if time.Now().After(deadline) {
				return nil, fmt.Errorf("macostest: launch bundle %q: timed out waiting for process", cfg.BundleID)
			}
			select {
			case <-ctx.Done():
				return nil, fmt.Errorf("macostest: launch bundle %q: %w", cfg.BundleID, ctx.Err())
			case <-time.After(25 * time.Millisecond):
			}
		}
	}

	if err := a.waitForWindow(ctx); err != nil {
		_ = a.Close()
		return nil, fmt.Errorf("macostest: launch: %w", err)
	}
	return a, nil
}

func (a *App) waitForWindow(ctx context.Context) error {
	deadline := time.Now().Add(a.timeout)
	for {
		wins := a.ax.WindowList()
		if len(wins) > 0 {
			for _, w := range wins {
				w.Release()
			}
			return nil
		}
		if time.Now().After(deadline) {
			return errors.New("timed out waiting for accessibility window")
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(25 * time.Millisecond):
		}
	}
}

// PID returns the launched application's process ID.
func (a *App) PID() int32 {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.pid
}

// Close releases accessibility handles and terminates the launched application.
func (a *App) Close() error {
	a.mu.Lock()
	if a.closed {
		a.mu.Unlock()
		return nil
	}
	a.closed = true
	axApp := a.ax
	a.ax = nil
	cache := a.cache
	a.cache = nil
	cmd := a.cmd
	bundleID := a.bundleID
	pid := a.pid
	a.mu.Unlock()

	for _, elem := range cache {
		elem.Release()
	}
	if axApp != nil {
		axApp.Close()
	}
	if cmd != nil && cmd.Process != nil {
		_ = cmd.Process.Signal(syscall.SIGTERM)
		done := make(chan error, 1)
		go func() { done <- cmd.Wait() }()
		select {
		case <-done:
		case <-time.After(1 * time.Second):
			_ = cmd.Process.Kill()
			<-done
		}
		return nil
	}
	if bundleID != "" {
		// Ask the app to quit cleanly first, then fall back to SIGTERM.
		_ = exec.Command("osascript", "-e", fmt.Sprintf(`tell application id %q to quit`, bundleID)).Run()
		if pid > 0 {
			deadline := time.Now().Add(1 * time.Second)
			for time.Now().Before(deadline) {
				if err := syscall.Kill(int(pid), 0); err != nil {
					return nil
				}
				time.Sleep(25 * time.Millisecond)
			}
			_ = syscall.Kill(int(pid), syscall.SIGTERM)
		}
	}
	return nil
}

func applySelector(q *axuiautomation.ElementQuery, sel Selector) *axuiautomation.ElementQuery {
	if sel.Role != "" {
		q = q.ByRole(sel.Role)
	}
	if sel.Title != "" {
		q = q.ByTitle(sel.Title)
	}
	if sel.Identifier != "" {
		q = q.ByIdentifier(sel.Identifier)
	}
	if sel.Description != "" {
		q = q.ByDescription(sel.Description)
	}
	return q
}

func (a *App) find(sel Selector) (*axuiautomation.Element, error) {
	if a.ax == nil {
		return nil, errors.New("macostest: app is closed")
	}
	// Search windows first to avoid traversing the entire menu bar hierarchy.
	wins := a.ax.WindowList()
	var found *axuiautomation.Element
	for _, w := range wins {
		if found == nil {
			found = applySelector(w.Descendants(), sel).First()
		}
		w.Release()
	}
	if found != nil {
		return found, nil
	}
	elem := applySelector(a.ax.Descendants(), sel).First()
	if elem == nil {
		return nil, fmt.Errorf("%w: %s", ErrNotFound, sel)
	}
	return elem, nil
}

func (a *App) cachedFind(sel Selector) (*axuiautomation.Element, error) {
	if elem, ok := a.cache[sel]; ok && elem != nil {
		if elem.Exists() {
			return elem, nil
		}
		elem.Release()
		delete(a.cache, sel)
	}
	elem, err := a.find(sel)
	if err != nil {
		return nil, err
	}
	a.cache[sel] = elem
	return elem, nil
}

func (a *App) invalidate(sel Selector) {
	if elem, ok := a.cache[sel]; ok {
		elem.Release()
		delete(a.cache, sel)
	}
}

// Press performs AXPress on the first element matching sel.
// It uses AXPress directly and never synthesizes global mouse events, so it
// cannot click other desktop windows.
func (a *App) Press(sel Selector) error {
	a.mu.Lock()
	defer a.mu.Unlock()
	elem, err := a.cachedFind(sel)
	if err != nil {
		return fmt.Errorf("macostest: press %s: %w", sel, err)
	}
	if err := elem.PerformAction("AXPress"); err != nil {
		a.invalidate(sel)
		elem, findErr := a.cachedFind(sel)
		if findErr != nil {
			return fmt.Errorf("macostest: press %s: %w", sel, err)
		}
		if err2 := elem.PerformAction("AXPress"); err2 != nil {
			return fmt.Errorf("macostest: press %s: %w", sel, err2)
		}
	}
	return nil
}

// SetValue sets the AXValue attribute of the first element matching sel.
func (a *App) SetValue(sel Selector, value string) error {
	a.mu.Lock()
	defer a.mu.Unlock()
	elem, err := a.cachedFind(sel)
	if err != nil {
		return fmt.Errorf("macostest: set value %s: %w", sel, err)
	}
	if err := elem.SetValue(value); err != nil {
		a.invalidate(sel)
		elem, findErr := a.cachedFind(sel)
		if findErr != nil {
			return fmt.Errorf("macostest: set value %s: %w", sel, err)
		}
		if err2 := elem.SetValue(value); err2 != nil {
			return fmt.Errorf("macostest: set value %s: %w", sel, err2)
		}
	}
	return nil
}

// Key sets the focused element's value or performs an AX action for simple
// key names without sending global CGEvent keystrokes to other windows.
// Currently supports "return"/"enter" (AXConfirm) and "escape"/"esc" (AXCancel).
func (a *App) Key(name string) error {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.ax == nil {
		return errors.New("macostest: key: app is closed")
	}
	elem := a.ax.FocusedElement()
	if elem == nil {
		return fmt.Errorf("macostest: key %q: no focused element", name)
	}
	defer elem.Release()
	var action string
	switch strings.ToLower(name) {
	case "return", "enter":
		action = "AXConfirm"
	case "escape", "esc":
		action = "AXCancel"
	case "space":
		action = "AXPress"
	default:
		return fmt.Errorf("macostest: key %q: unsupported AX key", name)
	}
	if err := elem.PerformAction(action); err != nil {
		return fmt.Errorf("macostest: key %q (%s): %w", name, action, err)
	}
	return nil
}

// Value returns the AXValue string of the first element matching sel.
func (a *App) Value(sel Selector) (string, error) {
	a.mu.Lock()
	defer a.mu.Unlock()
	elem, err := a.cachedFind(sel)
	if err != nil {
		return "", fmt.Errorf("macostest: value %s: %w", sel, err)
	}
	return elem.Value(), nil
}

// Exists reports whether at least one element matches sel.
func (a *App) Exists(sel Selector) bool {
	a.mu.Lock()
	defer a.mu.Unlock()
	elem, err := a.find(sel)
	if err != nil {
		return false
	}
	elem.Release()
	return true
}

// WaitQuiet polls the trimmed accessibility tree until two consecutive
// snapshots separated by Config.Settle are identical, or ctx/Timeout expires.
func (a *App) WaitQuiet(ctx context.Context) error {
	deadline := time.Now().Add(a.timeout)
	prev := a.Tree()
	for {
		select {
		case <-ctx.Done():
			return fmt.Errorf("macostest: wait quiet: %w", ctx.Err())
		case <-time.After(a.settle):
		}
		cur := a.Tree()
		if cur == prev {
			return nil
		}
		prev = cur
		if time.Now().After(deadline) {
			return errors.New("macostest: wait quiet: timed out")
		}
	}
}

// Tree returns a compact, bounded representation of the application's windows
// and interactive descendants.
func (a *App) Tree() string {
	a.mu.Lock()
	axApp := a.ax
	a.mu.Unlock()
	if axApp == nil {
		return ""
	}
	wins := axApp.WindowList()
	if len(wins) == 0 {
		return "<no windows>"
	}
	var b strings.Builder
	nodes := 0
	for _, w := range wins {
		appendTree(&b, w, 0, &nodes)
		w.Release()
	}
	return strings.TrimRight(b.String(), "\n")
}

func appendTree(b *strings.Builder, elem *axuiautomation.Element, depth int, nodes *int) {
	if elem == nil || depth > maxTreeDepth || *nodes >= maxTreeNodes {
		return
	}
	*nodes++
	role := elem.Role()
	title := elem.Title()
	id := elem.Identifier()
	val := elem.Value()
	desc := elem.Description()

	b.WriteString(strings.Repeat("  ", depth))
	b.WriteString(role)
	if id != "" {
		fmt.Fprintf(b, " id=%s", id)
	}
	if title != "" {
		fmt.Fprintf(b, " title=%q", title)
	}
	if desc != "" && desc != title {
		fmt.Fprintf(b, " desc=%q", desc)
	}
	if val != "" {
		fmt.Fprintf(b, " value=%q", val)
	}
	b.WriteByte('\n')

	if depth == maxTreeDepth || *nodes >= maxTreeNodes {
		return
	}
	children := elem.Children()
	for _, c := range children {
		appendTree(b, c, depth+1, nodes)
		c.Release()
	}
}

// String implements fmt.Stringer by returning the trimmed accessibility tree.
func (a *App) String() string {
	return a.Tree()
}
