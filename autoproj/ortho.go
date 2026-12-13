package autoproj

import (
	"fmt"
	"sort"
	"strings"
	"unicode"
)

// CrossGuard tests a cross-region condition over a mode string.
type CrossGuard struct {
	Expr string
	Eval func(mode string) bool
}

// RegionTransition is a factored transition inside a region or between superstates.
type RegionTransition struct {
	From       string
	Key        string
	To         string
	Guard      string
	Pred       func(map[string]int) bool
	CrossGuard CrossGuard
	Count      int
	Token      string
}

// Region represents one orthogonal parallel region inside the Active composite state.
type Region struct {
	Name        string
	Attributes  []string
	Initial     string
	States      []string
	Transitions []RegionTransition
}

// CompressionStats records the flat-to-factored state and transition reduction.
type CompressionStats struct {
	FlatModes                int
	FactoredLeafStates       int
	FlatTotalEdges           int
	FlatNonSelfLoopEdges     int
	FactoredNonSelfLoopEdges int
}

// StateRatio returns FlatModes / FactoredLeafStates.
func (s CompressionStats) StateRatio() float64 {
	if s.FactoredLeafStates == 0 {
		return 0
	}
	return float64(s.FlatModes) / float64(s.FactoredLeafStates)
}

// EdgeRatio returns FlatNonSelfLoopEdges / FactoredNonSelfLoopEdges.
func (s CompressionStats) EdgeRatio() float64 {
	if s.FactoredNonSelfLoopEdges == 0 {
		return 0
	}
	return float64(s.FlatNonSelfLoopEdges) / float64(s.FactoredNonSelfLoopEdges)
}

// OrthoChart is a factored hierarchical statechart with parallel orthogonal
// regions inside Active and optional terminal superstates (such as Quit).
type OrthoChart struct {
	Name             string
	Initial          string
	Superstates      []string
	Terminals        []string
	Regions          []Region
	SuperTransitions []RegionTransition
	Stats            CompressionStats
}

func trueCrossGuard() CrossGuard {
	return CrossGuard{
		Expr: "true",
		Eval: func(string) bool { return true },
	}
}

func parseModeAttrs(mode string) (map[string]string, bool) {
	if !strings.Contains(mode, "=") {
		return nil, false
	}
	attrs := make(map[string]string)
	for _, part := range strings.Split(mode, ",") {
		k, v, ok := strings.Cut(part, "=")
		if !ok {
			continue
		}
		attrs[k] = v
	}
	if len(attrs) == 0 {
		return nil, false
	}
	return attrs, true
}

