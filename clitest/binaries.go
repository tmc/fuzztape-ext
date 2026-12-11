package clitest

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"math/bits"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"rsc.io/script"
	rscscripttest "rsc.io/script/scripttest"

	"github.com/tmc/fuzztape-exp/clitest/internal/covcounter"
	"github.com/tmc/fuzztape-exp/clitest/internal/overlay"
)

// A Bin describes one program to make available to scripts.
// Exactly one of Pkg, Path, or Func must be set.
type Bin struct {
	Name         string            // script command name
	Pkg          string            // Go package to build, such as "." or "./cmd/mycli"
	Path         string            // prebuilt binary path (Go -cover or non-Go)
	Func         func() int        // in-process entrypoint invoked via TestMain self-reexec
	Dir          string            // directory to build in (Pkg only)
	BuildFlags   []string          // extra go build flags (Pkg only)
	CoverPkg     string            // value for -coverpkg, if non-empty (Pkg only)
	BaseOverlay  string            // existing -overlay JSON to merge with (Pkg only)
	ExtraReplace map[string]string // extra overlay replacements (Pkg only)
}

type builtBin struct {
	Bin
	path string
}

// Binaries is a set of built, coverage-instrumented programs.
type Binaries struct {
	// Scrub, if non-nil, is applied by [Emit] to each step's captured stdout
	// and stderr, after $WORK has been replaced by "$WORK" and before the
	// output is checked for volatility. If Scrub changes the text, Emit
	// treats the output as volatile and writes no assertion on it, so
	// Scrub can mark program-specific volatile tokens, or return "" to
	// suppress an assertion. It must be deterministic and must not be
	// changed while [Emit] runs.
	Scrub func(string) string

	root       string
	universe   *covcounter.Universe
	bins       []builtBin
	engineOnce sync.Once
	engine     *script.Engine

	mu       sync.Mutex
	covN     int
	sessions map[*script.State]*Session
	rec      *Recording
	seen     *covcounter.BitSet
	seenFeat map[string]bool

	plainOnce sync.Once
	plain     []string // plain binary paths, parallel to bins
	plainErr  error
}

// Build prepares each of bins for script execution: Pkg bins are built once
// with -cover and a generated overlay, Path bins are used directly, and Func
// bins are exposed via a symlink shim directory for [Binaries.Main] dispatch.
// The caller must Close the result.
func Build(ctx context.Context, bins ...Bin) (*Binaries, error) {
	for i, bin := range bins {
		if err := validateBin(i, bin); err != nil {
			return nil, err
		}
	}
	if name := dispatchName(); name != "" {
		for _, bin := range bins {
			if bin.Func != nil && bin.Name == name {
				// Self-reexec child: skip building Pkg bins and temp dirs
				// so Binaries.Main can dispatch immediately.
				b := &Binaries{}
				for _, bb := range bins {
					b.bins = append(b.bins, builtBin{Bin: bb})
				}
				return b, nil
			}
		}
	}
	root, err := os.MkdirTemp("", "scripttest-*")
	if err != nil {
		return nil, err
	}
	b := &Binaries{
		root:     root,
		universe: covcounter.NewUniverse(),
		sessions: make(map[*script.State]*Session),
		seen:     new(covcounter.BitSet),
		seenFeat: make(map[string]bool),
	}
	for i, bin := range bins {
		var (
			bb  builtBin
			err error
		)
		switch {
		case bin.Pkg != "":
			bb, err = b.build(ctx, i, bin)
		case bin.Path != "":
			bb, err = b.preparePath(bin)
		case bin.Func != nil:
			bb, err = b.prepareFunc(bin)
		}
		if err != nil {
			b.Close()
			return nil, fmt.Errorf("build %s: %w", bin.Name, err)
		}
		b.bins = append(b.bins, bb)
	}
	return b, nil
}

func (b *Binaries) getEngine() *script.Engine {
	b.engineOnce.Do(func() {
		b.engine = &script.Engine{
			Cmds:  rscscripttest.DefaultCmds(),
			Conds: rscscripttest.DefaultConds(),
		}
		b.Install(b.engine)
	})
	return b.engine
}

