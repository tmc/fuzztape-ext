package autoproj

import (
	"encoding/json"
	"fmt"
	"sort"
)

type scEvent struct {
	Label string `json:"label"`
}

type scGuard struct {
	Expression string `json:"expression,omitempty"`
	Language   string `json:"language,omitempty"`
}

type scState struct {
	Label     string    `json:"label"`
	Type      string    `json:"type"`
	IsInitial bool      `json:"isInitial,omitempty"`
	Children  []scState `json:"children,omitempty"`
}

type scTransition struct {
	Label    string         `json:"label,omitempty"`
	From     []string       `json:"from"`
	To       []string       `json:"to"`
	Event    string         `json:"event"`
	Guard    *scGuard       `json:"guard,omitempty"`
	Metadata map[string]any `json:"metadata,omitempty"`
}

type scDocument struct {
	Name        string         `json:"name"`
	RootState   scState        `json:"rootState"`
	Transitions []scTransition `json:"transitions"`
	Events      []scEvent      `json:"events,omitempty"`
}

// SCJSON encodes the flat learned Statechart in github.com/tmc/sc/gen/statecharts/v1
// protojson format, including sorted top-level event declarations suitable for
// strict `sc validate`.
func (sc *Statechart) SCJSON() ([]byte, error) {
	if sc == nil || len(sc.Modes) == 0 {
		return nil, fmt.Errorf("autoproj: cannot export empty statechart")
	}

	used := map[string]bool{"root": true}
	labelOf := make(map[string]string, len(sc.Modes))
	for _, m := range sc.Modes {
		base := sc.ShortMode(m)
		if base == "" {
			base = m
		}
		lbl := base
		for suffix := 2; used[lbl]; suffix++ {
			lbl = fmt.Sprintf("%s_%d", base, suffix)
		}
		used[lbl] = true
		labelOf[m] = lbl
	}

	initialIdx := 0
	for i, m := range sc.Modes {
		if m != "Quit" {
			initialIdx = i
			break
		}
	}

	children := make([]scState, len(sc.Modes))
	for i, m := range sc.Modes {
		children[i] = scState{
			Label:     labelOf[m],
			Type:      "STATE_TYPE_BASIC",
			IsInitial: i == initialIdx,
		}
	}

	var transitions []scTransition
	for i, e := range sc.Edges {
		if e.From == e.To && (e.Guard == "" || e.Guard == "true") {
			continue
		}
		tr := scTransition{
			Label: fmt.Sprintf("t_%d_%s", i, e.Key),
			From:  []string{labelOf[e.From]},
			To:    []string{labelOf[e.To]},
			Event: e.Key,
		}
		if e.Guard != "" && e.Guard != "true" {
			tr.Guard = &scGuard{Expression: e.Guard, Language: "go"}
		}
		if e.Token != "" || e.Count > 0 {
			meta := make(map[string]any, 2)
			if e.Token != "" {
				meta["ft1_token"] = e.Token
			}
			if e.Count > 0 {
				meta["count"] = e.Count
			}
			tr.Metadata = meta
		}
		transitions = append(transitions, tr)
	}

	doc := scDocument{
		Name: "autoproj_statechart",
		RootState: scState{
			Label:    "root",
			Type:     "STATE_TYPE_OR",
			Children: children,
		},
		Transitions: transitions,
		Events:      collectSCEvents(transitions),
	}

	b, err := json.MarshalIndent(doc, "", "  ")
	if err != nil {
		return nil, fmt.Errorf("autoproj: marshal scjson: %w", err)
	}
	return append(b, '\n'), nil
}