// FactorRegions decomposes a flat learned Statechart into an OrthoChart by
// grouping simultaneously changing mode attributes into coupled regions,
// factoring independent attributes into parallel regions inside Active, and
// synthesizing cross-region guards (!in(...) / in(...)).
func FactorRegions(sc *Statechart) *OrthoChart {
	oc := &OrthoChart{
		Name:    "statechart",
		Initial: "Active",
	}
	if sc == nil || len(sc.Modes) == 0 {
		return oc
	}

	var activeModes []string
	var terminals []string
	parsed := make(map[string]map[string]string, len(sc.Modes))
	isTerminal := make(map[string]bool)

	for _, m := range sc.Modes {
		if attrs, ok := parseModeAttrs(m); ok {
			activeModes = append(activeModes, m)
			parsed[m] = attrs
		} else {
			terminals = append(terminals, m)
			isTerminal[m] = true
		}
	}
	sort.Strings(activeModes)
	sort.Strings(terminals)
	oc.Terminals = terminals
	if len(activeModes) > 0 {
		oc.Superstates = append(oc.Superstates, "Active")
	}
	oc.Superstates = append(oc.Superstates, terminals...)

	var flatNonSelf int
	for _, e := range sc.Edges {
		if e.From != e.To {
			flatNonSelf++
		}
	}

	// If there are no structured active modes, wrap flat modes as a single region.
	if len(activeModes) == 0 {
		oc.Initial = sc.Modes[0]
		oc.Stats = CompressionStats{
			FlatModes:            len(sc.Modes),
			FactoredLeafStates:   len(sc.Modes),
			FlatTotalEdges:       len(sc.Edges),
			FlatNonSelfLoopEdges: flatNonSelf,
		}
		return oc
	}

	// 1. Identify varying attributes across active modes.
	attrVals := make(map[string]map[string]bool)
	for _, m := range activeModes {
		for k, v := range parsed[m] {
			if attrVals[k] == nil {
				attrVals[k] = make(map[string]bool)
			}
			attrVals[k][v] = true
		}
	}
	var varying []string
	for k, vals := range attrVals {
		if len(vals) > 1 {
			varying = append(varying, k)
		}
	}
	sort.Strings(varying)

	if len(varying) == 0 {
		// All active modes share identical attributes; single state.
		stateLabel := sc.ShortMode(activeModes[0])
		reg := Region{
			Name:    "State",
			Initial: stateLabel,
			States:  []string{stateLabel},
		}
		oc.Regions = []Region{reg}
		oc.SuperTransitions = factorSuperTransitions(sc, isTerminal, oc.Regions, func(string, int) string { return stateLabel })
		oc.Stats = buildCompressionStats(sc, oc, flatNonSelf)
		return oc
	}

	// 2. Partition varying attributes into coupled components via union-find:
	// two attributes belong to the same region if any transition changes both.
	parent := make([]int, len(varying))
	idxOf := make(map[string]int, len(varying))
	for i, a := range varying {
		parent[i] = i
		idxOf[a] = i
	}
	var find func(int) int
	find = func(x int) int {
		for parent[x] != x {
			parent[x] = parent[parent[x]]
			x = parent[x]
		}
		return x
	}
	union := func(a, b int) {
		ra, rb := find(a), find(b)
		if ra != rb {
			if ra < rb {
				parent[rb] = ra
			} else {
				parent[ra] = rb
			}
		}
	}

	for _, e := range sc.Edges {
		if isTerminal[e.From] || isTerminal[e.To] || e.From == e.To {
			continue
		}
		af, at := parsed[e.From], parsed[e.To]
		first := -1
		for _, a := range varying {
			if af[a] != at[a] {
				idx := idxOf[a]
				if first == -1 {
					first = idx
				} else {
					union(first, idx)
				}
			}
		}
	}

	compMap := make(map[int][]string)
	for i, a := range varying {
		r := find(i)
		compMap[r] = append(compMap[r], a)
	}
	var comps [][]string
	for _, attrs := range compMap {
		sort.Strings(attrs)
		comps = append(comps, attrs)
	}

	// 3. Name each region and build compact, lossless state labels per component.
	type regionInfo struct {
		name      string
		attrs     []string
		labelAttr []string
		states    []string
		modeState map[string]string // full mode -> region state label
	}
	infos := make([]regionInfo, 0, len(comps))
	usedRegionNames := make(map[string]int)
	for _, attrs := range comps {
		baseName := pickRegionName(attrs, attrVals)
		usedRegionNames[baseName]++
		rname := baseName
		if usedRegionNames[baseName] > 1 {
			rname = fmt.Sprintf("%s_%d", baseName, usedRegionNames[baseName])
		}
		labelAttrs := minimalDistinguishingAttrs(attrs, activeModes, parsed, baseName)
		stateSet := make(map[string]bool)
		modeState := make(map[string]string, len(activeModes))
		for _, m := range activeModes {
			lbl := formatRegionState(labelAttrs, parsed[m])
			stateSet[lbl] = true
			modeState[m] = lbl
		}
		states := make([]string, 0, len(stateSet))
		for s := range stateSet {
			states = append(states, s)
		}
		sort.Strings(states)
		infos = append(infos, regionInfo{
			name:      rname,
			attrs:     attrs,
			labelAttr: labelAttrs,
			states:    states,
			modeState: modeState,
		})
	}
	sort.Slice(infos, func(i, j int) bool {
		return infos[i].name < infos[j].name
	})

	oc.Regions = make([]Region, len(infos))
	for i, info := range infos {
		oc.Regions[i] = Region{
			Name:       info.name,
			Attributes: info.attrs,
			Initial:    info.states[0],
			States:     info.states,
		}
	}

	stateOf := func(mode string, ri int) string {
		return infos[ri].modeState[mode]
	}

	// 4. Factor transitions for each region and synthesize cross-region guards.
	type trKey struct {
		from  string
		key   string
		to    string
		guard string
	}
	type trBucket struct {
		pred         func(map[string]int) bool
		count        int
		token        string
		otherAllowed []map[string]bool // indexed by region index
	}

	for ri := range oc.Regions {
		// Identify (fromState, key) pairs that have at least one state-changing
		// transition in region ri.
		changingKeys := make(map[string]bool)
		for _, e := range sc.Edges {
			if isTerminal[e.From] || isTerminal[e.To] {
				continue
			}
			sf, st := stateOf(e.From, ri), stateOf(e.To, ri)
			if sf != st {
				changingKeys[sf+"|"+e.Key] = true
			}
		}

		buckets := make(map[trKey]*trBucket)
		for _, e := range sc.Edges {
			if isTerminal[e.From] || isTerminal[e.To] {
				continue
			}
			sf, st := stateOf(e.From, ri), stateOf(e.To, ri)
			if sf == st && (e.Guard == "true" || !changingKeys[sf+"|"+e.Key]) {
				continue
			}
			tk := trKey{from: sf, key: e.Key, to: st, guard: e.Guard}
			b, ok := buckets[tk]
			if !ok {
				allowed := make([]map[string]bool, len(oc.Regions))
				for oj := range oc.Regions {
					allowed[oj] = make(map[string]bool)
				}
				b = &trBucket{pred: e.Pred, otherAllowed: allowed}
				buckets[tk] = b
			}
			b.count += e.Count
			if e.Token != "" && (b.token == "" || len(e.Token) < len(b.token)) {
				b.token = e.Token
			}
			for oj := range oc.Regions {
				if oj == ri {
					continue
				}
				b.otherAllowed[oj][stateOf(e.From, oj)] = true
			}
		}

		trs := make([]RegionTransition, 0, len(buckets))
		for tk, b := range buckets {
			cg := synthesizeCrossGuard(oc.Regions, ri, b.otherAllowed, func(m string, j int) string {
				if s, ok := infos[j].modeState[m]; ok {
					return s
				}
				attrs, ok := parseModeAttrs(m)
				if !ok {
					return ""
				}
				return formatRegionState(infos[j].labelAttr, attrs)
			})
			trs = append(trs, RegionTransition{
				From:       tk.from,
				Key:        tk.key,
				To:         tk.to,
				Guard:      tk.guard,
				Pred:       b.pred,
				CrossGuard: cg,
				Count:      b.count,
				Token:      b.token,
			})
		}
		sortRegionTransitions(trs)
		oc.Regions[ri].Transitions = trs
	}

	// 5. Factor Active -> Terminal superstate transitions.
	oc.SuperTransitions = factorSuperTransitions(sc, isTerminal, oc.Regions, func(m string, j int) string {
		if s, ok := infos[j].modeState[m]; ok {
			return s
		}
		attrs, ok := parseModeAttrs(m)
		if !ok {
			return ""
		}
		return formatRegionState(infos[j].labelAttr, attrs)
	})

	oc.Stats = buildCompressionStats(sc, oc, flatNonSelf)
	return oc
}