func validateBin(i int, bin Bin) error {
	if bin.Name == "" {
		return fmt.Errorf("scripttest: bin %d needs a Name", i)
	}
	if filepath.Base(bin.Name) != bin.Name || bin.Name == "." || bin.Name == ".." {
		return fmt.Errorf("scripttest: bin %q has invalid Name", bin.Name)
	}
	n := 0
	if bin.Pkg != "" {
		n++
	}
	if bin.Path != "" {
		n++
	}
	if bin.Func != nil {
		n++
	}
	if n != 1 {
		return fmt.Errorf("scripttest: bin %s must set exactly one of Pkg, Path, or Func", bin.Name)
	}
	return nil
}

func (b *Binaries) preparePath(bin Bin) (builtBin, error) {
	abs, err := filepath.Abs(bin.Path)
	if err != nil {
		return builtBin{}, err
	}
	fi, err := os.Stat(abs)
	if err != nil {
		return builtBin{}, err
	}
	if fi.IsDir() {
		return builtBin{}, fmt.Errorf("%s is a directory", abs)
	}
	return builtBin{Bin: bin, path: abs}, nil
}

func (b *Binaries) prepareFunc(bin Bin) (builtBin, error) {
	exe, err := os.Executable()
	if err != nil {
		return builtBin{}, fmt.Errorf("os.Executable: %w", err)
	}
	shimDir := filepath.Join(b.root, "shim")
	if err := os.MkdirAll(shimDir, 0o755); err != nil {
		return builtBin{}, err
	}
	shim := filepath.Join(shimDir, bin.Name)
	if err := os.Symlink(exe, shim); err != nil {
		return builtBin{}, err
	}
	return builtBin{Bin: bin, path: shim}, nil
}

// Main dispatches to a registered [Bin.Func] when the process was invoked via
// a symlink shim (matching filepath.Base(os.Args[0])) or when FUZZTAPE_BIN
// names a Func binary. Otherwise it runs m.Run().
func (b *Binaries) Main(m *testing.M) int {
	if name := dispatchName(); name != "" {
		for _, bb := range b.bins {
			if bb.Func != nil && bb.Name == name {
				return bb.Func()
			}
		}
	}
	if m == nil {
		return 0
	}
	return m.Run()
}

func dispatchName() string {
	if name := os.Getenv("FUZZTAPE_BIN"); name != "" {
		return name
	}
	if len(os.Args) > 0 {
		return filepath.Base(os.Args[0])
	}
	return ""
}

func (b *Binaries) build(ctx context.Context, i int, bin Bin) (builtBin, error) {
	work := filepath.Join(b.root, fmt.Sprintf("build-%d", i))
	if err := os.MkdirAll(work, 0o755); err != nil {
		return builtBin{}, err
	}
	res, err := overlay.Generate(ctx, overlay.Options{
		Dir:          bin.Dir,
		Pkg:          bin.Pkg,
		BaseOverlay:  bin.BaseOverlay,
		ExtraReplace: bin.ExtraReplace,
		WorkDir:      work,
	})
	if err != nil {
		return builtBin{}, fmt.Errorf("overlay: %w", err)
	}
	path := filepath.Join(work, "bin")
	args := []string{"build", "-cover", "-covermode=set", "-overlay=" + res.OverlayPath, "-o", path}
	if bin.CoverPkg != "" {
		args = append(args, "-coverpkg="+bin.CoverPkg)
	}
	args = append(args, bin.BuildFlags...)
	args = append(args, bin.Pkg)
	cmd := exec.CommandContext(ctx, "go", args...)
	cmd.Dir = bin.Dir
	var out bytes.Buffer
	cmd.Stdout, cmd.Stderr = &out, &out
	if err := cmd.Run(); err != nil {
		return builtBin{}, fmt.Errorf("go build: %w\n%s", err, out.String())
	}
	return builtBin{Bin: bin, path: path}, nil
}

// Close removes the built programs.
func (b *Binaries) Close() error {
	if b.root == "" {
		return nil
	}
	return os.RemoveAll(b.root)
}

