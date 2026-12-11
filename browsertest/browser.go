package browsertest

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"runtime"
	"sync"
	"time"

	"github.com/chromedp/chromedp"
)

const defaultActionTimeout = 10 * time.Second

// FindBrowser locates a Chromium-family executable suitable for headless
// automation. It checks FUZZTAPE_BROWSER first, prefers Brave Browser on
// macOS, and falls back to Chrome or Chromium on PATH.
func FindBrowser() (string, error) {
	if env := os.Getenv("FUZZTAPE_BROWSER"); env != "" {
		if _, err := os.Stat(env); err != nil {
			return "", fmt.Errorf("browser: FUZZTAPE_BROWSER %q: %w", env, err)
		}
		return env, nil
	}

	if runtime.GOOS == "darwin" {
		macCandidates := []string{
			"/Applications/Brave Browser.app/Contents/MacOS/Brave Browser",
			"/Applications/Google Chrome.app/Contents/MacOS/Google Chrome",
			"/Applications/Chromium.app/Contents/MacOS/Chromium",
		}
		for _, p := range macCandidates {
			if _, err := os.Stat(p); err == nil {
				return p, nil
			}
		}
	}

	pathCandidates := []string{
		"brave-browser",
		"brave",
		"google-chrome",
		"google-chrome-stable",
		"chromium",
		"chromium-browser",
	}
	for _, name := range pathCandidates {
		if p, err := exec.LookPath(name); err == nil {
			return p, nil
		}
	}

	return "", errors.New("browser: no Brave, Chrome, or Chromium executable found")
}

// Browser manages a single headless browser process and tab for reuse
// across fuzztape cases.
type Browser struct {
	execPath    string
	userDataDir string
	allocCancel context.CancelFunc
	tabCtx      context.Context
	tabCancel   context.CancelFunc
	resetSeq    int
}

// Open launches a headless browser using [FindBrowser] and an isolated
// temporary user-data directory. Call [Browser.Close] when finished.
func Open() (*Browser, error) {
	execPath, err := FindBrowser()
	if err != nil {
		return nil, err
	}
	userDataDir, err := os.MkdirTemp("", "fuzztape-browser-*")
	if err != nil {
		return nil, fmt.Errorf("browser: create temp profile: %w", err)
	}

	opts := append(chromedp.DefaultExecAllocatorOptions[:],
		chromedp.ExecPath(execPath),
		chromedp.UserDataDir(userDataDir),
		chromedp.Headless,
		chromedp.DisableGPU,
		chromedp.NoFirstRun,
		chromedp.NoDefaultBrowserCheck,
		chromedp.Flag("disable-background-networking", true),
		chromedp.Flag("disable-background-timer-throttling", true),
		chromedp.Flag("disable-component-update", true),
		chromedp.Flag("disable-default-apps", true),
		chromedp.Flag("disable-extensions", true),
		chromedp.Flag("disable-renderer-backgrounding", true),
		chromedp.Flag("disable-sync", true),
		chromedp.Flag("metrics-recording-only", true),
		chromedp.Flag("mute-audio", true),
		chromedp.Flag("no-pings", true),
	)

	allocCtx, allocCancel := chromedp.NewExecAllocator(context.Background(), opts...)
	tabCtx, tabCancel := chromedp.NewContext(allocCtx)

	b := &Browser{
		execPath:    execPath,
		userDataDir: userDataDir,
		allocCancel: allocCancel,
		tabCtx:      tabCtx,
		tabCancel:   tabCancel,
	}

	// The first chromedp.Run call binds the browser process lifecycle to
	// the context passed in, so it must use tabCtx directly rather than a
	// short-lived child timeout context.
	if err := chromedp.Run(tabCtx); err != nil {
		_ = b.Close()
		return nil, fmt.Errorf("browser: launch %q: %w", execPath, err)
	}
	return b, nil
}

