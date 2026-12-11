package decay

import (
	"cmp"
	"fmt"
	"go/ast"
	"go/build"
	"go/parser"
	"go/token"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"unicode"
	"unicode/utf8"
)

// Kind identifies a Tier-1 suite-decay finding.
type Kind string

const (
	// UncheckedMachine flags a fuzztape.Machine literal with no Check field.
	UncheckedMachine Kind = "UncheckedMachine"
	// ZombieSuspect flags a Test* function with no reachable failure signal.
	ZombieSuspect Kind = "ZombieSuspect"
	// DeletedTest flags a Test* function removed in a git commit whose target
	// symbol was not also removed in the same commit.
	DeletedTest Kind = "DeletedTest"
)

// Finding is a single Tier-1 decay lint finding.
type Finding struct {
	Kind    Kind   `json:"kind"`
	Pkg     string `json:"pkg"`
	File    string `json:"file"`
	Line    int    `json:"line,omitempty"`
	Name    string `json:"name"`
	Message string `json:"message"`
}

// Report is the result of a decay lint scan.
type Report struct {
	Findings []Finding `json:"findings"`
	Packages int       `json:"packages"`
	Tests    int       `json:"tests"`
	Machines int       `json:"machines"`
	Commit   string    `json:"commit,omitempty"`
}

// Options controls ScanDir and ScanCommit behavior.
type Options struct {
	// Tags is an optional comma-separated list of build tags.
	Tags string
	// Recursive walks subdirectories when true (as with "./...").
	Recursive bool

	// Unexported knobs used by fail-first regression tests to verify that
	// Gate 1 and Gate 2 are load-bearing.
	disablePkgVarTracking        bool
	disableSameCommitTargetCheck bool
}

const fuzztapeImportPath = `"github.com/tmc/fuzztape"`

// ScanDir walks dir and reports UncheckedMachine and ZombieSuspect findings.
func ScanDir(dir string, opts Options) (*Report, error) {
	if dir == "" {
		dir = "."
	}
	ctxt := buildContext(opts.Tags)

	type pkgKey struct {
		dir  string
		name string
	}
	testGroups := make(map[pkgKey][]*parsedFile)
	pkgDirs := make(map[string]bool)

	report := &Report{
		Findings: []Finding{},
	}

	walkFn := func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() {
			name := d.Name()
			if path != dir {
				if !opts.Recursive {
					return filepath.SkipDir
				}
				if name == "testdata" || name == "vendor" || name[0] == '.' || name[0] == '_' {
					return filepath.SkipDir
				}
				if _, err := os.Stat(filepath.Join(path, "go.mod")); err == nil {
					return filepath.SkipDir
				}
			}
			return nil
		}
		if !strings.HasSuffix(path, ".go") {
			return nil
		}
		ok, err := ctxt.MatchFile(filepath.Dir(path), filepath.Base(path))
		if err != nil || !ok {
			return nil
		}

		fset := token.NewFileSet()
		f, err := parser.ParseFile(fset, path, nil, parser.ParseComments)
		if err != nil {
			return nil
		}

		pkgDir := relPkgDir(dir, filepath.Dir(path))
		pkgDirs[pkgDir] = true

		pf := &parsedFile{
			fset:    fset,
			file:    f,
			pkgDir:  pkgDir,
			pkgName: f.Name.Name,
			path:    relFilePath(dir, path),
			isTest:  strings.HasSuffix(path, "_test.go"),
		}

		machines, unchecked := findUncheckedMachines(pf)
		report.Machines += machines
		report.Findings = append(report.Findings, unchecked...)

		if pf.isTest {
			key := pkgKey{dir: pkgDir, name: f.Name.Name}
			testGroups[key] = append(testGroups[key], pf)
		}
		return nil
	}

	if err := filepath.WalkDir(dir, walkFn); err != nil {
		return nil, fmt.Errorf("walk %s: %w", dir, err)
	}

	report.Packages = len(pkgDirs)

	for key, files := range testGroups {
		nTests, zombies := analyzeTestPackage(key.dir, files, !opts.disablePkgVarTracking)
		report.Tests += nTests
		report.Findings = append(report.Findings, zombies...)
	}

	sortFindings(report.Findings)
	return report, nil
}

