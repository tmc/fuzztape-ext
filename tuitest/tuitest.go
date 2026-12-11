package tuitest

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/charmbracelet/x/ansi"
	"github.com/charmbracelet/x/vt"
	"github.com/creack/pty"
)

const (
	modeSyncOutput  = ansi.DECMode(2026)
	modeMouseX10    = ansi.DECMode(1000)
	modeMouseButton = ansi.DECMode(1002)
	modeMouseAny    = ansi.DECMode(1003)
	modeMouseSGR    = ansi.DECMode(1006)
)

// Config configures a [Term] session started by [Start].
// Zero fields use sensible defaults (80x24, 2s timeout, 3ms quiet window).
type Config struct {
	Cols    int
	Rows    int
	Dir     string
	Env     []string
	Timeout time.Duration
	Quiet   time.Duration
}

// Term owns a headless PTY, its child process, and a VT100 screen emulator.
// The zero value is not usable; construct one with [Start] and release it
// with [Term.Close].
type Term struct {
	mu            sync.Mutex
	cmd           *exec.Cmd
	ptmx          *os.File
	pts           *os.File
	emu           *vt.Emulator
	origTermios   *syscall.Termios
	exitTermios   *syscall.Termios
	inSyncUpdate  bool
	syncCapable   bool
	cursorHidden  bool
	syncFrames    uint64
	outBytes      uint64
	inputBytes    uint64
	inputLen      int
	inputSync     uint64
	lastOut       time.Time
	lastInput     time.Time
	maxResp       time.Duration
	mouseModes    map[ansi.DECMode]bool
	notify        chan struct{}
	exited        chan struct{}
	exitErr       error
	closed        bool
	opTimeout     time.Duration
	quietWindow   time.Duration
	firstByteWait time.Duration
}

// Start launches name with args attached to a fresh headless PTY and waits
// until the initial draw settles.
func Start(ctx context.Context, cfg Config, name string, args ...string) (*Term, error) {
	if name == "" {
		return nil, errors.New("tuitest: start: empty command name")
	}
	cols := cfg.Cols
	if cols <= 0 {
		cols = 80
	}
	rows := cfg.Rows
	if rows <= 0 {
		rows = 24
	}
	timeout := cfg.Timeout
	if timeout <= 0 {
		timeout = 2 * time.Second
	}
	quiet := cfg.Quiet
	if quiet <= 0 {
		quiet = 3 * time.Millisecond
	}

	ptmx, pts, err := pty.Open()
	if err != nil {
		return nil, fmt.Errorf("tuitest: open pty: %w", err)
	}
	if err := pty.Setsize(ptmx, &pty.Winsize{Cols: uint16(cols), Rows: uint16(rows)}); err != nil {
		_ = ptmx.Close()
		_ = pts.Close()
		return nil, fmt.Errorf("tuitest: setsize: %w", err)
	}
	origT, _ := getTermios(int(pts.Fd()))
	emu := vt.NewEmulator(cols, rows)

	tm := &Term{
		ptmx:          ptmx,
		pts:           pts,
		emu:           emu,
		origTermios:   origT,
		lastInput:     time.Now(),
		mouseModes:    make(map[ansi.DECMode]bool),
		notify:        make(chan struct{}, 1),
		exited:        make(chan struct{}),
		opTimeout:     timeout,
		quietWindow:   quiet,
		firstByteWait: 250 * time.Millisecond,
	}

	emu.SetCallbacks(vt.Callbacks{
		EnableMode: func(m ansi.Mode) {
			if m == ansi.ModeTextCursorEnable {
				tm.cursorHidden = false
				return
			}
			dm, ok := m.(ansi.DECMode)
			if !ok {
				return
			}
			switch dm {
			case modeSyncOutput:
				tm.inSyncUpdate = true
				tm.syncCapable = true
			case modeMouseX10, modeMouseButton, modeMouseAny, modeMouseSGR:
				tm.mouseModes[dm] = true
			}
		},
		DisableMode: func(m ansi.Mode) {
			if m == ansi.ModeTextCursorEnable {
				tm.cursorHidden = true
				return
			}
			dm, ok := m.(ansi.DECMode)
			if !ok {
				return
			}
			switch dm {
			case modeSyncOutput:
				tm.inSyncUpdate = false
				tm.syncFrames++
			case modeMouseX10, modeMouseButton, modeMouseAny, modeMouseSGR:
				delete(tm.mouseModes, dm)
			}
		},
	})

	cmd := exec.Command(name, args...)
	cmd.Dir = cfg.Dir
	env := append([]string(nil), os.Environ()...)
	env = append(env, "TERM=xterm-256color", "COLORTERM=truecolor", "NO_COLOR=1")
	env = append(env, cfg.Env...)
	cmd.Env = env
	cmd.Stdin = pts
	cmd.Stdout = pts
	cmd.Stderr = pts
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true, Setctty: true}

	if err := cmd.Start(); err != nil {
		_ = ptmx.Close()
		_ = pts.Close()
		_ = emu.Close()
		return nil, fmt.Errorf("tuitest: start %s: %w", name, err)
	}
	tm.cmd = cmd

	// Forward PTY output to VT emulator.
	go func() {
		buf := make([]byte, 4096)
		for {
			n, rerr := ptmx.Read(buf)
			if n > 0 {
				now := time.Now()
				tm.mu.Lock()
				_, _ = emu.Write(buf[:n])
				if tm.outBytes == tm.inputBytes && !tm.lastInput.IsZero() {
					if d := now.Sub(tm.lastInput); d > tm.maxResp {
						tm.maxResp = d
					}
				}
				tm.outBytes += uint64(n)
				tm.lastOut = now
				tm.mu.Unlock()
				tm.signal()
			}
			if rerr != nil {
				return
			}
		}
	}()

	// Forward VT emulator responses (e.g. DSR \x1b[row;colR) to PTY master.
	go func() {
		buf := make([]byte, 256)
		for {
			n, rerr := emu.Read(buf)
			if n > 0 {
				_, _ = ptmx.Write(buf[:n])
			}
			if rerr != nil {
				return
			}
		}
	}()

	// Reap child and snapshot post-exit termios.
	go func() {
		werr := cmd.Wait()
		tios, _ := getTermios(int(pts.Fd()))
		tm.mu.Lock()
		tm.exitErr = werr
		tm.exitTermios = tios
		tm.mu.Unlock()
		close(tm.exited)
		tm.signal()
	}()

	if err := tm.waitQuiet(ctx, 25*time.Millisecond, tm.opTimeout); err != nil {
		_ = tm.Close()
		return nil, fmt.Errorf("tuitest: initial settle: %w", err)
	}
	tm.mu.Lock()
	// Reset maxResp after process startup so exec latency does not trigger
	// jitter adaptation on clean sessions.
	tm.maxResp = 0
	tm.mu.Unlock()
	return tm, nil
}