// ExecPath reports the browser binary path launched by Open.
func (b *Browser) ExecPath() string { return b.execPath }

// Context returns the underlying chromedp tab context.
func (b *Browser) Context() context.Context { return b.tabCtx }

// Close shuts down the browser process and removes its temporary profile.
func (b *Browser) Close() error {
	if b.tabCancel != nil {
		b.tabCancel()
	}
	if b.allocCancel != nil {
		b.allocCancel()
	}
	if b.userDataDir != "" {
		return os.RemoveAll(b.userDataDir)
	}
	return nil
}

// Run executes chromedp actions with a default timeout.
func (b *Browser) Run(actions ...chromedp.Action) error {
	return b.RunTimeout(defaultActionTimeout, actions...)
}

// RunTimeout executes chromedp actions bounded by timeout.
func (b *Browser) RunTimeout(timeout time.Duration, actions ...chromedp.Action) error {
	ctx, cancel := context.WithTimeout(b.tabCtx, timeout)
	defer cancel()
	return chromedp.Run(ctx, actions...)
}

// Reset clears browser page state by loading targetURL fresh and
// clearing Web Storage.
func (b *Browser) Reset(targetURL string) error {
	b.resetSeq++
	u, err := url.Parse(targetURL)
	if err != nil {
		return fmt.Errorf("browser: parse url %q: %w", targetURL, err)
	}
	q := u.Query()
	q.Set("_ft", fmt.Sprintf("%d", b.resetSeq))
	u.RawQuery = q.Encode()
	return b.Run(
		chromedp.Navigate(u.String()),
		chromedp.Evaluate(`(() => { try { localStorage.clear(); sessionStorage.clear(); } catch (e) {} })()`, nil),
	)
}

// Click dispatches a DOM click event on the first element matching the CSS selector.
func (b *Browser) Click(selector string) error {
	js := fmt.Sprintf(`(() => { const el = document.querySelector(%q); if (!el) throw new Error("missing selector: " + %q); el.click(); })()`, selector, selector)
	return b.Eval(js, nil)
}

// Text reads the text content of the first element matching selector.
func (b *Browser) Text(selector string) (string, error) {
	var out string
	err := b.Run(chromedp.Text(selector, &out, chromedp.ByQuery))
	return out, err
}

// Attr reads an attribute value from the first element matching selector.
func (b *Browser) Attr(selector, name string) (string, bool, error) {
	var val string
	var ok bool
	err := b.Run(chromedp.AttributeValue(selector, name, &val, &ok, chromedp.ByQuery))
	return val, ok, err
}

// Eval evaluates a JavaScript expression and decodes the result into res.
func (b *Browser) Eval(expr string, res any) error {
	return b.Run(chromedp.Evaluate(expr, res))
}

// WaitJS evaluates a boolean JavaScript expression until it returns true
// or timeout elapses.
func (b *Browser) WaitJS(expr string, timeout time.Duration) error {
	deadline := time.Now().Add(timeout)
	for {
		var ok bool
		if err := b.Eval(expr, &ok); err != nil {
			return fmt.Errorf("browser: wait js %q: %w", expr, err)
		}
		if ok {
			return nil
		}
		if time.Now().After(deadline) {
			return fmt.Errorf("browser: timed out waiting for %q", expr)
		}
		time.Sleep(2 * time.Millisecond)
	}
}

// PendingInfo describes a single gated HTTP request waiting to be delivered.
type PendingInfo struct {
	ID    int
	Path  string
	Query url.Values
}

type pendingReq struct {
	info    PendingInfo
	release chan bool
	done    chan struct{}
}

// Gate intercepts HTTP requests on an httptest.Server and holds each
// response until a fuzztape operation explicitly releases it via Deliver.
// A zero Gate is not usable; construct one with [NewGate].
type Gate struct {
	mu      sync.Mutex
	arrived int
	pending []*pendingReq
	notify  chan struct{}
}

