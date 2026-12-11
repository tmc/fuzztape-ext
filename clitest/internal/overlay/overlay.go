package overlay

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"go/parser"
	"go/token"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
)

// ErrUnsupportedGoVersion is returned by Generate when the Go toolchain
// is outside the range for which the cfile/apis.go hook is known to work.
var ErrUnsupportedGoVersion = errors.New("overlay: unsupported Go version for cfile/apis.go overlay")

// Supported Go minor versions (go1.minLoMinor through go1.minHiMinor).
const (
	minorLo = 26
	minorHi = 27
)

// Options configures Generate.
type Options struct {
	Dir          string            // working directory for go list (optional)
	Pkg          string            // package import path or relative path, such as "./cmd/mycli"
	BaseOverlay  string            // optional path to an existing -overlay JSON to merge with
	ExtraReplace map[string]string // optional additional Replace entries
	WorkDir      string            // directory to write overlay.json and the patched file
	GoVersion    string            // Go version such as "go1.24.3"; default is "go env GOVERSION" run in Dir
	FlushOnPanic bool              // also overlay runtime/panic.go to flush coverage before an unhandled panic exits
}

// Result describes a generated overlay.
type Result struct {
	OverlayPath string            // path to the generated overlay.json
	TargetFile  string            // original file that was patched
	Replace     map[string]string // full Replace map written to OverlayPath
}

// Generate writes an overlay for opts.Pkg into opts.WorkDir.
func Generate(ctx context.Context, opts Options) (*Result, error) {
	if opts.Pkg == "" || opts.WorkDir == "" {
		return nil, errors.New("overlay: Pkg and WorkDir are required")
	}
	if err := checkGoVersion(ctx, opts); err != nil {
		return nil, err
	}
	replace := map[string]string{}
	if opts.BaseOverlay != "" {
		data, err := os.ReadFile(opts.BaseOverlay)
		if err != nil {
			return nil, fmt.Errorf("read base overlay: %w", err)
		}
		var base struct{ Replace map[string]string }
		if err := json.Unmarshal(data, &base); err != nil {
			return nil, fmt.Errorf("parse base overlay: %w", err)
		}
		for k, v := range base.Replace {
			replace[k] = v
		}
	}
	for k, v := range opts.ExtraReplace {
		replace[k] = v
	}

	target, err := hookFile(ctx, opts)
	if err != nil {
		return nil, err
	}
	input := target
	if r, ok := replace[target]; ok && r != "" {
		input = r
	}
	src, err := os.ReadFile(input)
	if err != nil {
		return nil, fmt.Errorf("read %s: %w", input, err)
	}
	if _, err := parser.ParseFile(token.NewFileSet(), input, src, parser.SkipObjectResolution); err != nil {
		return nil, fmt.Errorf("overlay: %s does not parse; the hook cannot be applied: %w", input, err)
	}
	patched, err := inject(target, src)
	if err != nil {
		return nil, err
	}
	if err := os.MkdirAll(opts.WorkDir, 0o755); err != nil {
		return nil, err
	}
	patchedPath := filepath.Join(opts.WorkDir, "patched_"+filepath.Base(target))
	if err := os.WriteFile(patchedPath, patched, 0o644); err != nil {
		return nil, err
	}
	replace[target] = patchedPath

	if opts.FlushOnPanic {
		panicTarget, err := pkgFile(ctx, opts.Dir, panicPkg, panicName)
		if err != nil {
			return nil, err
		}
		panicInput := panicTarget
		if r, ok := replace[panicTarget]; ok && r != "" {
			panicInput = r
		}
		panicSrc, err := os.ReadFile(panicInput)
		if err != nil {
			return nil, fmt.Errorf("read %s: %w", panicInput, err)
		}
		if _, err := parser.ParseFile(token.NewFileSet(), panicInput, panicSrc, parser.SkipObjectResolution); err != nil {
			return nil, fmt.Errorf("overlay: %s does not parse; panic hook cannot be applied: %w", panicInput, err)
		}
		patchedPanic, err := injectPanicFlush(panicTarget, panicSrc)
		if err != nil {
			return nil, err
		}
		patchedPanicPath := filepath.Join(opts.WorkDir, "patched_runtime_"+filepath.Base(panicTarget))
		if err := os.WriteFile(patchedPanicPath, patchedPanic, 0o644); err != nil {
			return nil, err
		}
		replace[panicTarget] = patchedPanicPath
	}

	data, err := json.MarshalIndent(struct{ Replace map[string]string }{replace}, "", "\t")
	if err != nil {
		return nil, err
	}
	res := &Result{
		OverlayPath: filepath.Join(opts.WorkDir, "overlay.json"),
		TargetFile:  target,
		Replace:     replace,
	}
	if err := os.WriteFile(res.OverlayPath, data, 0o644); err != nil {
		return nil, err
	}
	return res, nil
}

// checkGoVersion reports an error wrapping ErrUnsupportedGoVersion if the
// toolchain is not go1.26 through go1.27.
func checkGoVersion(ctx context.Context, opts Options) error {
	v := opts.GoVersion
	if v == "" {
		cmd := exec.CommandContext(ctx, "go", "env", "GOVERSION")
		cmd.Dir = opts.Dir
		out, err := cmd.Output()
		if err != nil {
			return fmt.Errorf("go env GOVERSION: %w", err)
		}
		v = strings.TrimSpace(string(out))
	}
	rest, ok := strings.CutPrefix(v, "go1.")
	if ok {
		digits := rest
		if i := strings.IndexFunc(rest, func(r rune) bool { return r < '0' || r > '9' }); i >= 0 {
			digits = rest[:i]
		}
		if minor, err := strconv.Atoi(digits); err == nil && minor >= minorLo && minor <= minorHi {
			return nil
		}
	}
	return fmt.Errorf("%w: have %q, want go1.%d through go1.%d", ErrUnsupportedGoVersion, v, minorLo, minorHi)
}