// Install adds each program to e.Cmds under its name. Every invocation runs
// with its own GOCOVERDIR; the blocks it executed are credited to the
// [Session] using the invoking script state, or else to the active recording.
func (b *Binaries) Install(e *script.Engine) {
	if e.Cmds == nil {
		e.Cmds = make(map[string]script.Cmd)
	}
	for _, bb := range b.bins {
		e.Cmds[bb.Name] = &covCmd{
			b:       b,
			name:    bb.Name,
			pathBin: bb.Path != "",
			inner:   script.Program(bb.path, nil, 5*time.Second),
		}
	}
}

// StockEngine returns an engine with the standard rsc.io/script commands and
// conditions and each program as a plain command: no coverage wrapper and no
// fuzztape commands. Emitted scripts run on it unmodified.
//
// Pkg programs are built a second time, on first use, without -cover so that
// they neither need GOCOVERDIR nor write to it, honoring BaseOverlay,
// ExtraReplace, and BuildFlags. Path and Func programs are reused directly.
func (b *Binaries) StockEngine() *script.Engine {
	b.plainOnce.Do(b.buildPlain)
	e := &script.Engine{
		Cmds:  rscscripttest.DefaultCmds(),
		Conds: rscscripttest.DefaultConds(),
	}
	for i, bb := range b.bins {
		if b.plainErr != nil {
			e.Cmds[bb.Name] = failCmd{b.plainErr}
			continue
		}
		e.Cmds[bb.Name] = script.Program(b.plain[i], nil, 5*time.Second)
	}
	return e
}

// buildPlain builds a plain binary for each Pkg entry in b.bins and reuses
// the existing path for Path and Func entries.
func (b *Binaries) buildPlain() {
	for i, bb := range b.bins {
		if bb.Path != "" || bb.Func != nil {
			b.plain = append(b.plain, bb.path)
			continue
		}
		work := filepath.Join(b.root, fmt.Sprintf("plain-%d", i))
		if err := os.MkdirAll(work, 0o755); err != nil {
			b.plainErr = err
			return
		}
		path := filepath.Join(work, "bin")
		args := []string{"build", "-o", path}
		overlayPath, err := plainOverlay(work, bb.BaseOverlay, bb.ExtraReplace)
		if err != nil {
			b.plainErr = fmt.Errorf("build %s: overlay: %w", bb.Name, err)
			return
		}
		if overlayPath != "" {
			args = append(args, "-overlay="+overlayPath)
		}
		args = append(args, bb.BuildFlags...)
		args = append(args, bb.Pkg)
		cmd := exec.Command("go", args...)
		cmd.Dir = bb.Dir
		var out bytes.Buffer
		cmd.Stdout, cmd.Stderr = &out, &out
		if err := cmd.Run(); err != nil {
			b.plainErr = fmt.Errorf("build %s: go build: %w\n%s", bb.Name, err, out.String())
			return
		}
		b.plain = append(b.plain, path)
	}
}

func plainOverlay(work, baseOverlay string, extraReplace map[string]string) (string, error) {
	if len(extraReplace) == 0 {
		return baseOverlay, nil
	}
	replace := map[string]string{}
	if baseOverlay != "" {
		data, err := os.ReadFile(baseOverlay)
		if err != nil {
			return "", fmt.Errorf("read base overlay: %w", err)
		}
		var base struct{ Replace map[string]string }
		if err := json.Unmarshal(data, &base); err != nil {
			return "", fmt.Errorf("parse base overlay: %w", err)
		}
		for k, v := range base.Replace {
			replace[k] = v
		}
	}
	for k, v := range extraReplace {
		replace[k] = v
	}
	data, err := json.MarshalIndent(struct{ Replace map[string]string }{replace}, "", "\t")
	if err != nil {
		return "", err
	}
	out := filepath.Join(work, "overlay.json")
	if err := os.WriteFile(out, data, 0o644); err != nil {
		return "", err
	}
	return out, nil
}

// failCmd is a command that always fails with err.
type failCmd struct{ err error }

func (c failCmd) Usage() *script.CmdUsage { return &script.CmdUsage{Summary: "unavailable program"} }

func (c failCmd) Run(*script.State, ...string) (script.WaitFunc, error) { return nil, c.err }

type covCmd struct {
	b       *Binaries
	name    string
	pathBin bool
	inner   script.Cmd
}

func (c *covCmd) Usage() *script.CmdUsage { return c.inner.Usage() }