type parsedFile struct {
	fset    *token.FileSet
	file    *ast.File
	pkgDir  string
	pkgName string
	path    string
	isTest  bool
}

func buildContext(tags string) *build.Context {
	ctxt := build.Default
	if tags != "" {
		ctxt.BuildTags = strings.Split(tags, ",")
	}
	return &ctxt
}

func relPkgDir(root, dir string) string {
	rel, err := filepath.Rel(root, dir)
	if err != nil {
		return filepath.ToSlash(dir)
	}
	return filepath.ToSlash(rel)
}

func relFilePath(root, path string) string {
	rel, err := filepath.Rel(root, path)
	if err != nil {
		return filepath.ToSlash(path)
	}
	return filepath.ToSlash(rel)
}

func sortFindings(findings []Finding) {
	slices.SortFunc(findings, func(a, b Finding) int {
		if c := cmp.Compare(a.File, b.File); c != 0 {
			return c
		}
		if c := cmp.Compare(a.Line, b.Line); c != 0 {
			return c
		}
		if c := cmp.Compare(a.Kind, b.Kind); c != 0 {
			return c
		}
		return cmp.Compare(a.Name, b.Name)
	})
}

// importName returns the identifier bound to importPath in f, or "" if not
// imported (or imported as _ or .).
func importName(f *ast.File, importPath, defaultName string) string {
	for _, spec := range f.Imports {
		if spec.Path.Value != importPath {
			continue
		}
		if spec.Name == nil {
			return defaultName
		}
		if name := spec.Name.Name; name != "_" && name != "." {
			return name
		}
	}
	return ""
}

// findUncheckedMachines scans pf for fuzztape.Machine[S]{...} composite
// literals that omit Check (and do not assign m.Check = ... in the same scope).
func findUncheckedMachines(pf *parsedFile) (total int, findings []Finding) {
	ftPkg := importName(pf.file, fuzztapeImportPath, "fuzztape")
	allowUnqualified := pf.pkgName == "fuzztape"

	// Collect all composite literals inside each top-level declaration so we can
	// report the enclosing function/var name and detect post-literal m.Check = ...
	for _, decl := range pf.file.Decls {
		switch d := decl.(type) {
		case *ast.FuncDecl:
			if d.Body == nil {
				continue
			}
			assignedCheck := collectAssignedCheckVars(d.Body)
			ast.Inspect(d.Body, func(n ast.Node) bool {
				cl, ok := n.(*ast.CompositeLit)
				if !ok || !isMachineType(cl.Type, ftPkg, allowUnqualified) {
					return true
				}
				if len(cl.Elts) == 0 {
					return true
				}
				total++
				if compositeHasCheck(cl) {
					return true
				}
				if varName := assignedVarForLit(d.Body, cl); varName != "" && assignedCheck[varName] {
					return true
				}
				line := pf.fset.Position(cl.Pos()).Line
				findings = append(findings, Finding{
					Kind:    UncheckedMachine,
					Pkg:     pf.pkgDir,
					File:    pf.path,
					Line:    line,
					Name:    d.Name.Name,
					Message: fmt.Sprintf("fuzztape.Machine in %s has no Check function", d.Name.Name),
				})
				return true
			})
		case *ast.GenDecl:
			if d.Tok != token.VAR {
				continue
			}
			for _, spec := range d.Specs {
				vs, ok := spec.(*ast.ValueSpec)
				if !ok {
					continue
				}
				for i, val := range vs.Values {
					varName := "Machine"
					if i < len(vs.Names) {
						varName = vs.Names[i].Name
					}
					ast.Inspect(val, func(n ast.Node) bool {
						cl, ok := n.(*ast.CompositeLit)
						if !ok || !isMachineType(cl.Type, ftPkg, allowUnqualified) || len(cl.Elts) == 0 {
							return true
						}
						total++
						if compositeHasCheck(cl) {
							return true
						}
						line := pf.fset.Position(cl.Pos()).Line
						findings = append(findings, Finding{
							Kind:    UncheckedMachine,
							Pkg:     pf.pkgDir,
							File:    pf.path,
							Line:    line,
							Name:    varName,
							Message: fmt.Sprintf("fuzztape.Machine %s has no Check function", varName),
						})
						return true
					})
				}
			}
		}
	}
	return total, findings
}