func factorSuperTransitions(
	sc *Statechart,
	isTerminal map[string]bool,
	regions []Region,
	stateOf func(mode string, ri int) string,
) []RegionTransition {
	type stKey struct {
		to    string
		key   string
		guard string
	}
	type stBucket struct {
		pred    func(map[string]int) bool
		count   int
		token   string
		allowed []map[string]bool
	}
	buckets := make(map[stKey]*stBucket)
	for _, e := range sc.Edges {
		if isTerminal[e.From] || !isTerminal[e.To] {
			continue
		}
		sk := stKey{to: e.To, key: e.Key, guard: e.Guard}
		b, ok := buckets[sk]
		if !ok {
			allowed := make([]map[string]bool, len(regions))
			for ri := range regions {
				allowed[ri] = make(map[string]bool)
			}
			b = &stBucket{pred: e.Pred, allowed: allowed}
			buckets[sk] = b
		}
		b.count += e.Count
		if e.Token != "" && (b.token == "" || len(e.Token) < len(b.token)) {
			b.token = e.Token
		}
		for ri := range regions {
			b.allowed[ri][stateOf(e.From, ri)] = true
		}
	}

	out := make([]RegionTransition, 0, len(buckets))
	for sk, b := range buckets {
		cg := synthesizeCrossGuard(regions, -1, b.allowed, stateOf)
		out = append(out, RegionTransition{
			From:       "Active",
			Key:        sk.key,
			To:         sk.to,
			Guard:      sk.guard,
			Pred:       b.pred,
			CrossGuard: cg,
			Count:      b.count,
			Token:      b.token,
		})
	}
	sortRegionTransitions(out)
	return out
}