// listPkg runs go list -json for pkg in dir.
func listPkg(ctx context.Context, dir, pkg string) (name, pdir string, files []string, err error) {
	cmd := exec.CommandContext(ctx, "go", "list", "-json", pkg)
	cmd.Dir = dir
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	out, err := cmd.Output()
	if err != nil {
		return "", "", nil, fmt.Errorf("go list %s: %w: %s", pkg, err, bytes.TrimSpace(stderr.Bytes()))
	}
	var p struct {
		Dir     string
		Name    string
		GoFiles []string
	}
	if err := json.Unmarshal(out, &p); err != nil {
		return "", "", nil, fmt.Errorf("parse go list output: %w", err)
	}
	return p.Name, p.Dir, p.GoFiles, nil
}

// hookFile returns the path of the standard library file that receives
// the hook, after checking that opts.Pkg is a main package.
func hookFile(ctx context.Context, opts Options) (string, error) {
	name, _, files, err := listPkg(ctx, opts.Dir, opts.Pkg)
	if err != nil {
		return "", err
	}
	if name != "main" {
		return "", fmt.Errorf("package %s is %q, not main", opts.Pkg, name)
	}
	if len(files) == 0 {
		return "", fmt.Errorf("package %s has no Go files", opts.Pkg)
	}
	return pkgFile(ctx, opts.Dir, hookPkg, hookName)
}

func pkgFile(ctx context.Context, dir, pkg, name string) (string, error) {
	_, pdir, files, err := listPkg(ctx, dir, pkg)
	if err != nil {
		return "", err
	}
	for _, f := range files {
		if f == name {
			return filepath.Join(pdir, f), nil
		}
	}
	return "", fmt.Errorf("%s: no file %s", pkg, name)
}

// The hook lives in the coverage runtime support package. cmd/cover
// reads the original path of each instrumented file and ignores its
// overlay replacement, so a replacement in the target package would
// lose the hook. Standard library packages are not instrumented.
const (
	hookPkg   = "internal/coverage/cfile"
	hookName  = "apis.go"
	panicPkg  = "runtime"
	panicName = "panic.go"
)

const imports = `import (` +
	` _fuzztape_os "os";` +
	` _fuzztape_signal "os/signal";` +
	` _fuzztape_syscall "syscall";` +
	` _fuzztape_strconv "strconv" );`

const hook = `

func init() {
	_fuzztape_c := make(chan _fuzztape_os.Signal, 1)
	_fuzztape_signal.Notify(_fuzztape_c, _fuzztape_syscall.SIGTERM, _fuzztape_syscall.SIGINT)
	go func() {
		_fuzztape_sig := <-_fuzztape_c
		_fuzztape_flush()
		_fuzztape_code := 128
		if _fuzztape_s, _fuzztape_ok := _fuzztape_sig.(_fuzztape_syscall.Signal); _fuzztape_ok {
			_fuzztape_code += int(_fuzztape_s)
		}
		_fuzztape_syscall.Exit(_fuzztape_code)
	}()
}

func _fuzztape_flush() {
	if _fuzztape_v := _fuzztape_os.Getenv("FUZZTAPE_COV_FD"); _fuzztape_v != "" {
		_fuzztape_n, _fuzztape_err := _fuzztape_strconv.Atoi(_fuzztape_v)
		if _fuzztape_err != nil {
			return
		}
		if _, _fuzztape_err := prepareForMetaEmit(); _fuzztape_err != nil {
			return
		}
		_fuzztape_f := _fuzztape_os.NewFile(uintptr(_fuzztape_n), "fuzztape-cov")
		_fuzztape_s := &emitState{counterlist: getCovCounterList(), pkgmap: rtcov.Meta.PkgMap}
		_fuzztape_s.emitCounterDataFile(finalHash, _fuzztape_f)
		_fuzztape_f.Close()
		return
	}
	if _fuzztape_d := _fuzztape_os.Getenv("GOCOVERDIR"); _fuzztape_d != "" {
		emitMetaDataToDirectory(_fuzztape_d, nil)
		emitCounterDataToDirectory(_fuzztape_d)
	}
}
`

// inject returns src with the coverage hook added. The imports go on
// the package clause line, so no original line moves.
func inject(path string, src []byte) ([]byte, error) {
	fset := token.NewFileSet()
	f, err := parser.ParseFile(fset, path, src, parser.PackageClauseOnly)
	if err != nil {
		return nil, fmt.Errorf("parse %s: %w", path, err)
	}
	off := fset.Position(f.Name.End()).Offset
	var b bytes.Buffer
	b.Write(src[:off])
	b.WriteString("; " + imports)
	b.Write(src[off:])
	if !bytes.HasSuffix(src, []byte("\n")) {
		b.WriteByte('\n')
	}
	b.WriteString(hook)
	return b.Bytes(), nil
}

// injectPanicFlush inserts runExitHooks(2) immediately before the
// fatalpanic(&p) call in runtime.gopanic on the same line so line
// numbers in runtime/panic.go do not shift.
func injectPanicFlush(path string, src []byte) ([]byte, error) {
	needle := []byte("\tfatalpanic(&p)")
	if n := bytes.Count(src, needle); n != 1 {
		return nil, fmt.Errorf("overlay: %s: found %d occurrences of fatalpanic(&p), want 1", path, n)
	}
	return bytes.Replace(src, needle, []byte("\trunExitHooks(2); fatalpanic(&p)"), 1), nil
}