func isMachineType(expr ast.Expr, ftPkg string, allowUnqualified bool) bool {
	if expr == nil {
		return false
	}
	switch t := expr.(type) {
	case *ast.IndexExpr:
		expr = t.X
	case *ast.IndexListExpr:
		expr = t.X
	}
	switch x := expr.(type) {
	case *ast.SelectorExpr:
		if x.Sel.Name != "Machine" || ftPkg == "" {
			return false
		}
		id, ok := x.X.(*ast.Ident)
		return ok && id.Name == ftPkg
	case *ast.Ident:
		return allowUnqualified && x.Name == "Machine"
	default:
		return false
	}
}

func compositeHasCheck(cl *ast.CompositeLit) bool {
	hasKeyed := false
	for _, elt := range cl.Elts {
		kv, ok := elt.(*ast.KeyValueExpr)
		if !ok {
			continue
		}
		hasKeyed = true
		if id, ok := kv.Key.(*ast.Ident); ok && id.Name == "Check" {
			if valID, ok := kv.Value.(*ast.Ident); ok && valID.Name == "nil" {
				return false
			}
			return true
		}
	}
	if !hasKeyed && len(cl.Elts) >= 3 {
		if valID, ok := cl.Elts[2].(*ast.Ident); ok && valID.Name == "nil" {
			return false
		}
		return true
	}
	return false
}

func collectAssignedCheckVars(body *ast.BlockStmt) map[string]bool {
	assigned := make(map[string]bool)
	ast.Inspect(body, func(n ast.Node) bool {
		as, ok := n.(*ast.AssignStmt)
		if !ok || len(as.Lhs) != len(as.Rhs) {
			return true
		}
		for i, lhs := range as.Lhs {
			sel, ok := lhs.(*ast.SelectorExpr)
			if !ok || sel.Sel.Name != "Check" {
				continue
			}
			id, ok := sel.X.(*ast.Ident)
			if !ok {
				continue
			}
			if valID, ok := as.Rhs[i].(*ast.Ident); ok && valID.Name == "nil" {
				continue
			}
			assigned[id.Name] = true
		}
		return true
	})
	return assigned
}

func assignedVarForLit(body *ast.BlockStmt, target *ast.CompositeLit) string {
	var found string
	ast.Inspect(body, func(n ast.Node) bool {
		if found != "" {
			return false
		}
		as, ok := n.(*ast.AssignStmt)
		if !ok || len(as.Lhs) != len(as.Rhs) {
			return true
		}
		for i, rhs := range as.Rhs {
			if litMatchesExpr(rhs, target) {
				if id, ok := as.Lhs[i].(*ast.Ident); ok {
					found = id.Name
					return false
				}
			}
		}
		return true
	})
	return found
}

func litMatchesExpr(expr ast.Expr, target *ast.CompositeLit) bool {
	if expr == target {
		return true
	}
	if u, ok := expr.(*ast.UnaryExpr); ok && u.Op == token.AND {
		return u.X == target
	}
	return false
}

type funcFacts struct {
	file          string
	name          string
	line          int
	isTest        bool
	directAsserts int
	localCalls    []string
	tbArgCalls    []string
	writesPkgTB   []string
	readsPkgTB    bool
}

