package decay

import (
	"bufio"
	"bytes"
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"io"
	"os/exec"
	"path"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"
)

// ScanCommit inspects git commit rev in repoDir and reports DeletedTest
// findings for Test* functions removed in rev whose target symbol was not
// also removed in the same commit.
//
// If pkgPrefix is non-empty (and not "."), only packages under pkgPrefix are
// reported.
func ScanCommit(repoDir, rev, pkgPrefix string, opts Options) (*Report, error) {
	if repoDir == "" {
		repoDir = "."
	}
	if rev == "" {
		rev = "HEAD"
	}

	sha, err := gitRevParse(repoDir, rev+"^{commit}")
	if err != nil {
		return nil, fmt.Errorf("resolve commit %q: %w", rev, err)
	}
	report := &Report{
		Findings: []Finding{},
		Commit:   shortSHA(sha),
	}

	parent, err := gitRevParse(repoDir, sha+"^^{commit}")
	if err != nil {
		// Root commit: nothing could have been deleted.
		return report, nil
	}

	changedFiles, err := gitDiffChangedGoFiles(repoDir, parent, sha)
	if err != nil {
		return nil, fmt.Errorf("git diff %s..%s: %w", shortSHA(parent), shortSHA(sha), err)
	}

	touchedTestPkgs := make(map[string]bool)
	touchedProdPkgs := make(map[string]bool)
	for _, p := range changedFiles {
		if shouldSkipGitPath(p) {
			continue
		}
		dir := path.Dir(p)
		if strings.HasSuffix(p, "_test.go") {
			touchedTestPkgs[dir] = true
		} else {
			touchedProdPkgs[dir] = true
		}
	}
	if len(touchedTestPkgs) == 0 {
		return report, nil
	}

	prevEntries, err := gitListGoFiles(repoDir, parent)
	if err != nil {
		return nil, fmt.Errorf("ls-tree %s: %w", shortSHA(parent), err)
	}
	currEntries, err := gitListGoFiles(repoDir, sha)
	if err != nil {
		return nil, fmt.Errorf("ls-tree %s: %w", shortSHA(sha), err)
	}

	// Collect all blobs we need to parse:
	// - all *_test.go files in touchedTestPkgs (at parent and sha)
	// - all non-test .go files in touchedProdPkgs or touchedTestPkgs (at parent and sha)
	relevantPkg := func(p string) bool {
		d := path.Dir(p)
		return touchedTestPkgs[d] || touchedProdPkgs[d]
	}

	needed := make(map[string]string)
	var blobOrder []string
	collectBlobs := func(entries []gitTreeEntry) {
		for _, e := range entries {
			if !relevantPkg(e.path) {
				continue
			}
			if _, ok := needed[e.blobSHA]; !ok {
				needed[e.blobSHA] = e.path
				blobOrder = append(blobOrder, e.blobSHA)
			}
		}
	}
	collectBlobs(prevEntries)
	collectBlobs(currEntries)

	blobs, err := gitReadBlobs(repoDir, blobOrder)
	if err != nil {
		return nil, fmt.Errorf("read git blobs: %w", err)
	}

	type testLoc struct {
		file string
		line int
	}

	// Extract tests per package and declared production symbols per package (and globally).
	extractSnapshot := func(entries []gitTreeEntry) (map[string]map[string]testLoc, map[string]map[string]bool, map[string]bool) {
		testsByPkg := make(map[string]map[string]testLoc)
		symsByPkg := make(map[string]map[string]bool)
		allSyms := make(map[string]bool)

		for _, e := range entries {
			if !relevantPkg(e.path) {
				continue
			}
			src, ok := blobs[e.blobSHA]
			if !ok {
				continue
			}
			fset := token.NewFileSet()
			f, err := parser.ParseFile(fset, e.path, src, 0)
			if err != nil {
				continue
			}
			pkgDir := path.Dir(e.path)
			if strings.HasSuffix(e.path, "_test.go") {
				testingPkg := importName(f, `"testing"`, "testing")
				if testsByPkg[pkgDir] == nil {
					testsByPkg[pkgDir] = make(map[string]testLoc)
				}
				for _, decl := range f.Decls {
					fd, ok := decl.(*ast.FuncDecl)
					if !ok || fd.Recv != nil || !isUnitTestFunc(fd, testingPkg) {
						continue
					}
					testsByPkg[pkgDir][fd.Name.Name] = testLoc{
						file: e.path,
						line: fset.Position(fd.Pos()).Line,
					}
				}
			} else {
				if symsByPkg[pkgDir] == nil {
					symsByPkg[pkgDir] = make(map[string]bool)
				}
				for sym := range collectDeclSymbols(f) {
					symsByPkg[pkgDir][sym] = true
					allSyms[sym] = true
				}
			}
		}
		return testsByPkg, symsByPkg, allSyms
	}

	prevTests, prevSymsByPkg, prevAllSyms := extractSnapshot(prevEntries)
	currTests, currSymsByPkg, currAllSyms := extractSnapshot(currEntries)

	// Compute deleted symbols across the commit (for cross-package tests) and per package.
	deletedGlobalSyms := make(map[string]bool)
	for sym := range prevAllSyms {
		if !currAllSyms[sym] {
			deletedGlobalSyms[sym] = true
		}
	}

	cleanPrefix := strings.TrimPrefix(path.Clean(pkgPrefix), "./")
	if cleanPrefix == "." || pkgPrefix == "" {
		cleanPrefix = ""
	}

	report.Packages = len(touchedTestPkgs)

	for pkgDir := range touchedTestPkgs {
		if cleanPrefix != "" && !matchesPkgPrefix(pkgDir, cleanPrefix, opts.Recursive) {
			continue
		}
		prevPkgTests := prevTests[pkgDir]
		currPkgTests := currTests[pkgDir]

		deletedPkgSyms := make(map[string]bool)
		for sym := range prevSymsByPkg[pkgDir] {
			if !currSymsByPkg[pkgDir][sym] {
				deletedPkgSyms[sym] = true
			}
		}

		for name, loc := range prevPkgTests {
			if _, exists := currPkgTests[name]; exists {
				continue
			}
			// Gate 2: ignore deleted test if its target symbol was also deleted in this commit.
			if !opts.disableSameCommitTargetCheck && targetDeletedInCommit(name, deletedPkgSyms, deletedGlobalSyms) {
				continue
			}
			report.Findings = append(report.Findings, Finding{
				Kind:    DeletedTest,
				Pkg:     pkgDir,
				File:    loc.file,
				Line:    loc.line,
				Name:    name,
				Message: fmt.Sprintf("test %s deleted in %s without deleting its target symbol", name, report.Commit),
			})
		}
	}

	sortFindings(report.Findings)
	return report, nil
}