func (tm *Term) signal() {
	select {
	case tm.notify <- struct{}{}:
	default:
	}
}

// Send writes raw bytes to the PTY and waits until the screen settles.
func (tm *Term) Send(p []byte) error {
	tm.mu.Lock()
	ptmx := tm.ptmx
	if ptmx == nil {
		tm.mu.Unlock()
		return errors.New("tuitest: send: closed")
	}
	tm.inputBytes = tm.outBytes
	tm.inputLen = len(p)
	tm.inputSync = tm.syncFrames
	tm.lastInput = time.Now()
	tm.mu.Unlock()

	if _, err := ptmx.Write(p); err != nil {
		return fmt.Errorf("tuitest: send: %w", err)
	}
	return tm.WaitQuiet(context.Background())
}

// Type writes literal text to the PTY and waits until the screen settles.
func (tm *Term) Type(s string) error {
	return tm.Send([]byte(s))
}

// Resize updates the PTY window size (delivering SIGWINCH) and VT grid,
// then waits until the screen settles.
func (tm *Term) Resize(cols, rows int) error {
	if cols <= 0 || rows <= 0 {
		return fmt.Errorf("tuitest: resize: invalid dimensions %dx%d", cols, rows)
	}
	tm.mu.Lock()
	ptmx := tm.ptmx
	emu := tm.emu
	if ptmx == nil || emu == nil {
		tm.mu.Unlock()
		return errors.New("tuitest: resize: closed")
	}
	tm.inputBytes = tm.outBytes
	tm.inputLen = 2
	tm.inputSync = tm.syncFrames
	tm.lastInput = time.Now()
	emu.Resize(cols, rows)
	tm.mu.Unlock()

	if err := pty.Setsize(ptmx, &pty.Winsize{Cols: uint16(cols), Rows: uint16(rows)}); err != nil {
		return fmt.Errorf("tuitest: resize: %w", err)
	}
	return tm.WaitQuiet(context.Background())
}