func analyzeTestPackage(pkgDir string, files []*parsedFile, trackPkgVars bool) (nTests int, findings []Finding) {
	// Step 1: Collect package-level variables and package-level testing.TB variables.
	pkgVars := make(map[string]bool)
	pkgTBVars := make(map[string]bool)
	pkgVarInitUsesTB := make(map[string]bool)

	if trackPkgVars {
		for _, pf := range files {
			testingPkg := importName(pf.file, `"testing"`, "testing")
			for _, decl := range pf.file.Decls {
				gd, ok := decl.(*ast.GenDecl)
				if !ok || gd.Tok != token.VAR {
					continue
				}
				for _, spec := range gd.Specs {
					vs, ok := spec.(*ast.ValueSpec)
					if !ok {
						continue
					}
					isTB := vs.Type != nil && isAnyTestingTBType(vs.Type, testingPkg)
					for _, id := range vs.Names {
						if id.Name == "_" {
							continue
						}
						pkgVars[id.Name] = true
						if isTB {
							pkgTBVars[id.Name] = true
						}
					}
				}
			}
		}

		// Also mark any package-level var that receives a TB parameter via assignment.
		for _, pf := range files {
			testingPkg := importName(pf.file, `"testing"`, "testing")
			for _, decl := range pf.file.Decls {
				fd, ok := decl.(*ast.FuncDecl)
				if !ok || fd.Body == nil {
					continue
				}
				tbNames := collectAllTBNames(fd, testingPkg)
				ast.Inspect(fd.Body, func(n ast.Node) bool {
					as, ok := n.(*ast.AssignStmt)
					if !ok || as.Tok != token.ASSIGN || len(as.Lhs) != len(as.Rhs) {
						return true
					}
					for i, lhs := range as.Lhs {
						lid, ok := lhs.(*ast.Ident)
						if !ok || !pkgVars[lid.Name] {
							continue
						}
						if rid, ok := as.Rhs[i].(*ast.Ident); ok && tbNames[rid.Name] {
							pkgTBVars[lid.Name] = true
						}
					}
					return true
				})
			}
		}

		// Check package-level var initializers (e.g., closures stored in vars) for
		// assertions or delegation using pkgTBVars.
		for _, pf := range files {
			for _, decl := range pf.file.Decls {
				gd, ok := decl.(*ast.GenDecl)
				if !ok || gd.Tok != token.VAR {
					continue
				}
				for _, spec := range gd.Specs {
					vs, ok := spec.(*ast.ValueSpec)
					if !ok {
						continue
					}
					for _, val := range vs.Values {
						markPkgTBUses(val, pkgTBVars, pkgVarInitUsesTB)
					}
				}
			}
		}
	}

	// Step 2: Analyze all functions in the test package.
	var allFns []funcFacts
	localFuncs := make(map[string]bool)
	canFail := make(map[string]bool)
	delegates := make(map[string]bool)
	pkgTBUsedToFail := make(map[string]bool)
	for v := range pkgVarInitUsesTB {
		pkgTBUsedToFail[v] = true
	}

	for _, pf := range files {
		testingPkg := importName(pf.file, `"testing"`, "testing")
		for _, decl := range pf.file.Decls {
			fd, ok := decl.(*ast.FuncDecl)
			if !ok || fd.Body == nil {
				continue
			}
			isTest := fd.Recv == nil && isUnitTestFunc(fd, testingPkg)
			ff := analyzeFuncBody(pf, fd, isTest, testingPkg, pkgTBVars, trackPkgVars, pkgTBUsedToFail)
			allFns = append(allFns, ff)
			localFuncs[ff.name] = true
			if ff.directAsserts > 0 {
				canFail[ff.name] = true
			}
		}
	}

	// Base case for external TB delegation: passing TB to a callee not defined locally.
	for _, fn := range allFns {
		for _, callee := range fn.tbArgCalls {
			if !localFuncs[callee] {
				delegates[fn.name] = true
			}
		}
		// Gate 1: if a function writes t into a package-level TB var that is used
		// to assert or delegate elsewhere in the package, and invokes at least one
		// call, treat it as delegating through that package-level TB var.
		if trackPkgVars && len(fn.localCalls) > 0 {
			for _, v := range fn.writesPkgTB {
				if pkgTBUsedToFail[v] {
					delegates[fn.name] = true
				}
			}
		}
	}

	// Fixpoint propagation over localCalls.
	changed := true
	for changed {
		changed = false
		for _, fn := range allFns {
			for _, callee := range fn.localCalls {
				if canFail[callee] && !canFail[fn.name] {
					canFail[fn.name] = true
					changed = true
				}
				if delegates[callee] && !delegates[fn.name] {
					delegates[fn.name] = true
					changed = true
				}
			}
		}
	}

	for _, fn := range allFns {
		if !fn.isTest {
			continue
		}
		nTests++
		if fn.directAsserts > 0 || canFail[fn.name] || delegates[fn.name] {
			continue
		}
		findings = append(findings, Finding{
			Kind:    ZombieSuspect,
			Pkg:     pkgDir,
			File:    fn.file,
			Line:    fn.line,
			Name:    fn.name,
			Message: fmt.Sprintf("test %s has no reachable assertion or failure call", fn.name),
		})
	}
	return nTests, findings
}

