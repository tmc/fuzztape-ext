// Package autoproj provides zero-boilerplate reflection-based EFSM
// projection and key-alphabet extraction for Bubble Tea models.
package autoproj

import (
	"fmt"
	"reflect"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/charmbracelet/bubbles/key"
	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"
)

// KeySpec pairs a canonical key name with its real tea.KeyMsg.
type KeySpec struct {
	Name string
	Msg  tea.KeyMsg
}

// Projector configures automatic reflection-based projection of a Bubble Tea
// model into a discrete control mode and an integer context map.
type Projector struct {
	// MaxDepth bounds recursive struct traversal for Project (0 means DefaultMaxDepth).
	MaxDepth int
	// KeyDepth bounds recursive struct traversal for ExtractKeyAlphabet (0 means DefaultKeyDepth).
	KeyDepth int
	// FieldFilter, if non-nil, selects which field/method paths contribute to mode.
	// Ctx extraction is unaffected unless the field type itself is skipped.
	FieldFilter func(path string) bool
	// DisableZeroArgMethods disables calling value-receiver 0-arg bool/Stringer/int
	// methods on the root model.
	DisableZeroArgMethods bool
}

const (
	// DefaultMaxDepth is the default struct traversal depth for Project.
	DefaultMaxDepth = 4
	// DefaultKeyDepth is the default struct traversal depth for ExtractKeyAlphabet,
	// covering top-level key.Binding and KeyMap fields without descending into
	// nested child input widgets.
	DefaultKeyDepth = 2
)

// DefaultProjector is the zero-config projector used by Project and ExtractKeyAlphabet.
var DefaultProjector = Projector{
	MaxDepth: DefaultMaxDepth,
	KeyDepth: DefaultKeyDepth,
}

// Project inspects model with DefaultProjector and returns a deterministic
// discrete control-mode key and a numeric context feature map.
func Project(model any) (mode string, ctx map[string]int) {
	return DefaultProjector.Project(model)
}

// ExtractKeyAlphabet inspects model via reflection and extracts a deduplicated
// slice of KeySpecs from all key.Binding fields (including nested and disabled
// bindings, which may become active in other modes).
func ExtractKeyAlphabet(model any) []KeySpec {
	return DefaultProjector.ExtractKeyAlphabet(model)
}

var (
	keyBindingType  = reflect.TypeOf(key.Binding{})
	stringerType    = reflect.TypeOf((*fmt.Stringer)(nil)).Elem()
	styleType       = reflect.TypeOf(lipgloss.Style{})
	timeType        = reflect.TypeOf(time.Time{})
	durationType    = reflect.TypeOf(time.Duration(0))
	keyMsgNameTable = buildKeyMsgNameTable()
)

func buildKeyMsgNameTable() map[string]tea.KeyType {
	m := make(map[string]tea.KeyType)
	// Cover control keys 0..31, 127, and negative special KeyType constants.
	for i := 0; i <= 127; i++ {
		kt := tea.KeyType(i)
		if name := kt.String(); name != "" && name != "runes" {
			if _, exists := m[name]; !exists {
				m[name] = kt
			}
		}
	}
	for kt := tea.KeyUp; kt >= tea.KeyF20; kt-- {
		if name := kt.String(); name != "" && name != "runes" {
			if _, exists := m[name]; !exists {
				m[name] = kt
			}
		}
	}
	m["space"] = tea.KeySpace
	m[" "] = tea.KeySpace
	return m
}

// ParseKeyMsg converts a bubbles/key binding string (e.g. "pgup", "ctrl+c",
// "alt+left", "enter", " ", "/") into the corresponding tea.KeyMsg.
func ParseKeyMsg(s string) (tea.KeyMsg, bool) {
	if s == "" {
		return tea.KeyMsg{}, false
	}
	if kt, ok := keyMsgNameTable[s]; ok {
		return tea.KeyMsg{Type: kt}, true
	}
	if rest, ok := strings.CutPrefix(s, "alt+"); ok {
		if msg, ok := ParseKeyMsg(rest); ok {
			msg.Alt = true
			return msg, true
		}
		return tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune(rest), Alt: true}, true
	}
	return tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune(s)}, true
}

func keySpecName(s string) string {
	if s == " " {
		return "space"
	}
	return s
}

type fieldKind uint8

const (
	fkBool fieldKind = iota
	fkSignedEnum
	fkUnsignedEnum
	fkSignedInt
	fkUnsignedInt
	fkLen
	fkStringLen
)

type fieldPlan struct {
	index []int
	name  string
	kind  fieldKind
}

type methodKind uint8

const (
	mkBool methodKind = iota
	mkEnum
	mkInt
)

type methodPlan struct {
	index int
	name  string
	kind  methodKind
}

