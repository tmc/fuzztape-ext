package suitehealth

import (
	"bufio"
	"bytes"
	"context"
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
)

type lineRange struct {
	start int
	end   int
}

// ChangedTests inspects git diff against baseRef in pkgDir and returns which
// tests in that package are affected. If any non-test Go file in pkgDir changed,
// allInPkg is true. Otherwise names holds the Test* and Example* functions in
// pkgDir whose source lines overlap a diff hunk (or all tests in a changed
// *_test.go file when a hunk modifies code outside any Test/Example function).
func ChangedTests(ctx context.Context, pkgDir, baseRef string) (allInPkg bool, names map[string]bool, err error) {
	if baseRef == "" {
		return false, nil, fmt.Errorf("suitehealth: empty base ref")
	}

	verify := exec.CommandContext(ctx, "git", "-C", pkgDir, "rev-parse", "--verify", baseRef+"^{commit}")
	if out, err := verify.CombinedOutput(); err != nil {
		return false, nil, fmt.Errorf("suitehealth: invalid base ref %q: %w\n%s", baseRef, err, out)
	}

	rootCmd := exec.CommandContext(ctx, "git", "-C", pkgDir, "rev-parse", "--show-toplevel")
	rootOut, err := rootCmd.CombinedOutput()
	if err != nil {
		return false, nil, fmt.Errorf("suitehealth: git rev-parse --show-toplevel: %w\n%s", err, rootOut)
	}
	repoRoot := strings.TrimSpace(string(rootOut))

	absPkgDir, err := filepath.Abs(pkgDir)
	if err != nil {
		return false, nil, err
	}
	// Resolve symlinks (e.g. /var -> /private/var on macOS) so rel paths match git.
	if resolved, rerr := filepath.EvalSymlinks(absPkgDir); rerr == nil {
		absPkgDir = resolved
	}
	if resolved, rerr := filepath.EvalSymlinks(repoRoot); rerr == nil {
		repoRoot = resolved
	}

	diffCmd := exec.CommandContext(ctx, "git", "-C", pkgDir, "diff", "-U0", baseRef, "--", ".")
	diffOut, err := diffCmd.CombinedOutput()
	if err != nil {
		return false, nil, fmt.Errorf("suitehealth: git diff %s: %w\n%s", baseRef, err, diffOut)
	}

	hunksByFile := parseDiffHunks(diffOut, repoRoot)

	// Also include untracked *.go files directly in pkgDir.
	untrackedCmd := exec.CommandContext(ctx, "git", "-C", pkgDir, "ls-files", "--others", "--exclude-standard", "--", ".")
	if untrackedOut, uerr := untrackedCmd.CombinedOutput(); uerr == nil {
		sc := bufio.NewScanner(bytes.NewReader(untrackedOut))
		for sc.Scan() {
			rel := strings.TrimSpace(sc.Text())
			if rel == "" {
				continue
			}
			full := filepath.Clean(filepath.Join(absPkgDir, rel))
			if filepath.Dir(full) != absPkgDir || !strings.HasSuffix(full, ".go") {
				continue
			}
			if _, ok := hunksByFile[full]; !ok {
				hunksByFile[full] = nil // nil signals whole-file change
			}
		}
	}

	names = make(map[string]bool)
	for path, hunks := range hunksByFile {
		// Only files directly in pkgDir belong to this Go package.
		if filepath.Dir(path) != absPkgDir || !strings.HasSuffix(path, ".go") {
			continue
		}
		if !strings.HasSuffix(path, "_test.go") {
			return true, nil, nil
		}
		if _, statErr := os.Stat(path); statErr != nil {
			// Deleted test file; nothing to run from it.
			continue
		}
		funcs, err := parseTestFuncs(path)
		if err != nil {
			return false, nil, err
		}
		if len(hunks) == 0 {
			for _, fn := range funcs {
				names[fn.name] = true
			}
			continue
		}
		matchedOutsideFunc := false
		for _, h := range hunks {
			hit := false
			for _, fn := range funcs {
				if rangesOverlap(h.start, h.end, fn.start, fn.end) {
					names[fn.name] = true
					hit = true
				}
			}
			if !hit {
				matchedOutsideFunc = true
			}
		}
		if matchedOutsideFunc {
			for _, fn := range funcs {
				names[fn.name] = true
			}
		}
	}
	return false, names, nil
}

type funcSpan struct {
	name  string
	start int
	end   int
}

func parseTestFuncs(path string) ([]funcSpan, error) {
	fset := token.NewFileSet()
	f, err := parser.ParseFile(fset, path, nil, 0)
	if err != nil {
		return nil, fmt.Errorf("parse %s: %w", path, err)
	}
	var out []funcSpan
	for _, decl := range f.Decls {
		fn, ok := decl.(*ast.FuncDecl)
		if !ok || fn.Recv != nil || fn.Name == nil {
			continue
		}
		name := fn.Name.Name
		if !strings.HasPrefix(name, "Test") && !strings.HasPrefix(name, "Example") {
			continue
		}
		out = append(out, funcSpan{
			name:  name,
			start: fset.Position(fn.Pos()).Line,
			end:   fset.Position(fn.End()).Line,
		})
	}
	return out, nil
}

func parseDiffHunks(diff []byte, repoRoot string) map[string][]lineRange {
	result := make(map[string][]lineRange)
	var curFile string
	sc := bufio.NewScanner(bytes.NewReader(diff))
	sc.Buffer(make([]byte, 0, 64*1024), 4*1024*1024)
	for sc.Scan() {
		line := sc.Text()
		if rest, ok := strings.CutPrefix(line, "+++ "); ok {
			if rest == "/dev/null" {
				curFile = ""
				continue
			}
			rest = strings.TrimPrefix(rest, "b/")
			curFile = filepath.Clean(filepath.Join(repoRoot, rest))
			if _, exists := result[curFile]; !exists {
				result[curFile] = []lineRange{}
			}
			continue
		}
		if curFile == "" || !strings.HasPrefix(line, "@@ ") {
			continue
		}
		// Format: @@ -a,b +c,d @@ ...
		plusIdx := strings.Index(line, "+")
		if plusIdx < 0 {
			continue
		}
		afterPlus := line[plusIdx+1:]
		endIdx := strings.IndexAny(afterPlus, " @")
		if endIdx < 0 {
			continue
		}
		spec := afterPlus[:endIdx]
		startStr, countStr, hasComma := strings.Cut(spec, ",")
		start, err := strconv.Atoi(startStr)
		if err != nil {
			continue
		}
		count := 1
		if hasComma {
			c, err := strconv.Atoi(countStr)
			if err != nil {
				continue
			}
			count = c
		}
		end := start
		if count > 1 {
			end = start + count - 1
		}
		result[curFile] = append(result[curFile], lineRange{start: start, end: end})
	}
	return result
}

func rangesOverlap(aStart, aEnd, bStart, bEnd int) bool {
	return aStart <= bEnd && bStart <= aEnd
}