func (c *covCmd) Run(s *script.State, args ...string) (script.WaitFunc, error) {
	b := c.b
	b.mu.Lock()
	b.covN++
	dir := filepath.Join(b.root, fmt.Sprintf("cmd-%d", b.covN))
	b.mu.Unlock()
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return nil, err
	}
	prev, had := s.LookupEnv("GOCOVERDIR")
	if err := s.Setenv("GOCOVERDIR", dir); err != nil {
		return nil, err
	}
	wait, err := c.inner.Run(s, args...)
	if had {
		s.Setenv("GOCOVERDIR", prev)
	} else {
		s.Setenv("GOCOVERDIR", "")
	}
	if err != nil || wait == nil {
		os.RemoveAll(dir)
		return wait, err
	}
	return func(s *script.State) (string, string, error) {
		stdout, stderr, err := wait(s)
		defer os.RemoveAll(dir)
		if covBits, _, rerr := covcounter.ReadDir(dir, b.universe); rerr == nil && covBits.Count() > 0 {
			b.noteBlocks(s, covBits)
		} else if c.pathBin {
			b.noteBehavior(s, c.name, exitCode(err), stdout, stderr)
		}
		return stdout, stderr, err
	}, nil
}

// noteBehavior hashes coarse behavior features for a non-Go (or uninstrumented)
// prebuilt binary into the session's ScriptFeatures so it still drives T.Target.
func (b *Binaries) noteBehavior(s *script.State, name string, exit int, stdout, stderr string) {
	b.mu.Lock()
	defer b.mu.Unlock()
	sess := b.sessions[s]
	if sess == nil {
		return
	}
	normErr, _ := sess.normalize([]byte(stderr))
	feat := behaviorFeature(name, exit, len(stdout), string(normErr))
	sess.ScriptFeatures[feat] = struct{}{}
}

func behaviorFeature(name string, exit, stdoutLen int, stderr string) string {
	errClass := stderrLineClass(stderr)
	outBucket := 0
	if stdoutLen > 0 {
		outBucket = bits.Len(uint(stdoutLen))
	}
	h := sha256.New()
	fmt.Fprintf(h, "%d\x00%s\x00%d", exit, errClass, outBucket)
	sum := h.Sum(nil)
	return fmt.Sprintf("beh:%s:%x", name, sum[:8])
}

// stderrLineClass returns a normalized class string for the first non-empty
// line of stderr, collapsing hex literals, decimal numbers, and whitespace runs.
func stderrLineClass(stderr string) string {
	first := ""
	for line := range strings.SplitSeq(stderr, "\n") {
		if trimmed := strings.TrimSpace(line); trimmed != "" {
			first = trimmed
			break
		}
	}
	if first == "" {
		return ""
	}
	var out strings.Builder
	out.Grow(len(first))
	for i := 0; i < len(first); {
		c := first[i]
		if c == ' ' || c == '\t' || c == '\r' {
			out.WriteByte(' ')
			for i < len(first) && (first[i] == ' ' || first[i] == '\t' || first[i] == '\r') {
				i++
			}
			continue
		}
		if c == '0' && i+2 < len(first) && (first[i+1] == 'x' || first[i+1] == 'X') && isHex(first[i+2]) {
			out.WriteByte('N')
			i += 2
			for i < len(first) && isHex(first[i]) {
				i++
			}
			continue
		}
		if c >= '0' && c <= '9' {
			out.WriteByte('N')
			for i < len(first) && first[i] >= '0' && first[i] <= '9' {
				i++
			}
			continue
		}
		out.WriteByte(c)
		i++
	}
	return out.String()
}

func isHex(c byte) bool {
	return (c >= '0' && c <= '9') || (c >= 'a' && c <= 'f') || (c >= 'A' && c <= 'F')
}

// noteBlocks credits bits to the session running on s, if any, and to the
// recording that session or the binaries are in.
func (b *Binaries) noteBlocks(s *script.State, bits *covcounter.BitSet) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if sess := b.sessions[s]; sess != nil {
		sess.Blocks.Union(bits)
		sess.cmdBlocks = bits
		if sess.rec != nil {
			sess.rec.Blocks.Union(bits)
		}
		return
	}
	if b.rec != nil {
		b.rec.Blocks.Union(bits)
	}
}