func markPkgTBUses(node ast.Node, pkgTBVars, used map[string]bool) {
	ast.Inspect(node, func(n ast.Node) bool {
		call, ok := n.(*ast.CallExpr)
		if !ok {
			return true
		}
		if sel, ok := call.Fun.(*ast.SelectorExpr); ok {
			if id, ok := sel.X.(*ast.Ident); ok && pkgTBVars[id.Name] {
				if isTBAssertMethod(sel.Sel.Name, len(call.Args)) {
					used[id.Name] = true
				}
			}
		}
		for _, arg := range call.Args {
			if id, ok := arg.(*ast.Ident); ok && pkgTBVars[id.Name] {
				used[id.Name] = true
			}
		}
		return true
	})
}

func analyzeFuncBody(pf *parsedFile, fd *ast.FuncDecl, isTest bool, testingPkg string, pkgTBVars map[string]bool, trackPkgVars bool, pkgTBUsedToFail map[string]bool) funcFacts {
	ff := funcFacts{
		file:   pf.path,
		name:   fd.Name.Name,
		line:   pf.fset.Position(fd.Pos()).Line,
		isTest: isTest,
	}

	tbNames := collectAllTBNames(fd, testingPkg)
	localCallSet := make(map[string]bool)
	tbArgCallSet := make(map[string]bool)
	writesPkgTBSet := make(map[string]bool)

	ast.Inspect(fd.Body, func(n ast.Node) bool {
		if trackPkgVars {
			if as, ok := n.(*ast.AssignStmt); ok && as.Tok == token.ASSIGN && len(as.Lhs) == len(as.Rhs) {
				for i, lhs := range as.Lhs {
					lid, ok := lhs.(*ast.Ident)
					if !ok || !pkgTBVars[lid.Name] {
						continue
					}
					if rid, ok := as.Rhs[i].(*ast.Ident); ok && tbNames[rid.Name] {
						writesPkgTBSet[lid.Name] = true
					}
				}
			}
		}

		call, ok := n.(*ast.CallExpr)
		if !ok {
			return true
		}

		switch fun := call.Fun.(type) {
		case *ast.Ident:
			if fun.Name == "panic" {
				ff.directAsserts++
				return true
			}
			localCallSet[fun.Name] = true
			if callPassesTB(call.Args, tbNames) {
				tbArgCallSet[fun.Name] = true
			}
			if trackPkgVars {
				for _, v := range passedPkgTBVars(call.Args, pkgTBVars) {
					tbArgCallSet[fun.Name] = true
					pkgTBUsedToFail[v] = true
					ff.readsPkgTB = true
				}
			}
		case *ast.SelectorExpr:
			selName := fun.Sel.Name
			if isTBAssertMethod(selName, len(call.Args)) {
				switch recv := fun.X.(type) {
				case *ast.Ident:
					if tbNames[recv.Name] {
						ff.directAsserts++
						return true
					}
					if trackPkgVars && pkgTBVars[recv.Name] {
						ff.directAsserts++
						pkgTBUsedToFail[recv.Name] = true
						ff.readsPkgTB = true
						return true
					}
				default:
					// e.g. h.t.Fatalf(...) or getter().Errorf(...)
					ff.directAsserts++
					return true
				}
			}
			// Do not treat t.Run / t.Cleanup / t.Log* as external TB delegation.
			if recvID, ok := fun.X.(*ast.Ident); ok && (tbNames[recvID.Name] || (trackPkgVars && pkgTBVars[recvID.Name])) {
				return true
			}
			localCallSet[selName] = true
			if callPassesTB(call.Args, tbNames) {
				tbArgCallSet[selName] = true
			}
			if trackPkgVars {
				for _, v := range passedPkgTBVars(call.Args, pkgTBVars) {
					tbArgCallSet[selName] = true
					pkgTBUsedToFail[v] = true
					ff.readsPkgTB = true
				}
			}
		}
		return true
	})

	for name := range localCallSet {
		ff.localCalls = append(ff.localCalls, name)
	}
	for name := range tbArgCallSet {
		ff.tbArgCalls = append(ff.tbArgCalls, name)
	}
	for name := range writesPkgTBSet {
		ff.writesPkgTB = append(ff.writesPkgTB, name)
	}
	slices.Sort(ff.localCalls)
	slices.Sort(ff.tbArgCalls)
	slices.Sort(ff.writesPkgTB)
	return ff
}

