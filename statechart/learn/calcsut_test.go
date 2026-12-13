// calcSUT is Gate 1's headless Calculator model (calcmodel_test.go's
// calcModel plus calc.textpb's MathError) with its 12 planted
// mutations, copied unchanged from ~/tmp/fuzztape/20261208-sc-gate3.

package learn_test

import (
	"math/big"
	"strings"
)

// An Ev is a calculator key: Digit(d), Op(k), Equals, Delete, Clear, Negate.
type Ev struct{ Name, Arg string }

func (e Ev) String() string {
	if e.Arg == "" {
		return e.Name
	}
	return e.Name + ":" + e.Arg
}

// calcSUT is calcmodel_test.go's calcModel (20261208-sc) plus the chart's
// MathError, with the 12 suite mutations selectable.
type calcSUT struct {
	mut     map[int]bool
	nums    []string
	ops     []string
	lastOp  string
	lastArg string
	result  bool
	err     bool
}

func newSUT(muts ...int) *calcSUT {
	m := &calcSUT{mut: map[int]bool{}, nums: []string{"0"}}
	for _, k := range muts {
		m.mut[k] = true
	}
	return m
}

func (m *calcSUT) last() *string { return &m.nums[len(m.nums)-1] }

func (m *calcSUT) typing() bool {
	l := *m.last()
	return !m.result && !m.err && l != "" && l != "-"
}

func (m *calcSUT) press(e Ev) {
	switch e.Name {
	case "Clear":
		*m = calcSUT{mut: m.mut, nums: []string{"0"}}
	case "Negate":
		if !m.typing() {
			return
		}
		l := m.last()
		switch {
		case strings.HasPrefix(*l, "-"):
			*l = (*l)[1:]
		case *l == "0":
		default:
			*l = "-" + *l
		}
	case "Op":
		k := e.Arg
		m.result = false
		switch {
		case k == "−" && len(m.ops) == 0 && m.nums[0] == "0":
			m.nums[0] = "-"
		case *m.last() == "-" && len(m.ops) == 0 && k != "−":
			m.nums[0] = "0"
		case *m.last() == "-" && len(m.ops) > 0 && k != "−":
			*m.last() = ""
			m.ops[len(m.ops)-1] = k
		case *m.last() == "-":
		case !m.mut[2] && k == "−" && *m.last() == "" && len(m.ops) > 0 && m.ops[len(m.ops)-1] == "×":
			*m.last() = "-"
		case *m.last() == "" && len(m.ops) > 0:
			m.ops[len(m.ops)-1] = k
		default:
			m.ops = append(m.ops, k)
			m.nums = append(m.nums, "")
		}
	case "Equals":
		switch {
		case *m.last() == "-" && len(m.ops) == 0:
			m.err = true
		case *m.last() == "" || *m.last() == "-":
		case len(m.ops) > 0:
			m.lastOp, m.lastArg = m.ops[len(m.ops)-1], *m.last()
			m.nums, m.ops = []string{m.eval(m.nums, m.ops)}, nil
			m.result = true
		case m.lastOp != "":
			arg := m.lastArg
			if m.mut[6] {
				arg = m.nums[0]
			}
			m.nums[0] = m.eval([]string{m.nums[0], arg}, []string{m.lastOp})
			m.result = true
		}
	case "Delete":
		if m.mut[11] && m.result {
			m.nums, m.ops, m.result = []string{"0"}, nil, false
			return
		}
		m.result = false
		last := m.last()
		switch {
		case *last == "" && len(m.ops) > 0:
			m.ops = m.ops[:len(m.ops)-1]
			m.nums = m.nums[:len(m.nums)-1]
		case m.mut[5] && *last == "-" && len(m.ops) > 0:
			m.ops = m.ops[:len(m.ops)-1]
			m.nums = m.nums[:len(m.nums)-1]
		case len(*last) > 1:
			*last = (*last)[:len(*last)-1]
		case len(m.ops) > 0:
			*last = ""
		default:
			*last = "0"
		}
	case "Digit":
		k := e.Arg
		if m.result && !m.mut[4] {
			m.nums, m.ops = []string{""}, nil
		}
		m.result = false
		last := m.last()
		switch *last {
		case "0":
			*last = ""
		case "-0":
			*last = "-"
		}
		*last += k
	default:
		panic("unknown key " + e.String())
	}
}

func (m *calcSUT) eval(nums, ops []string) string {
	val := func(s string) *big.Int { n, _ := new(big.Int).SetString(s, 10); return n }
	if m.mut[3] {
		cur := val(nums[0])
		for i, op := range ops {
			n := val(nums[i+1])
			switch op {
			case "+":
				cur = new(big.Int).Add(cur, n)
			case "−":
				cur = new(big.Int).Sub(cur, n)
			default:
				cur = new(big.Int).Mul(cur, n)
			}
		}
		return cur.String()
	}
	var terms []*big.Int
	var signs []string
	cur := val(nums[0])
	for i, op := range ops {
		n := val(nums[i+1])
		if op == "×" {
			cur = new(big.Int).Mul(cur, n)
			continue
		}
		terms, signs = append(terms, cur), append(signs, op)
		cur = n
	}
	terms = append(terms, cur)
	sum := terms[0]
	for i, op := range signs {
		if op == "+" {
			sum = new(big.Int).Add(sum, terms[i+1])
		} else {
			sum = new(big.Int).Sub(sum, terms[i+1])
		}
	}
	return sum.String()
}

func (m *calcSUT) display() string {
	if m.err {
		if m.mut[7] {
			return "0"
		}
		return ""
	}
	var b strings.Builder
	for i, n := range m.nums {
		if i > 0 && strings.HasPrefix(n, "-") && n != "-" {
			b.WriteString("− " + group(n[1:]))
		} else {
			b.WriteString(spoken(n))
		}
		if i < len(m.ops) {
			th := 3
			if m.mut[1] {
				th = 4
			}
			if !m.mut[12] && len(strings.TrimPrefix(n, "-")) > th {
				b.WriteString(",")
			}
			b.WriteString(" " + m.ops[i])
			if m.nums[i+1] != "" {
				b.WriteString(" ")
			}
		}
	}
	return b.String()
}

func spoken(n string) string {
	switch {
	case n == "-":
		return "−"
	case strings.HasPrefix(n, "-"):
		return "negative " + group(n[1:])
	}
	return group(n)
}

func group(s string) string {
	for i := len(s) - 3; i > 0; i -= 3 {
		s = s[:i] + "," + s[i:]
	}
	return s
}