// NewGate constructs an empty Gate.
func NewGate() *Gate {
	return &Gate{
		notify: make(chan struct{}),
	}
}

func (g *Gate) broadcastLocked() {
	close(g.notify)
	g.notify = make(chan struct{})
}

// Wrap returns an http.Handler that parks incoming requests in the gate
// until Deliver or Reset releases them, then delegates released requests
// to h.
func (g *Gate) Wrap(h http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		g.mu.Lock()
		g.arrived++
		req := &pendingReq{
			info: PendingInfo{
				ID:    g.arrived,
				Path:  r.URL.Path,
				Query: r.URL.Query(),
			},
			release: make(chan bool, 1),
			done:    make(chan struct{}),
		}
		g.pending = append(g.pending, req)
		g.broadcastLocked()
		g.mu.Unlock()

		defer func() {
			g.mu.Lock()
			for i, p := range g.pending {
				if p == req {
					g.pending = append(g.pending[:i], g.pending[i+1:]...)
					break
				}
			}
			g.mu.Unlock()
			close(req.done)
		}()

		select {
		case ok := <-req.release:
			if !ok {
				http.Error(w, "gate reset", http.StatusServiceUnavailable)
				return
			}
		case <-r.Context().Done():
			return
		}

		h.ServeHTTP(w, r)
	})
}

// Arrived reports the total number of requests that have entered the gate
// since the last Reset.
func (g *Gate) Arrived() int {
	g.mu.Lock()
	defer g.mu.Unlock()
	return g.arrived
}

// Pending reports the number of in-flight requests currently paused in the gate.
func (g *Gate) Pending() int {
	g.mu.Lock()
	defer g.mu.Unlock()
	return len(g.pending)
}

// Snapshot returns metadata for all currently paused requests in arrival order.
func (g *Gate) Snapshot() []PendingInfo {
	g.mu.Lock()
	defer g.mu.Unlock()
	out := make([]PendingInfo, len(g.pending))
	for i, req := range g.pending {
		out[i] = req.info
	}
	return out
}

// WaitArrived blocks until at least n requests have entered the gate since
// the last Reset, or returns an error when timeout elapses.
func (g *Gate) WaitArrived(n int, timeout time.Duration) error {
	timer := time.NewTimer(timeout)
	defer timer.Stop()

	for {
		g.mu.Lock()
		if g.arrived >= n {
			g.mu.Unlock()
			return nil
		}
		ch := g.notify
		g.mu.Unlock()

		select {
		case <-ch:
		case <-timer.C:
			return fmt.Errorf("browser: timed out waiting for gate arrival %d (got %d)", n, g.Arrived())
		}
	}
}

// Deliver releases the index-th currently pending request so the wrapped
// handler writes its HTTP response, and waits until the handler finishes.
func (g *Gate) Deliver(index int) (PendingInfo, error) {
	g.mu.Lock()
	if index < 0 || index >= len(g.pending) {
		n := len(g.pending)
		g.mu.Unlock()
		return PendingInfo{}, fmt.Errorf("browser: deliver index %d out of range [0, %d)", index, n)
	}
	req := g.pending[index]
	g.pending = append(g.pending[:index], g.pending[index+1:]...)
	g.mu.Unlock()

	select {
	case req.release <- true:
	default:
	}
	<-req.done
	return req.info, nil
}

// Reset aborts any currently paused requests and resets the arrival counter.
func (g *Gate) Reset() {
	g.mu.Lock()
	old := g.pending
	g.pending = nil
	g.arrived = 0
	g.broadcastLocked()
	g.mu.Unlock()

	for _, req := range old {
		select {
		case req.release <- false:
		default:
		}
	}
	deadline := time.NewTimer(2 * time.Second)
	defer deadline.Stop()
	for _, req := range old {
		select {
		case <-req.done:
		case <-deadline.C:
			return
		}
	}
}
