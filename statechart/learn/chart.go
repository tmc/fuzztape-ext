package learn

import (
	"fmt"
	"maps"
	"slices"
	"strconv"
	"strings"

	"github.com/tmc/fuzztape-ext/statechart"
)

// Out is the name of the observation, and of the context variable, that
// holds the last output in a chart from [Mealy.Chart].
const Out = "out"

// Chart returns h as an sc statechart in protobuf text format. Each
// state is a basic state S<i>; each transition's action sets the
// context variable out to its output, and the chart's one observation,
// out, reads it. The inputs that share an event name and lead from one
// state to the same target with the same output become one transition,
// guarded by the argument values they cover. The largest such group is
// the unguarded fallback, last in document order.
func (h *Mealy) Chart(name string) string {
	return h.chart(name, nil)
}

// chart is Chart with the states named by names, if non-nil.
func (h *Mealy) chart(name string, names []string) string {
	stateName := func(i int) string {
		if names != nil {
			return names[i]
		}
		return fmt.Sprintf("S%d", i)
	}
	var b strings.Builder
	fmt.Fprintf(&b, "# Learned by statechart/learn: Mealy L* with fuzztape Machine.Run as the\n")
	fmt.Fprintf(&b, "# equivalence oracle. A suggestion for review, not an accepted model.\n")
	fmt.Fprintf(&b, "name: %s\n\n", strconv.Quote(name))
	fmt.Fprintf(&b, "declarations { name: %q type: VARIABLE_TYPE_STRING }\n", Out)
	fmt.Fprintf(&b, "variables { fields { key: %q value { string_value: \"\" } } }\n", Out)
	fmt.Fprintf(&b, "observations { name: %q expression { source: \"context.%s\" } }\n\n", Out, Out)

	evNames, params := eventDecls(h.Inputs)
	for _, n := range evNames {
		ps := params[n]
		if len(ps) == 0 {
			fmt.Fprintf(&b, "events { label: %s }\n", strconv.Quote(n))
			continue
		}
		fmt.Fprintf(&b, "events {\n  label: %s\n  parameters {\n", strconv.Quote(n))
		for _, k := range slices.Sorted(maps.Keys(ps)) {
			fmt.Fprintf(&b, "    fields { key: %s value { list_value {", strconv.Quote(k))
			for _, v := range ps[k] {
				fmt.Fprintf(&b, " values { string_value: %s }", strconv.Quote(v))
			}
			b.WriteString(" } } }\n")
		}
		b.WriteString("  }\n}\n")
	}
	b.WriteString("\nroot_state {\n  label: \"__root__\"\n  type: STATE_TYPE_OR\n")
	for i := range h.Trans {
		init := ""
		if i == 0 {
			init = " is_initial: true"
		}
		fmt.Fprintf(&b, "  children { label: %s type: STATE_TYPE_BASIC%s }\n", strconv.Quote(stateName(i)), init)
	}
	b.WriteString("}\n\n")
	for i := range h.Trans {
		for _, g := range h.groups(i) {
			from, to := stateName(i), stateName(g.tr.Target)
			label := fmt.Sprintf("%s-%s-%d", from, g.event, g.n)
			fmt.Fprintf(&b, "transitions { label: %s from: %s to: %s event: %s\n",
				strconv.Quote(label), strconv.Quote(from), strconv.Quote(to), strconv.Quote(g.event))
			if g.guard != "" {
				fmt.Fprintf(&b, "  guard { condition { source: %s } }\n", strconv.Quote(g.guard))
			}
			fmt.Fprintf(&b, "  actions { body { source: %s } } }\n", strconv.Quote("{'"+Out+"': "+celString(g.tr.Output)+"}"))
		}
	}
	return b.String()
}

// eventDecls returns the event names of in, in order of first use, and
// for each the values of each parameter, in order of first use.
func eventDecls(in []statechart.Event) ([]string, map[string]map[string][]string) {
	var names []string
	params := map[string]map[string][]string{}
	for _, e := range in {
		ps, ok := params[e.Name]
		if !ok {
			ps = map[string][]string{}
			params[e.Name] = ps
			names = append(names, e.Name)
		}
		for k, v := range e.Args {
			if !slices.Contains(ps[k], v) {
				ps[k] = append(ps[k], v)
			}
		}
	}
	return names, params
}

// A group is the inputs of one event name that share a transition.
type group struct {
	event  string
	n      int // index among the state's groups for event
	tr     Transition
	inputs []int
	guard  string
}

// groups returns state s's transitions grouped by event name and by
// (target, output), each with its guard; per event name the largest
// group comes last, unguarded.
func (h *Mealy) groups(s int) []group {
	names, _ := eventDecls(h.Inputs)
	var out []group
	for _, name := range names {
		var gs []group
		for a, e := range h.Inputs {
			if e.Name != name {
				continue
			}
			tr := h.Trans[s][a]
			j := slices.IndexFunc(gs, func(g group) bool { return g.tr == tr })
			if j < 0 {
				gs = append(gs, group{event: name, tr: tr})
				j = len(gs) - 1
			}
			gs[j].inputs = append(gs[j].inputs, a)
		}
		// Stable: largest last, ties by first input.
		slices.SortStableFunc(gs, func(x, y group) int { return len(x.inputs) - len(y.inputs) })
		for i := range gs {
			gs[i].n = i
			if i < len(gs)-1 {
				gs[i].guard = h.guard(gs[i].inputs)
			}
		}
		out = append(out, gs...)
	}
	return out
}

// guard returns a CEL condition true of exactly the argument maps of
// inputs among the inputs with their event name: a conjunction of
// per-parameter memberships if the inputs are a product of values, and
// otherwise a disjunction of conjunctions.
func (h *Mealy) guard(inputs []int) string {
	args := make([]map[string]string, len(inputs))
	for i, a := range inputs {
		args[i] = h.Inputs[a].Args
	}
	keys := slices.Sorted(maps.Keys(args[0]))
	vals := map[string][]string{}
	for _, m := range args {
		for _, k := range keys {
			if !slices.Contains(vals[k], m[k]) {
				vals[k] = append(vals[k], m[k])
			}
		}
	}
	size := 1
	for _, k := range keys {
		size *= len(vals[k])
	}
	if size == len(args) {
		var cs []string
		for _, k := range keys {
			cs = append(cs, member(k, vals[k]))
		}
		return strings.Join(cs, " && ")
	}
	var ds []string
	for _, m := range args {
		var cs []string
		for _, k := range keys {
			cs = append(cs, member(k, []string{m[k]}))
		}
		ds = append(ds, "("+strings.Join(cs, " && ")+")")
	}
	return strings.Join(ds, " || ")
}

func member(k string, vs []string) string {
	if len(vs) == 1 {
		return "event.data." + k + " == " + celString(vs[0])
	}
	q := make([]string, len(vs))
	for i, v := range vs {
		q[i] = celString(v)
	}
	return "event.data." + k + " in [" + strings.Join(q, ", ") + "]"
}

// celString returns s as a CEL single-quoted string literal.
func celString(s string) string {
	r := strings.NewReplacer(`\`, `\\`, `'`, `\'`, "\n", `\n`)
	return "'" + r.Replace(s) + "'"
}