type typePlan struct {
	fields     []fieldPlan
	methods    []methodPlan
	hasDynamic bool // true if any pointer/interface field requires dynamic fallback
}

type planKey struct {
	typ            reflect.Type
	maxDepth       int
	includeMethods bool
}

var planCache sync.Map // map[planKey]*typePlan

func getTypePlan(t reflect.Type, maxDepth int, includeMethods bool) *typePlan {
	k := planKey{typ: t, maxDepth: maxDepth, includeMethods: includeMethods}
	if cached, ok := planCache.Load(k); ok {
		return cached.(*typePlan)
	}
	pl := buildTypePlan(t, maxDepth, includeMethods)
	actual, _ := planCache.LoadOrStore(k, pl)
	return actual.(*typePlan)
}

func buildTypePlan(t reflect.Type, maxDepth int, includeMethods bool) *typePlan {
	pl := &typePlan{}
	if t.Kind() == reflect.Struct {
		buildStructPlan(t, "", nil, 0, maxDepth, pl)
	}
	if includeMethods && t.Kind() == reflect.Struct {
		for i := range t.NumMethod() {
			m := t.Method(i)
			if !m.IsExported() || m.Type.NumIn() != 1 || m.Type.NumOut() != 1 {
				continue
			}
			outType := m.Type.Out(0)
			switch {
			case outType.Kind() == reflect.Bool:
				pl.methods = append(pl.methods, methodPlan{index: i, name: m.Name, kind: mkBool})
			case isEnumKind(outType.Kind()) && outType.Implements(stringerType):
				pl.methods = append(pl.methods, methodPlan{index: i, name: m.Name, kind: mkEnum})
			case isSignedIntKind(outType.Kind()) && !outType.Implements(stringerType):
				pl.methods = append(pl.methods, methodPlan{index: i, name: m.Name, kind: mkInt})
			}
		}
	}
	return pl
}

func buildStructPlan(t reflect.Type, prefix string, idxPath []int, depth, maxDepth int, pl *typePlan) {
	if depth >= maxDepth {
		return
	}
	for i := range t.NumField() {
		sf := t.Field(i)
		ft := sf.Type
		if shouldSkipType(ft) {
			continue
		}
		name := sf.Name
		if prefix != "" {
			name = prefix + "." + sf.Name
		}
		path := append(append([]int(nil), idxPath...), i)

		switch ft.Kind() {
		case reflect.Bool:
			pl.fields = append(pl.fields, fieldPlan{index: path, name: name, kind: fkBool})
		case reflect.Int, reflect.Int8, reflect.Int16, reflect.Int32, reflect.Int64:
			if ft.Implements(stringerType) {
				pl.fields = append(pl.fields, fieldPlan{index: path, name: name, kind: fkSignedEnum})
			} else {
				pl.fields = append(pl.fields, fieldPlan{index: path, name: name, kind: fkSignedInt})
			}
		case reflect.Uint, reflect.Uint8, reflect.Uint16, reflect.Uint32, reflect.Uint64, reflect.Uintptr:
			if ft.Implements(stringerType) {
				pl.fields = append(pl.fields, fieldPlan{index: path, name: name, kind: fkUnsignedEnum})
			} else {
				pl.fields = append(pl.fields, fieldPlan{index: path, name: name, kind: fkUnsignedInt})
			}
		case reflect.String:
			pl.fields = append(pl.fields, fieldPlan{index: path, name: name + ".len", kind: fkStringLen})
		case reflect.Slice, reflect.Array:
			pl.fields = append(pl.fields, fieldPlan{index: path, name: name + ".len", kind: fkLen})
		case reflect.Struct:
			buildStructPlan(ft, name, path, depth+1, maxDepth, pl)
		case reflect.Pointer, reflect.Interface:
			if ft.Kind() == reflect.Pointer && ft.Elem().Kind() == reflect.Struct && shouldSkipType(ft.Elem()) {
				continue
			}
			// Pointers/interfaces may hold dynamic values; mark for dynamic fallback if non-nil.
			pl.hasDynamic = true
		}
	}
}