// WaitQuiet waits until the VT stream is quiescent: outside DEC ?2026
// synchronized update, and either a synchronized frame completed or output
// has been idle for the quiet window.
func (tm *Term) WaitQuiet(ctx context.Context) error {
	return tm.waitQuiet(ctx, 0, 0)
}

func (tm *Term) waitQuiet(ctx context.Context, quietOverride, firstByteOverride time.Duration) error {
	tm.mu.Lock()
	if tm.ptmx == nil {
		tm.mu.Unlock()
		return nil
	}
	quietBase := tm.quietWindow
	if quietOverride > 0 {
		quietBase = quietOverride
	}
	firstWaitBase := tm.firstByteWait
	if firstByteOverride > 0 {
		firstWaitBase = firstByteOverride
	}
	timeout := tm.opTimeout
	startBytes := tm.inputBytes
	startLen := tm.inputLen
	startSync := tm.inputSync
	startTime := tm.lastInput
	if startTime.IsZero() {
		startTime = time.Now()
	}
	exited := tm.exited
	tm.mu.Unlock()

	deadline := time.Now().Add(timeout)
	if dl, ok := ctx.Deadline(); ok && dl.Before(deadline) {
		deadline = dl
	}

	timer := time.NewTimer(time.Millisecond)
	defer timer.Stop()

	for {
		now := time.Now()
		tm.mu.Lock()
		inSync := tm.inSyncUpdate
		syncCap := tm.syncCapable
		curSync := tm.syncFrames
		curBytes := tm.outBytes
		lastOut := tm.lastOut
		maxResp := tm.maxResp
		tm.mu.Unlock()

		jittery := maxResp > 20*time.Millisecond
		quiet := quietBase
		if jittery && quietOverride == 0 {
			if adaptive := max(200*time.Millisecond, maxResp+80*time.Millisecond); adaptive > quiet {
				quiet = min(adaptive, 400*time.Millisecond)
			}
		}
		firstWait := firstWaitBase
		if jittery && firstByteOverride == 0 {
			if adaptive := max(250*time.Millisecond, maxResp*2+80*time.Millisecond); adaptive > firstWait {
				firstWait = min(adaptive, 600*time.Millisecond)
			}
		}
		blankWait := max(350*time.Millisecond, maxResp*2)

		var waitFor time.Duration
		switch {
		case inSync:
			waitFor = time.Until(deadline)
		case syncCap && curSync > startSync && startLen <= 1 && quietOverride == 0 && !jittery:
			return nil
		case curBytes > startBytes:
			rem := quiet - now.Sub(lastOut)
			if rem <= 0 {
				if tm.screenBlank() && now.Sub(lastOut) < blankWait {
					waitFor = blankWait - now.Sub(lastOut)
					break
				}
				return nil
			}
			waitFor = rem
		default:
			rem := firstWait - now.Sub(startTime)
			if rem <= 0 {
				return nil
			}
			waitFor = rem
		}

		if remDeadline := time.Until(deadline); remDeadline <= 0 {
			return fmt.Errorf("tuitest: wait quiet: %w", context.DeadlineExceeded)
		} else if waitFor > remDeadline {
			waitFor = remDeadline
		}

		if !timer.Stop() {
			select {
			case <-timer.C:
			default:
			}
		}
		timer.Reset(waitFor)

		select {
		case <-tm.notify:
		case <-timer.C:
		case <-exited:
			time.Sleep(2 * time.Millisecond)
			return nil
		case <-ctx.Done():
			return fmt.Errorf("tuitest: wait quiet: %w", ctx.Err())
		}
	}
}

func (tm *Term) screenBlank() bool {
	tm.mu.Lock()
	defer tm.mu.Unlock()
	if tm.emu == nil {
		return false
	}
	return strings.TrimSpace(tm.emu.String()) == ""
}

// Screen returns the normalized plain-text VT100 grid with trailing spaces
// and trailing blank lines trimmed.
func (tm *Term) Screen() string {
	tm.mu.Lock()
	defer tm.mu.Unlock()
	if tm.emu == nil {
		return ""
	}
	raw := strings.ReplaceAll(tm.emu.String(), "\r\n", "\n")
	lines := strings.Split(raw, "\n")
	for i, l := range lines {
		lines[i] = strings.TrimRight(l, " ")
	}
	for len(lines) > 0 && lines[len(lines)-1] == "" {
		lines = lines[:len(lines)-1]
	}
	return strings.Join(lines, "\n")
}