func synthesizeCrossGuard(
	regions []Region,
	skipRegion int,
	allowedByRegion []map[string]bool,
	stateOf func(mode string, ri int) string,
) CrossGuard {
	var exprs []string
	var checks []func(string) bool

	for ri, r := range regions {
		if ri == skipRegion || len(r.States) <= 1 {
			continue
		}
		allowed := allowedByRegion[ri]
		if len(allowed) == 0 || len(allowed) == len(r.States) {
			continue
		}
		var enabled, disabled []string
		for _, s := range r.States {
			if allowed[s] {
				enabled = append(enabled, s)
			} else {
				disabled = append(disabled, s)
			}
		}
		sort.Strings(enabled)
		sort.Strings(disabled)

		var part string
		switch {
		case len(enabled) == 1:
			part = fmt.Sprintf("in(%s)", enabled[0])
		case len(disabled) == 1:
			part = fmt.Sprintf("!in(%s)", disabled[0])
		default:
			orParts := make([]string, len(enabled))
			for i, s := range enabled {
				orParts[i] = fmt.Sprintf("in(%s)", s)
			}
			part = "(" + strings.Join(orParts, " || ") + ")"
		}
		exprs = append(exprs, part)

		idx := ri
		cp := make(map[string]bool, len(allowed))
		for k, v := range allowed {
			cp[k] = v
		}
		checks = append(checks, func(mode string) bool {
			return cp[stateOf(mode, idx)]
		})
	}

	if len(exprs) == 0 {
		return trueCrossGuard()
	}
	return CrossGuard{
		Expr: strings.Join(exprs, " && "),
		Eval: func(mode string) bool {
			for _, fn := range checks {
				if !fn(mode) {
					return false
				}
			}
			return true
		},
	}
}

func pickRegionName(attrs []string, attrVals map[string]map[string]bool) string {
	if len(attrs) == 1 {
		return attrs[0]
	}
	isBoolVals := func(k string) bool {
		for v := range attrVals[k] {
			if v != "true" && v != "false" {
				return false
			}
		}
		return true
	}
	isExported := func(k string) bool {
		if k == "" {
			return false
		}
		return unicode.IsUpper(rune(k[0]))
	}
	// Prefer shortest exported non-bool (enum) attribute (e.g. FilterState).
	best := ""
	for _, a := range attrs {
		if isExported(a) && !isBoolVals(a) {
			if best == "" || len(a) < len(best) {
				best = a
			}
		}
	}
	if best != "" {
		return best
	}
	// Next prefer shortest exported attribute.
	for _, a := range attrs {
		if isExported(a) {
			if best == "" || len(a) < len(best) {
				best = a
			}
		}
	}
	if best != "" {
		return best
	}
	return attrs[0]
}

// minimalDistinguishingAttrs selects a minimal deterministic subset of attrs
// (starting with preferred if present) that uniquely distinguishes all distinct
// attribute tuples seen in activeModes.
func minimalDistinguishingAttrs(attrs []string, activeModes []string, parsed map[string]map[string]string, preferred string) []string {
	if len(attrs) <= 1 {
		return append([]string(nil), attrs...)
	}
	fullSig := func(m string) string {
		var b strings.Builder
		for i, a := range attrs {
			if i > 0 {
				b.WriteByte(',')
			}
			b.WriteString(a)
			b.WriteByte('=')
			b.WriteString(parsed[m][a])
		}
		return b.String()
	}

	// Collect unique full signatures.
	var reps []string
	seen := make(map[string]bool)
	for _, m := range activeModes {
		sig := fullSig(m)
		if !seen[sig] {
			seen[sig] = true
			reps = append(reps, m)
		}
	}

	// Order candidates: preferred first, then exported shortest, then rest.
	ordered := make([]string, 0, len(attrs))
	if preferred != "" {
		for _, a := range attrs {
			if a == preferred {
				ordered = append(ordered, a)
				break
			}
		}
	}
	rest := make([]string, 0, len(attrs))
	for _, a := range attrs {
		if a != preferred {
			rest = append(rest, a)
		}
	}
	sort.Slice(rest, func(i, j int) bool {
		ei := unicode.IsUpper(rune(rest[i][0]))
		ej := unicode.IsUpper(rune(rest[j][0]))
		if ei != ej {
			return ei
		}
		if len(rest[i]) != len(rest[j]) {
			return len(rest[i]) < len(rest[j])
		}
		return rest[i] < rest[j]
	})
	ordered = append(ordered, rest...)

	var chosen []string
	distinct := func(cols []string) int {
		s := make(map[string]bool, len(reps))
		for _, m := range reps {
			s[formatRegionState(cols, parsed[m])] = true
		}
		return len(s)
	}

	prev := 0
	for _, a := range ordered {
		cand := append(append([]string(nil), chosen...), a)
		n := distinct(cand)
		if n > prev {
			chosen = cand
			prev = n
			if n == len(reps) {
				break
			}
		}
	}
	if len(chosen) == 0 {
		return append([]string(nil), attrs...)
	}
	return chosen
}

func formatRegionState(attrs []string, vals map[string]string) string {
	var b strings.Builder
	for i, a := range attrs {
		if i > 0 {
			b.WriteByte(',')
		}
		b.WriteString(a)
		b.WriteByte('=')
		b.WriteString(vals[a])
	}
	return b.String()
}