func collectAllTBNames(fd *ast.FuncDecl, testingPkg string) map[string]bool {
	tbNames := collectTBParamNames(fd.Type, testingPkg)
	ast.Inspect(fd.Body, func(n ast.Node) bool {
		switch x := n.(type) {
		case *ast.FuncLit:
			for k := range collectTBParamNames(x.Type, testingPkg) {
				tbNames[k] = true
			}
		case *ast.AssignStmt:
			if x.Tok == token.DEFINE && len(x.Lhs) == len(x.Rhs) {
				for i, rhs := range x.Rhs {
					if rid, ok := rhs.(*ast.Ident); ok && tbNames[rid.Name] {
						if lid, ok := x.Lhs[i].(*ast.Ident); ok && lid.Name != "_" {
							tbNames[lid.Name] = true
						}
					}
				}
			}
		}
		return true
	})
	return tbNames
}

func collectTBParamNames(ft *ast.FuncType, testingPkg string) map[string]bool {
	names := make(map[string]bool)
	if ft == nil || ft.Params == nil || testingPkg == "" {
		return names
	}
	for _, field := range ft.Params.List {
		if isAnyTestingTBType(field.Type, testingPkg) {
			for _, id := range field.Names {
				if id.Name != "_" {
					names[id.Name] = true
				}
			}
		}
	}
	return names
}

func isUnitTestFunc(fd *ast.FuncDecl, testingPkg string) bool {
	if fd.Name == nil || testingPkg == "" {
		return false
	}
	name := fd.Name.Name
	if !isTestName(name) || name == "TestMain" {
		return false
	}
	if fd.Type.Params == nil || len(fd.Type.Params.List) != 1 {
		return false
	}
	if len(fd.Type.Params.List[0].Names) > 1 {
		return false
	}
	return isTestingType(fd.Type.Params.List[0].Type, testingPkg, "T")
}

func isTestName(name string) bool {
	if !strings.HasPrefix(name, "Test") {
		return false
	}
	if len(name) == len("Test") {
		return true
	}
	r, _ := utf8.DecodeRuneInString(name[len("Test"):])
	return !unicode.IsLower(r)
}

func isAnyTestingTBType(expr ast.Expr, testingPkg string) bool {
	if testingPkg == "" {
		return false
	}
	return isTestingType(expr, testingPkg, "T") ||
		isTestingType(expr, testingPkg, "B") ||
		isTestingType(expr, testingPkg, "F") ||
		isTestingType(expr, testingPkg, "TB")
}

func isTestingType(expr ast.Expr, testingPkg, want string) bool {
	if star, ok := expr.(*ast.StarExpr); ok {
		expr = star.X
	}
	sel, ok := expr.(*ast.SelectorExpr)
	if !ok {
		return false
	}
	pkgIdent, ok := sel.X.(*ast.Ident)
	if !ok {
		return false
	}
	return pkgIdent.Name == testingPkg && sel.Sel.Name == want
}

func isTBAssertMethod(name string, nArgs int) bool {
	switch name {
	case "Errorf", "Fail", "FailNow", "Fatal", "Fatalf":
		return true
	case "Error":
		return nArgs > 0
	default:
		return false
	}
}

func callPassesTB(args []ast.Expr, tbNames map[string]bool) bool {
	for _, arg := range args {
		if id, ok := arg.(*ast.Ident); ok && tbNames[id.Name] {
			return true
		}
	}
	return false
}

func passedPkgTBVars(args []ast.Expr, pkgTBVars map[string]bool) []string {
	var out []string
	for _, arg := range args {
		if id, ok := arg.(*ast.Ident); ok && pkgTBVars[id.Name] {
			out = append(out, id.Name)
		}
	}
	return out
}