// Project inspects model via reflection and extracts control-mode attributes
// (bool and enum/fmt.Stringer fields/methods) and numeric ctx features (int
// fields, slice/string lengths, and zero-arg int methods).
func (p Projector) Project(model any) (mode string, ctx map[string]int) {
	ctx = make(map[string]int, 24)
	if model == nil {
		return "nil", ctx
	}

	maxDepth := p.MaxDepth
	if maxDepth <= 0 {
		maxDepth = DefaultMaxDepth
	}

	root := reflect.ValueOf(model)
	for root.Kind() == reflect.Pointer || root.Kind() == reflect.Interface {
		if root.IsNil() {
			return "nil", ctx
		}
		root = root.Elem()
	}

	if root.Kind() != reflect.Struct {
		modeMap := make(map[string]string)
		visited := make(map[uintptr]bool)
		p.walkProject(root, "", 0, maxDepth, visited, modeMap, ctx)
		return formatModeMap(modeMap), ctx
	}

	pl := getTypePlan(root.Type(), maxDepth, !p.DisableZeroArgMethods && root.CanInterface())
	modeMap := make(map[string]string, len(pl.fields)+len(pl.methods))

	for _, fp := range pl.fields {
		fv := fieldByPath(root, fp.index)
		switch fp.kind {
		case fkBool:
			if p.acceptModeField(fp.name) {
				modeMap[fp.name] = strconv.FormatBool(fv.Bool())
			}
		case fkSignedEnum:
			if p.acceptModeField(fp.name) {
				if s, ok := safeStringer(fv); ok {
					modeMap[fp.name] = s
				} else {
					modeMap[fp.name] = strconv.FormatInt(fv.Int(), 10)
				}
			}
		case fkUnsignedEnum:
			if p.acceptModeField(fp.name) {
				if s, ok := safeStringer(fv); ok {
					modeMap[fp.name] = s
				} else {
					modeMap[fp.name] = strconv.FormatUint(fv.Uint(), 10)
				}
			}
		case fkSignedInt:
			ctx[fp.name] = int(fv.Int())
		case fkUnsignedInt:
			ctx[fp.name] = int(fv.Uint())
		case fkLen:
			ctx[fp.name] = fv.Len()
		case fkStringLen:
			ctx[fp.name] = len(fv.String())
		}
	}

	if !p.DisableZeroArgMethods && root.CanInterface() {
		for _, mp := range pl.methods {
			m := root.Type().Method(mp.index)
			switch mp.kind {
			case mkBool:
				if !p.acceptModeField(mp.name) {
					continue
				}
				if res, ok := safeCallMethod(m, root); ok {
					modeMap[mp.name] = strconv.FormatBool(res.Bool())
				}
			case mkEnum:
				if !p.acceptModeField(mp.name) {
					continue
				}
				if res, ok := safeCallMethod(m, root); ok {
					if s, ok := safeStringer(res); ok {
						modeMap[mp.name] = s
					} else {
						modeMap[mp.name] = strconv.FormatInt(res.Int(), 10)
					}
				}
			case mkInt:
				if res, ok := safeCallMethod(m, root); ok {
					ctx[mp.name] = int(res.Int())
				}
			}
		}
	}

	return formatModeMap(modeMap), ctx
}

func fieldByPath(v reflect.Value, path []int) reflect.Value {
	for _, idx := range path {
		v = v.Field(idx)
	}
	return v
}

func formatModeMap(modeMap map[string]string) string {
	if len(modeMap) == 0 {
		return "default"
	}
	keys := make([]string, 0, len(modeMap))
	for k := range modeMap {
		keys = append(keys, k)
	}
	sort.Strings(keys)

	var b strings.Builder
	for i, k := range keys {
		if i > 0 {
			b.WriteByte(',')
		}
		b.WriteString(k)
		b.WriteByte('=')
		b.WriteString(modeMap[k])
	}
	return b.String()
}

func shouldSkipType(t reflect.Type) bool {
	switch t {
	case keyBindingType, styleType, timeType, durationType:
		return true
	}
	switch t.Kind() {
	case reflect.Func, reflect.Chan, reflect.UnsafePointer:
		return true
	}
	return false
}

func (p Projector) acceptModeField(path string) bool {
	if p.FieldFilter == nil {
		return true
	}
	return p.FieldFilter(path)
}