// SCJSON encodes the factored OrthoChart in github.com/tmc/sc/gen/statecharts/v1
// protojson format, using STATE_TYPE_AND for parallel orthogonal regions inside
// Active and sorted top-level event declarations suitable for strict `sc validate`.
func (oc *OrthoChart) SCJSON() ([]byte, error) {
	if oc == nil || (len(oc.Regions) == 0 && len(oc.Terminals) == 0) {
		return nil, fmt.Errorf("autoproj: cannot export empty orthogonal chart")
	}

	used := map[string]bool{"root": true}
	uniqueLabel := func(base string) string {
		if base == "" {
			base = "state"
		}
		lbl := base
		for suffix := 2; used[lbl]; suffix++ {
			lbl = fmt.Sprintf("%s_%d", base, suffix)
		}
		used[lbl] = true
		return lbl
	}

	var rootChildren []scState
	stateLabel := make(map[string]string)

	activeLabel := "Active"
	if len(oc.Regions) > 0 {
		activeLabel = uniqueLabel("Active")
		if len(oc.Regions) == 1 {
			r := oc.Regions[0]
			rChildren := make([]scState, len(r.States))
			for i, s := range r.States {
				lbl := uniqueLabel(s)
				stateLabel[s] = lbl
				rChildren[i] = scState{
					Label:     lbl,
					Type:      "STATE_TYPE_BASIC",
					IsInitial: s == r.Initial || (r.Initial == "" && i == 0),
				}
			}
			rootChildren = append(rootChildren, scState{
				Label:     activeLabel,
				Type:      "STATE_TYPE_OR",
				IsInitial: true,
				Children:  rChildren,
			})
		} else {
			regionNodes := make([]scState, len(oc.Regions))
			for ri, r := range oc.Regions {
				rLabel := uniqueLabel(r.Name)
				rChildren := make([]scState, len(r.States))
				for si, s := range r.States {
					lbl := uniqueLabel(s)
					stateLabel[s] = lbl
					rChildren[si] = scState{
						Label:     lbl,
						Type:      "STATE_TYPE_BASIC",
						IsInitial: s == r.Initial || (r.Initial == "" && si == 0),
					}
				}
				regionNodes[ri] = scState{
					Label:    rLabel,
					Type:     "STATE_TYPE_OR",
					Children: rChildren,
				}
			}
			rootChildren = append(rootChildren, scState{
				Label:     activeLabel,
				Type:      "STATE_TYPE_AND",
				IsInitial: true,
				Children:  regionNodes,
			})
		}
	}

	termLabel := make(map[string]string, len(oc.Terminals))
	for i, term := range oc.Terminals {
		lbl := uniqueLabel(term)
		termLabel[term] = lbl
		rootChildren = append(rootChildren, scState{
			Label:     lbl,
			Type:      "STATE_TYPE_BASIC",
			IsInitial: len(oc.Regions) == 0 && i == 0,
		})
	}

	combineGuard := func(guard string, cg CrossGuard) string {
		hasG := guard != "" && guard != "true"
		hasCG := cg.Expr != "" && cg.Expr != "true"
		switch {
		case hasCG && hasG:
			return cg.Expr + " && " + guard
		case hasCG:
			return cg.Expr
		case hasG:
			return guard
		default:
			return ""
		}
	}

	var transitions []scTransition
	for _, r := range oc.Regions {
		for i, tr := range r.Transitions {
			g := combineGuard(tr.Guard, tr.CrossGuard)
			if tr.From == tr.To && g == "" {
				continue
			}
			st := scTransition{
				Label: fmt.Sprintf("%s_%d_%s", r.Name, i, tr.Key),
				From:  []string{stateLabel[tr.From]},
				To:    []string{stateLabel[tr.To]},
				Event: tr.Key,
			}
			if g != "" {
				st.Guard = &scGuard{Expression: g, Language: "go"}
			}
			if tr.Token != "" || tr.Count > 0 {
				meta := make(map[string]any, 2)
				if tr.Token != "" {
					meta["ft1_token"] = tr.Token
				}
				if tr.Count > 0 {
					meta["count"] = tr.Count
				}
				st.Metadata = meta
			}
			transitions = append(transitions, st)
		}
	}

	for i, tr := range oc.SuperTransitions {
		g := combineGuard(tr.Guard, tr.CrossGuard)
		from := activeLabel
		if tr.From != "Active" {
			if lbl, ok := stateLabel[tr.From]; ok {
				from = lbl
			}
		}
		to := tr.To
		if lbl, ok := termLabel[tr.To]; ok {
			to = lbl
		}
		st := scTransition{
			Label: fmt.Sprintf("super_%d_%s", i, tr.Key),
			From:  []string{from},
			To:    []string{to},
			Event: tr.Key,
		}
		if g != "" {
			st.Guard = &scGuard{Expression: g, Language: "go"}
		}
		if tr.Token != "" || tr.Count > 0 {
			meta := make(map[string]any, 2)
			if tr.Token != "" {
				meta["ft1_token"] = tr.Token
			}
			if tr.Count > 0 {
				meta["count"] = tr.Count
			}
			st.Metadata = meta
		}
		transitions = append(transitions, st)
	}

	name := oc.Name
	if name == "" {
		name = "autoproj_ortho"
	}

	doc := scDocument{
		Name: name,
		RootState: scState{
			Label:    "root",
			Type:     "STATE_TYPE_OR",
			Children: rootChildren,
		},
		Transitions: transitions,
		Events:      collectSCEvents(transitions),
	}

	b, err := json.MarshalIndent(doc, "", "  ")
	if err != nil {
		return nil, fmt.Errorf("autoproj: marshal ortho scjson: %w", err)
	}
	return append(b, '\n'), nil
}

func collectSCEvents(trs []scTransition) []scEvent {
	seen := make(map[string]struct{}, len(trs))
	var names []string
	for _, tr := range trs {
		if tr.Event == "" {
			continue
		}
		if _, ok := seen[tr.Event]; !ok {
			seen[tr.Event] = struct{}{}
			names = append(names, tr.Event)
		}
	}
	sort.Strings(names)
	out := make([]scEvent, len(names))
	for i, n := range names {
		out[i] = scEvent{Label: n}
	}
	return out
}
