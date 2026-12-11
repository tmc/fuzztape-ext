package machinegen

import (
	"bytes"
	"errors"
	"fmt"
	"go/format"
	"go/types"
	"sort"
	"strings"
	"unicode"

	"golang.org/x/tools/go/packages"
)

// Config configures [Generate].
type Config struct {
	// Package is the Go import path or package pattern (e.g. "container/list").
	Package string
	// TypeName is the exported type name inside Package (e.g. "List").
	TypeName string
	// Dir is the optional working directory for loading Package.
	Dir string
	// OutPkg is the package clause of the generated test file.
	// Defaults to "<pkg>_test".
	OutPkg string
	// TestName is the generated test function name.
	// Defaults to "Test<TypeName>Machine".
	TestName string
	// Iterations is the default case count passed to Machine.Run (default 100).
	Iterations int
	// MaxOps is the default Machine.MaxOps (default 24).
	MaxOps int
	// RaceDiff adds a concurrent -race differential test alongside the Machine.
	RaceDiff bool
	// NoPanic adds an explicit no-panic check annotation in Check.
	NoPanic bool
}

// MethodInfo describes one exported method inspected on the target type.
type MethodInfo struct {
	Name       string
	Signature  string
	Skipped    bool
	SkipReason string
}

// Result holds the formatted Go test source and method summary returned by
// [Generate].
type Result struct {
	Source  []byte
	Methods []MethodInfo
	Skipped []MethodInfo
}