func matchesPkgPrefix(pkgDir, prefix string, recursive bool) bool {
	if pkgDir == prefix {
		return true
	}
	if recursive && strings.HasPrefix(pkgDir, prefix+"/") {
		return true
	}
	return false
}

// targetDeletedInCommit reports whether any candidate target symbol inferred
// from testName (e.g. TestFoo -> Foo, TestBar_Baz -> Bar_Baz, Bar, Baz) was
// deleted in the same commit.
func targetDeletedInCommit(testName string, deletedPkgSyms, deletedGlobalSyms map[string]bool) bool {
	for _, cand := range targetSymbolCandidates(testName) {
		if deletedPkgSyms[cand] || deletedGlobalSyms[cand] {
			return true
		}
	}
	return false
}

func targetSymbolCandidates(testName string) []string {
	rest, ok := strings.CutPrefix(testName, "Test")
	if !ok {
		return nil
	}
	rest = strings.TrimLeft(rest, "_")
	if rest == "" {
		return nil
	}

	seen := make(map[string]bool)
	var out []string
	add := func(s string) {
		if s == "" || seen[s] {
			return
		}
		seen[s] = true
		out = append(out, s)
		// Also check unexported camelCase counterpart (e.g. TestFoo -> foo).
		r, size := utf8.DecodeRuneInString(s)
		if unicode.IsUpper(r) {
			low := string(unicode.ToLower(r)) + s[size:]
			if !seen[low] {
				seen[low] = true
				out = append(out, low)
			}
		}
	}

	add(rest)
	for _, seg := range strings.Split(rest, "_") {
		add(seg)
	}
	return out
}