// String returns the current visible screen for %v formatting in fuzztape's
// per-step failure output.
func (tm *Term) String() string {
	if tm == nil {
		return "(nil)"
	}
	s := tm.Screen()
	if s == "" {
		return "(blank)"
	}
	return s
}

// Exited reports whether the child process has exited and returns its exit error.
func (tm *Term) Exited() (bool, error) {
	tm.mu.Lock()
	exited := tm.exited
	tm.mu.Unlock()
	if exited == nil {
		return true, nil
	}
	select {
	case <-exited:
		tm.mu.Lock()
		err := tm.exitErr
		tm.mu.Unlock()
		return true, err
	default:
		return false, nil
	}
}

// Quit optionally sends key, waits for the child process to exit, and
// verifies that the terminal was restored (alt-screen off, cursor visible,
// mouse tracking off, canonical/echo termios restored).
func (tm *Term) Quit(ctx context.Context, key []byte) error {
	if len(key) > 0 {
		tm.mu.Lock()
		ptmx := tm.ptmx
		tm.mu.Unlock()
		if ptmx == nil {
			return errors.New("tuitest: quit: closed")
		}
		if _, err := ptmx.Write(key); err != nil {
			return fmt.Errorf("tuitest: quit: write: %w", err)
		}
	}
	tm.mu.Lock()
	exited := tm.exited
	timeout := tm.opTimeout
	tm.mu.Unlock()
	if exited == nil {
		return nil
	}
	timer := time.NewTimer(timeout)
	defer timer.Stop()
	select {
	case <-exited:
		time.Sleep(5 * time.Millisecond)
		return tm.checkRestored()
	case <-timer.C:
		return fmt.Errorf("tuitest: quit: %w", context.DeadlineExceeded)
	case <-ctx.Done():
		return fmt.Errorf("tuitest: quit: %w", ctx.Err())
	}
}

func (tm *Term) checkRestored() error {
	tm.mu.Lock()
	defer tm.mu.Unlock()
	if tm.emu == nil {
		return nil
	}
	var errs []string
	if tm.emu.IsAltScreen() {
		errs = append(errs, "alt-screen still active")
	}
	if tm.cursorHidden || tm.emu.CursorHidden() {
		errs = append(errs, "cursor still hidden")
	}
	if len(tm.mouseModes) > 0 {
		errs = append(errs, fmt.Sprintf("mouse tracking still active (%v)", tm.mouseModes))
	}
	curT := tm.exitTermios
	if curT == nil && tm.pts != nil {
		curT, _ = getTermios(int(tm.pts.Fd()))
	}
	if tm.origTermios != nil && curT != nil {
		const wantMask = syscall.ICANON | syscall.ECHO
		if (curT.Lflag & wantMask) != (tm.origTermios.Lflag & wantMask) {
			errs = append(errs, fmt.Sprintf("raw termios not restored (lflag=%#x, want mask=%#x)",
				curT.Lflag&wantMask, tm.origTermios.Lflag&wantMask))
		}
	}
	if len(errs) > 0 {
		return fmt.Errorf("tuitest: terminal not restored: %s", strings.Join(errs, "; "))
	}
	return nil
}

// Close terminates any running child process and closes the PTY and VT
// emulator. It is safe to call multiple times.
func (tm *Term) Close() error {
	tm.mu.Lock()
	if tm.closed {
		tm.mu.Unlock()
		return nil
	}
	tm.closed = true
	cmd := tm.cmd
	ptmx := tm.ptmx
	pts := tm.pts
	emu := tm.emu
	exited := tm.exited
	tm.cmd = nil
	tm.ptmx = nil
	tm.pts = nil
	tm.emu = nil
	tm.mu.Unlock()

	if cmd != nil && cmd.Process != nil {
		_ = cmd.Process.Kill()
		if exited != nil {
			select {
			case <-exited:
			case <-time.After(500 * time.Millisecond):
			}
		}
	}
	var firstErr error
	if ptmx != nil {
		if err := ptmx.Close(); err != nil && firstErr == nil {
			firstErr = fmt.Errorf("tuitest: close ptmx: %w", err)
		}
	}
	if pts != nil {
		if err := pts.Close(); err != nil && firstErr == nil {
			firstErr = fmt.Errorf("tuitest: close pts: %w", err)
		}
	}
	if emu != nil {
		if c, ok := emu.InputPipe().(io.Closer); ok {
			_ = c.Close()
		}
	}
	return firstErr
}