// Generate loads cfg.Package, inspects exported methods on *cfg.TypeName, and
// returns a formatted Go test file containing a runnable [fuzztape.Machine]
// skeleton.
func Generate(cfg Config) (*Result, error) {
	if cfg.Package == "" {
		return nil, errors.New("machinegen: Package is required")
	}
	if cfg.TypeName == "" {
		return nil, errors.New("machinegen: TypeName is required")
	}
	iters := cfg.Iterations
	if iters <= 0 {
		iters = 100
	}
	maxOps := cfg.MaxOps
	if maxOps <= 0 {
		maxOps = 24
	}

	loadCfg := &packages.Config{
		Mode: packages.NeedName | packages.NeedTypes | packages.NeedTypesInfo,
		Dir:  cfg.Dir,
	}
	pkgs, err := packages.Load(loadCfg, cfg.Package)
	if err != nil {
		return nil, fmt.Errorf("machinegen: load %q: %w", cfg.Package, err)
	}
	if len(pkgs) == 0 {
		return nil, fmt.Errorf("machinegen: no packages matched %q", cfg.Package)
	}
	pkg := pkgs[0]
	if len(pkg.Errors) > 0 {
		return nil, fmt.Errorf("machinegen: package %q errors: %v", cfg.Package, pkg.Errors[0])
	}

	obj := pkg.Types.Scope().Lookup(cfg.TypeName)
	if obj == nil {
		return nil, fmt.Errorf("machinegen: type %q not found in %q", cfg.TypeName, pkg.PkgPath)
	}
	tn, ok := obj.(*types.TypeName)
	if !ok {
		return nil, fmt.Errorf("machinegen: %q in %q is not a type", cfg.TypeName, pkg.PkgPath)
	}

	targetType := tn.Type()
	ptrType := types.NewPointer(targetType)
	mset := types.NewMethodSet(ptrType)

	// Look for a zero-arg constructor New() or New<TypeName>() returning *T.
	ctor := findZeroArgConstructor(pkg.Types, tn)

	// First pass: discover pointer handle types from the same package that are
	// returned by methods and accepted by other methods (e.g. *list.Element).
	returnedPtrs := map[string]*types.Pointer{}
	for i := range mset.Len() {
		fn, ok := mset.At(i).Obj().(*types.Func)
		if !ok || !fn.Exported() {
			continue
		}
		sig := fn.Type().(*types.Signature)
		for j := range sig.Results().Len() {
			if p, ok := sig.Results().At(j).Type().(*types.Pointer); ok {
				if named, ok := p.Elem().(*types.Named); ok && named.Obj().Pkg() == pkg.Types && named.Obj().Exported() && named.Obj().Name() != cfg.TypeName {
					returnedPtrs[named.Obj().Name()] = p
				}
			}
		}
	}

	outPkg := cfg.OutPkg
	if outPkg == "" {
		outPkg = pkg.Name + "_test"
	}
	testName := cfg.TestName
	if testName == "" {
		testName = "Test" + cfg.TypeName + "Machine"
	}
	pkgAlias := pkg.Name
	stateName := lowerFirst(cfg.TypeName) + "State"

	var ops []generatedOp
	res := &Result{}
	usedHandles := map[string]bool{}
	usesFmt := false
	usesSync := cfg.RaceDiff

	for i := range mset.Len() {
		fn, ok := mset.At(i).Obj().(*types.Func)
		if !ok || !fn.Exported() {
			continue
		}
		sig := fn.Type().(*types.Signature)
		if sig.Variadic() {
			mi := MethodInfo{Name: fn.Name(), Signature: sig.String(), Skipped: true, SkipReason: "variadic parameters"}
			res.Skipped = append(res.Skipped, mi)
			continue
		}

		var drawLines []string
		var callArgs []string
		var recordParts []string
		var whenConds []string
		skipReason := ""

		for j := range sig.Params().Len() {
			p := sig.Params().At(j)
			pName := fmt.Sprintf("a%d", j)
			expr, handleName, ok := drawExprForType(p.Type(), pName, pkg.Types, returnedPtrs)
			if !ok {
				skipReason = fmt.Sprintf("unsupported param %d type %s", j, p.Type())
				break
			}
			drawLines = append(drawLines, expr...)
			callArgs = append(callArgs, pName)
			if handleName != "" {
				usedHandles[handleName] = true
				cond := fmt.Sprintf("len(s.handles%s) > 0", handleName)
				if !slicesContains(whenConds, cond) {
					whenConds = append(whenConds, cond)
				}
			} else if isSimpleRecordable(p.Type()) {
				usesFmt = true
				recordParts = append(recordParts, fmt.Sprintf("fmt.Sprint(%s)", pName))
			}
		}

		if skipReason != "" {
			mi := MethodInfo{Name: fn.Name(), Signature: sig.String(), Skipped: true, SkipReason: skipReason}
			res.Skipped = append(res.Skipped, mi)
			continue
		}

		// Capture returned handle if any.
		var retHandle string
		var retIdx int
		for j := range sig.Results().Len() {
			if p, ok := sig.Results().At(j).Type().(*types.Pointer); ok {
				if named, ok := p.Elem().(*types.Named); ok && returnedPtrs[named.Obj().Name()] != nil {
					retHandle = named.Obj().Name()
					retIdx = j
					usedHandles[retHandle] = true
					break
				}
			}
		}

		ops = append(ops, generatedOp{
			name:        fn.Name(),
			drawLines:   drawLines,
			callArgs:    callArgs,
			recordParts: recordParts,
			whenConds:   whenConds,
			numResults:  sig.Results().Len(),
			retHandle:   retHandle,
			retIdx:      retIdx,
		})
		res.Methods = append(res.Methods, MethodInfo{Name: fn.Name(), Signature: sig.String()})
	}

	sort.Slice(ops, func(i, j int) bool { return ops[i].name < ops[j].name })

	var buf bytes.Buffer
	fmt.Fprintf(&buf, "// Code generated by machinegen; edit TODO hooks to add your model and invariants.\n\n")
	fmt.Fprintf(&buf, "package %s\n\n", outPkg)
	fmt.Fprintf(&buf, "import (\n")
	if usesFmt && pkg.PkgPath != "fmt" {
		fmt.Fprintf(&buf, "\t\"fmt\"\n")
	}
	if usesSync && pkg.PkgPath != "sync" {
		fmt.Fprintf(&buf, "\t\"sync\"\n")
	}
	fmt.Fprintf(&buf, "\t\"testing\"\n\n")
	fmt.Fprintf(&buf, "\t%q\n", pkg.PkgPath)
	fmt.Fprintf(&buf, "\t\"github.com/tmc/fuzztape\"\n")
	fmt.Fprintf(&buf, ")\n\n")

	// State struct.
	fmt.Fprintf(&buf, "type %s struct {\n", stateName)
	fmt.Fprintf(&buf, "\tsut *%s.%s\n", pkgAlias, cfg.TypeName)
	handleNames := make([]string, 0, len(usedHandles))
	for h := range usedHandles {
		handleNames = append(handleNames, h)
	}
	sort.Strings(handleNames)
	for _, h := range handleNames {
		fmt.Fprintf(&buf, "\thandles%s []*%s.%s\n", h, pkgAlias, h)
	}
	fmt.Fprintf(&buf, "\t// TODO: add reference model fields here.\n")
	fmt.Fprintf(&buf, "}\n\n")

	// Machine constructor.
	machineFn := lowerFirst(cfg.TypeName) + "Machine"
	fmt.Fprintf(&buf, "func %s() fuzztape.Machine[*%s] {\n", machineFn, stateName)
	fmt.Fprintf(&buf, "\treturn fuzztape.Machine[*%s]{\n", stateName)
	fmt.Fprintf(&buf, "\t\tMaxOps: %d,\n", maxOps)
	fmt.Fprintf(&buf, "\t\tInit: func(t *fuzztape.T) *%s {\n", stateName)
	if ctor != "" {
		fmt.Fprintf(&buf, "\t\t\treturn &%s{sut: %s.%s()}\n", stateName, pkgAlias, ctor)
	} else {
		fmt.Fprintf(&buf, "\t\t\treturn &%s{sut: new(%s.%s)}\n", stateName, pkgAlias, cfg.TypeName)
	}
	fmt.Fprintf(&buf, "\t\t},\n")
	fmt.Fprintf(&buf, "\t\tOps: []fuzztape.Op[*%s]{\n", stateName)
	for _, op := range ops {
		fmt.Fprintf(&buf, "\t\t\t{\n")
		fmt.Fprintf(&buf, "\t\t\t\tName: %q,\n", op.name)
		if len(op.whenConds) > 0 {
			fmt.Fprintf(&buf, "\t\t\t\tWhen: func(s *%s) bool { return %s },\n", stateName, strings.Join(op.whenConds, " && "))
		}
		fmt.Fprintf(&buf, "\t\t\t\tApply: func(t *fuzztape.T, s *%s) {\n", stateName)
		for _, dl := range op.drawLines {
			fmt.Fprintf(&buf, "\t\t\t\t\t%s\n", dl)
		}
		if len(op.recordParts) > 0 {
			fmt.Fprintf(&buf, "\t\t\t\t\tt.RecordArgs(%s)\n", strings.Join(op.recordParts, ` + "," + `))
		}
		call := fmt.Sprintf("s.sut.%s(%s)", op.name, strings.Join(op.callArgs, ", "))
		if op.retHandle != "" {
			lhs := make([]string, op.numResults)
			for k := range lhs {
				lhs[k] = "_"
			}
			lhs[op.retIdx] = "h"
			fmt.Fprintf(&buf, "\t\t\t\t\t%s := %s\n", strings.Join(lhs, ", "), call)
			fmt.Fprintf(&buf, "\t\t\t\t\tif h != nil {\n")
			fmt.Fprintf(&buf, "\t\t\t\t\t\ts.handles%s = append(s.handles%s, h)\n", op.retHandle, op.retHandle)
			fmt.Fprintf(&buf, "\t\t\t\t\t}\n")
		} else {
			fmt.Fprintf(&buf, "\t\t\t\t\t%s\n", call)
		}
		fmt.Fprintf(&buf, "\t\t\t\t\t// TODO: update reference model for %s.\n", op.name)
		fmt.Fprintf(&buf, "\t\t\t\t},\n")
		fmt.Fprintf(&buf, "\t\t\t},\n")
	}
	for _, sk := range res.Skipped {
		fmt.Fprintf(&buf, "\t\t\t// Skipped %s: %s\n", sk.Name, sk.SkipReason)
	}
	fmt.Fprintf(&buf, "\t\t},\n")
	fmt.Fprintf(&buf, "\t\tCheck: func(t *fuzztape.T, s *%s) {\n", stateName)
	if cfg.NoPanic {
		fmt.Fprintf(&buf, "\t\t\t// NoPanic mode: fuzztape automatically fails the case if any op panics.\n")
	}
	fmt.Fprintf(&buf, "\t\t\t// TODO: assert invariants and compare s.sut against your reference model.\n")
	fmt.Fprintf(&buf, "\t\t\t_ = s.sut\n")
	fmt.Fprintf(&buf, "\t\t},\n")
	fmt.Fprintf(&buf, "\t}\n")
	fmt.Fprintf(&buf, "}\n\n")

	fmt.Fprintf(&buf, "func %s(t *testing.T) {\n", testName)
	fmt.Fprintf(&buf, "\t%s().Run(t, %d)\n", machineFn, iters)
	fmt.Fprintf(&buf, "}\n")

	if cfg.RaceDiff {
		fmt.Fprintf(&buf, "\nfunc %sRaceDiff(t *testing.T) {\n", testName)
		fmt.Fprintf(&buf, "\t// Concurrent self-check under go test -race.\n")
		fmt.Fprintf(&buf, "\tvar wg sync.WaitGroup\n")
		fmt.Fprintf(&buf, "\twg.Add(2)\n")
		fmt.Fprintf(&buf, "\tgo func() { defer wg.Done(); %s().Exec([]byte{1, 2, 3, 4, 5, 6, 7, 8}) }()\n", machineFn)
		fmt.Fprintf(&buf, "\tgo func() { defer wg.Done(); %s().Exec([]byte{1, 2, 3, 4, 5, 6, 7, 8}) }()\n", machineFn)
		fmt.Fprintf(&buf, "\twg.Wait()\n")
		fmt.Fprintf(&buf, "}\n")
	}

	formatted, err := format.Source(buf.Bytes())
	if err != nil {
		return nil, fmt.Errorf("machinegen: format generated source: %w\n%s", err, buf.String())
	}
	res.Source = formatted
	return res, nil
}