func buildCompressionStats(sc *Statechart, oc *OrthoChart, flatNonSelf int) CompressionStats {
	leafStates := len(oc.Terminals)
	factoredNonSelf := len(oc.SuperTransitions)
	for _, r := range oc.Regions {
		leafStates += len(r.States)
		for _, tr := range r.Transitions {
			if tr.From != tr.To {
				factoredNonSelf++
			}
		}
	}
	return CompressionStats{
		FlatModes:                len(sc.Modes),
		FactoredLeafStates:       leafStates,
		FlatTotalEdges:           len(sc.Edges),
		FlatNonSelfLoopEdges:     flatNonSelf,
		FactoredNonSelfLoopEdges: factoredNonSelf,
	}
}

func sortRegionTransitions(trs []RegionTransition) {
	sort.Slice(trs, func(i, j int) bool {
		if trs[i].From != trs[j].From {
			return trs[i].From < trs[j].From
		}
		if trs[i].Key != trs[j].Key {
			return trs[i].Key < trs[j].Key
		}
		if trs[i].To != trs[j].To {
			return trs[i].To < trs[j].To
		}
		return trs[i].Guard < trs[j].Guard
	})
}

func formatRegionTransitionLabel(tr RegionTransition) string {
	var guards []string
	if tr.CrossGuard.Expr != "" && tr.CrossGuard.Expr != "true" {
		guards = append(guards, tr.CrossGuard.Expr)
	}
	if tr.Guard != "" && tr.Guard != "true" {
		guards = append(guards, tr.Guard)
	}
	if len(guards) == 0 {
		return tr.Key
	}
	return fmt.Sprintf("%s [%s]", tr.Key, strings.Join(guards, " && "))
}

// String returns a concise human-readable summary of the factored OrthoChart.
func (oc *OrthoChart) String() string {
	if oc == nil {
		return "<nil OrthoChart>"
	}
	var b strings.Builder
	fmt.Fprintf(&b, "OrthoChart(%d regions, %d terminals, modes %d->%d, edges %d->%d)\n",
		len(oc.Regions), len(oc.Terminals),
		oc.Stats.FlatModes, oc.Stats.FactoredLeafStates,
		oc.Stats.FlatNonSelfLoopEdges, oc.Stats.FactoredNonSelfLoopEdges)
	for _, r := range oc.Regions {
		fmt.Fprintf(&b, "  region %s (%d states, %d transitions): %s\n",
			r.Name, len(r.States), len(r.Transitions), strings.Join(r.States, " | "))
	}
	for _, tr := range oc.SuperTransitions {
		fmt.Fprintf(&b, "  super %s --> %s : %s\n", tr.From, tr.To, formatRegionTransitionLabel(tr))
	}
	return strings.TrimRight(b.String(), "\n")
}

// Mermaid renders the factored orthogonal statechart as a Mermaid stateDiagram-v2
// using "--" separators for parallel regions inside Active.
func (oc *OrthoChart) Mermaid() string {
	if oc == nil {
		return "stateDiagram-v2\n"
	}
	var b strings.Builder
	b.WriteString("stateDiagram-v2\n")
	if oc.Initial != "" {
		fmt.Fprintf(&b, "    [*] --> %s\n", oc.Initial)
	}
	if len(oc.Regions) > 0 {
		ids := make(map[string]string)
		nextID := 0
		idFor := func(label string) string {
			if id, ok := ids[label]; ok {
				return id
			}
			id := fmt.Sprintf("S%d", nextID)
			nextID++
			ids[label] = id
			return id
		}

		b.WriteString("    state Active {\n")
		for i, r := range oc.Regions {
			if i > 0 {
				b.WriteString("        --\n")
			}
			for _, s := range r.States {
				fmt.Fprintf(&b, "        state %q as %s\n", s, idFor(s))
			}
			if r.Initial != "" {
				fmt.Fprintf(&b, "        [*] --> %s\n", idFor(r.Initial))
			}
			for _, tr := range r.Transitions {
				if tr.From == tr.To && (tr.Guard == "" || tr.Guard == "true") && (tr.CrossGuard.Expr == "" || tr.CrossGuard.Expr == "true") {
					continue
				}
				fmt.Fprintf(&b, "        %s --> %s : %s\n", idFor(tr.From), idFor(tr.To), formatRegionTransitionLabel(tr))
			}
		}
		b.WriteString("    }\n")
	}
	for _, tr := range oc.SuperTransitions {
		fmt.Fprintf(&b, "    %s --> %s : %s\n", tr.From, tr.To, formatRegionTransitionLabel(tr))
	}
	return b.String()
}