func collectDeclSymbols(f *ast.File) map[string]bool {
	syms := make(map[string]bool)
	for _, decl := range f.Decls {
		switch d := decl.(type) {
		case *ast.FuncDecl:
			if d.Name == nil || d.Name.Name == "_" || d.Name.Name == "init" {
				continue
			}
			syms[d.Name.Name] = true
			if d.Recv != nil && len(d.Recv.List) > 0 {
				if recvName := recvTypeName(d.Recv.List[0].Type); recvName != "" {
					syms[recvName+"_"+d.Name.Name] = true
				}
			}
		case *ast.GenDecl:
			for _, spec := range d.Specs {
				switch s := spec.(type) {
				case *ast.TypeSpec:
					if s.Name != nil && s.Name.Name != "_" {
						syms[s.Name.Name] = true
					}
				case *ast.ValueSpec:
					for _, id := range s.Names {
						if id.Name != "_" {
							syms[id.Name] = true
						}
					}
				}
			}
		}
	}
	return syms
}

func recvTypeName(expr ast.Expr) string {
	for {
		switch t := expr.(type) {
		case *ast.StarExpr:
			expr = t.X
		case *ast.IndexExpr:
			expr = t.X
		case *ast.IndexListExpr:
			expr = t.X
		case *ast.Ident:
			return t.Name
		default:
			return ""
		}
	}
}

type gitTreeEntry struct {
	blobSHA string
	path    string
}

func gitRevParse(repoDir, spec string) (string, error) {
	out, err := exec.Command("git", "-C", repoDir, "rev-parse", "--verify", spec).Output()
	if err != nil {
		return "", err
	}
	return strings.TrimSpace(string(out)), nil
}

func gitDiffChangedGoFiles(repoDir, parent, sha string) ([]string, error) {
	out, err := exec.Command("git", "-C", repoDir, "diff", "--name-only", parent, sha).Output()
	if err != nil {
		return nil, err
	}
	var files []string
	sc := bufio.NewScanner(bytes.NewReader(out))
	for sc.Scan() {
		p := strings.TrimSpace(sc.Text())
		if strings.HasSuffix(p, ".go") {
			files = append(files, p)
		}
	}
	return files, nil
}

func gitListGoFiles(repoDir, sha string) ([]gitTreeEntry, error) {
	out, err := exec.Command("git", "-C", repoDir, "ls-tree", "-r", "--format=%(objectname) %(path)", sha).Output()
	if err != nil {
		return nil, err
	}
	var entries []gitTreeEntry
	sc := bufio.NewScanner(bytes.NewReader(out))
	for sc.Scan() {
		blob, p, ok := strings.Cut(sc.Text(), " ")
		if !ok || !strings.HasSuffix(p, ".go") || shouldSkipGitPath(p) {
			continue
		}
		entries = append(entries, gitTreeEntry{blobSHA: blob, path: p})
	}
	return entries, nil
}

func gitReadBlobs(repoDir string, blobOrder []string) (map[string][]byte, error) {
	outMap := make(map[string][]byte, len(blobOrder))
	if len(blobOrder) == 0 {
		return outMap, nil
	}

	var stdinBuf bytes.Buffer
	for _, sha := range blobOrder {
		stdinBuf.WriteString(sha)
		stdinBuf.WriteByte('\n')
	}

	cmd := exec.Command("git", "-C", repoDir, "cat-file", "--batch")
	cmd.Stdin = &stdinBuf
	out, err := cmd.Output()
	if err != nil {
		return nil, fmt.Errorf("git cat-file --batch: %w", err)
	}

	r := bufio.NewReader(bytes.NewReader(out))
	for range blobOrder {
		hdr, err := r.ReadString('\n')
		if err != nil {
			return nil, fmt.Errorf("cat-file header: %w", err)
		}
		fields := strings.Fields(hdr)
		if len(fields) < 3 {
			continue
		}
		sha := fields[0]
		if fields[1] == "missing" {
			continue
		}
		size, err := strconv.Atoi(fields[2])
		if err != nil {
			return nil, fmt.Errorf("cat-file size %q: %w", fields[2], err)
		}
		buf := make([]byte, size)
		if _, err := io.ReadFull(r, buf); err != nil {
			return nil, fmt.Errorf("cat-file body %s: %w", sha, err)
		}
		_, _ = r.ReadByte() // trailing newline
		outMap[sha] = buf
	}
	return outMap, nil
}

func shouldSkipGitPath(p string) bool {
	return strings.HasPrefix(p, "testdata/") || strings.Contains(p, "/testdata/") ||
		strings.HasPrefix(p, "vendor/") || strings.Contains(p, "/vendor/")
}

func shortSHA(sha string) string {
	if len(sha) > 7 {
		return sha[:7]
	}
	return sha
}