type generatedOp struct {
	name        string
	drawLines   []string
	callArgs    []string
	recordParts []string
	whenConds   []string
	numResults  int
	retHandle   string
	retIdx      int
}

func findZeroArgConstructor(pkg *types.Package, tn *types.TypeName) string {
	for _, name := range []string{"New", "New" + tn.Name()} {
		obj := pkg.Scope().Lookup(name)
		fn, ok := obj.(*types.Func)
		if !ok || !fn.Exported() {
			continue
		}
		sig, ok := fn.Type().(*types.Signature)
		if !ok || sig.Params().Len() != 0 || sig.Results().Len() != 1 {
			continue
		}
		if p, ok := sig.Results().At(0).Type().(*types.Pointer); ok && types.Identical(p.Elem(), tn.Type()) {
			return name
		}
	}
	return ""
}

func drawExprForType(typ types.Type, varName string, pkg *types.Package, handles map[string]*types.Pointer) (lines []string, handleName string, ok bool) {
	// Pointer to a tracked handle type in the same package (e.g. *list.Element).
	if p, isPtr := typ.(*types.Pointer); isPtr {
		if named, isNamed := p.Elem().(*types.Named); isNamed && named.Obj().Pkg() == pkg {
			if handles[named.Obj().Name()] != nil {
				h := named.Obj().Name()
				return []string{fmt.Sprintf("%s := fuzztape.Pick(t, s.handles%s)", varName, h)}, h, true
			}
		}
		return nil, "", false
	}

	// Empty interface (any).
	if iface, isIface := typ.Underlying().(*types.Interface); isIface && iface.Empty() {
		return []string{fmt.Sprintf("%s := any(t.IntN(16))", varName)}, "", true
	}

	// Simple callback func(...) bool (e.g. sync.Map.Range).
	if sig, isSig := typ.Underlying().(*types.Signature); isSig {
		if sig.Results().Len() == 1 {
			if b, ok := sig.Results().At(0).Type().Underlying().(*types.Basic); ok && b.Kind() == types.Bool {
				var params []string
				for i := range sig.Params().Len() {
					pt := sig.Params().At(i).Type()
					if iface, ok := pt.Underlying().(*types.Interface); ok && iface.Empty() {
						params = append(params, "any")
					} else {
						return nil, "", false
					}
				}
				return []string{fmt.Sprintf("%s := func(%s) bool { return true }", varName, strings.Join(params, ", "))}, "", true
			}
		}
		return nil, "", false
	}

	// Slice of bytes.
	if sl, isSlice := typ.Underlying().(*types.Slice); isSlice {
		if b, ok := sl.Elem().Underlying().(*types.Basic); ok && b.Kind() == types.Uint8 {
			return []string{fmt.Sprintf("%s := t.Bytes(16)", varName)}, "", true
		}
		return nil, "", false
	}

	// Basic types.
	b, isBasic := typ.Underlying().(*types.Basic)
	if !isBasic {
		return nil, "", false
	}
	switch b.Kind() {
	case types.Bool:
		return []string{fmt.Sprintf("%s := t.Bool()", varName)}, "", true
	case types.Uint8:
		return []string{fmt.Sprintf("%s := t.Byte()", varName)}, "", true
	case types.Int:
		return []string{fmt.Sprintf("%s := t.IntN(64)", varName)}, "", true
	case types.Int8:
		return []string{fmt.Sprintf("%s := int8(t.IntN(64))", varName)}, "", true
	case types.Int16:
		return []string{fmt.Sprintf("%s := int16(t.IntN(64))", varName)}, "", true
	case types.Int32:
		return []string{fmt.Sprintf("%s := rune('a' + t.IntN(26))", varName)}, "", true
	case types.Int64:
		return []string{fmt.Sprintf("%s := int64(t.IntN(64))", varName)}, "", true
	case types.Uint:
		return []string{fmt.Sprintf("%s := uint(t.IntN(64))", varName)}, "", true
	case types.Uint16:
		return []string{fmt.Sprintf("%s := uint16(t.IntN(64))", varName)}, "", true
	case types.Uint32:
		return []string{fmt.Sprintf("%s := uint32(t.IntN(64))", varName)}, "", true
	case types.Uint64:
		return []string{fmt.Sprintf("%s := t.Uint64() %% 64", varName)}, "", true
	case types.Float32:
		return []string{fmt.Sprintf("%s := float32(t.IntN(100))", varName)}, "", true
	case types.Float64:
		return []string{fmt.Sprintf("%s := float64(t.IntN(100))", varName)}, "", true
	case types.String:
		return []string{fmt.Sprintf("%s := fuzztape.StringASCII(8)(t.Tape)", varName)}, "", true
	default:
		return nil, "", false
	}
}

func isSimpleRecordable(typ types.Type) bool {
	if iface, ok := typ.Underlying().(*types.Interface); ok && iface.Empty() {
		return true
	}
	_, isBasic := typ.Underlying().(*types.Basic)
	return isBasic
}

func slicesContains(ss []string, want string) bool {
	for _, s := range ss {
		if s == want {
			return true
		}
	}
	return false
}

func lowerFirst(s string) string {
	if s == "" {
		return ""
	}
	r := []rune(s)
	r[0] = unicode.ToLower(r[0])
	return string(r)
}