func (p Projector) walkProject(v reflect.Value, prefix string, depth, maxDepth int, visited map[uintptr]bool, modeMap map[string]string, ctx map[string]int) {
	if !v.IsValid() || depth > maxDepth {
		return
	}

	for v.Kind() == reflect.Pointer || v.Kind() == reflect.Interface {
		if v.IsNil() {
			return
		}
		if v.Kind() == reflect.Pointer {
			ptr := v.Pointer()
			if visited[ptr] {
				return
			}
			visited[ptr] = true
		}
		v = v.Elem()
	}

	t := v.Type()
	if shouldSkipType(t) {
		return
	}

	switch v.Kind() {
	case reflect.Bool:
		if prefix != "" && p.acceptModeField(prefix) {
			modeMap[prefix] = strconv.FormatBool(v.Bool())
		}

	case reflect.Int, reflect.Int8, reflect.Int16, reflect.Int32, reflect.Int64:
		if prefix == "" {
			return
		}
		if t.Implements(stringerType) && p.acceptModeField(prefix) {
			if s, ok := safeStringer(v); ok {
				modeMap[prefix] = s
			} else {
				modeMap[prefix] = strconv.FormatInt(v.Int(), 10)
			}
			return
		}
		ctx[prefix] = int(v.Int())

	case reflect.Uint, reflect.Uint8, reflect.Uint16, reflect.Uint32, reflect.Uint64, reflect.Uintptr:
		if prefix == "" {
			return
		}
		if t.Implements(stringerType) && p.acceptModeField(prefix) {
			if s, ok := safeStringer(v); ok {
				modeMap[prefix] = s
			} else {
				modeMap[prefix] = strconv.FormatUint(v.Uint(), 10)
			}
			return
		}
		ctx[prefix] = int(v.Uint())

	case reflect.String:
		if prefix != "" {
			ctx[prefix+".len"] = len(v.String())
		}

	case reflect.Slice, reflect.Array:
		if prefix != "" {
			ctx[prefix+".len"] = v.Len()
		}

	case reflect.Struct:
		for i := range t.NumField() {
			sf := t.Field(i)
			ft := sf.Type
			if shouldSkipType(ft) {
				continue
			}
			name := sf.Name
			if prefix != "" {
				name = prefix + "." + sf.Name
			}
			p.walkProject(v.Field(i), name, depth+1, maxDepth, visited, modeMap, ctx)
		}
	}
}

func safeStringer(v reflect.Value) (s string, ok bool) {
	if !v.CanInterface() {
		return "", false
	}
	str, isStringer := v.Interface().(fmt.Stringer)
	if !isStringer {
		return "", false
	}
	defer func() {
		if recover() != nil {
			s = ""
			ok = false
		}
	}()
	return str.String(), true
}

func isEnumKind(k reflect.Kind) bool {
	return isSignedIntKind(k) || k == reflect.Uint || k == reflect.Uint8 || k == reflect.Uint16 || k == reflect.Uint32 || k == reflect.Uint64
}

func isSignedIntKind(k reflect.Kind) bool {
	return k == reflect.Int || k == reflect.Int8 || k == reflect.Int16 || k == reflect.Int32 || k == reflect.Int64
}

func safeCallMethod(m reflect.Method, recv reflect.Value) (out reflect.Value, ok bool) {
	defer func() {
		if recover() != nil {
			out = reflect.Value{}
			ok = false
		}
	}()
	res := m.Func.Call([]reflect.Value{recv})
	return res[0], true
}

// ExtractKeyAlphabet walks model via reflection and extracts all key strings
// declared in any key.Binding struct fields.
func (p Projector) ExtractKeyAlphabet(model any) []KeySpec {
	if model == nil {
		return nil
	}
	keyDepth := p.KeyDepth
	if keyDepth <= 0 {
		keyDepth = DefaultKeyDepth
	}

	seen := make(map[string]bool)
	visited := make(map[uintptr]bool)
	var out []KeySpec

	p.walkKeys(reflect.ValueOf(model), 0, keyDepth, visited, seen, &out)
	return out
}

func (p Projector) walkKeys(v reflect.Value, depth, maxDepth int, visited map[uintptr]bool, seen map[string]bool, out *[]KeySpec) {
	if !v.IsValid() || depth > maxDepth {
		return
	}

	for v.Kind() == reflect.Pointer || v.Kind() == reflect.Interface {
		if v.IsNil() {
			return
		}
		if v.Kind() == reflect.Pointer {
			ptr := v.Pointer()
			if visited[ptr] {
				return
			}
			visited[ptr] = true
		}
		v = v.Elem()
	}

	t := v.Type()
	if t == keyBindingType {
		for _, k := range readBindingKeys(v) {
			if seen[k] {
				continue
			}
			msg, ok := ParseKeyMsg(k)
			if !ok {
				continue
			}
			seen[k] = true
			*out = append(*out, KeySpec{
				Name: keySpecName(k),
				Msg:  msg,
			})
		}
		return
	}

	switch v.Kind() {
	case reflect.Struct:
		if t == styleType || t == timeType {
			return
		}
		for i := range t.NumField() {
			p.walkKeys(v.Field(i), depth+1, maxDepth, visited, seen, out)
		}
	case reflect.Slice, reflect.Array:
		for i := range v.Len() {
			p.walkKeys(v.Index(i), depth+1, maxDepth, visited, seen, out)
		}
	}
}

func readBindingKeys(v reflect.Value) []string {
	if v.CanInterface() {
		if b, ok := v.Interface().(key.Binding); ok {
			return b.Keys()
		}
	}
	keysField := v.FieldByName("keys")
	if !keysField.IsValid() || keysField.Kind() != reflect.Slice {
		return nil
	}
	out := make([]string, keysField.Len())
	for i := range keysField.Len() {
		out[i] = keysField.Index(i).String()
	}
	return out
}
