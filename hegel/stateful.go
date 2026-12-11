package hegel

import (
	"fmt"
	"math"
	mathrand "math/rand/v2"
	"reflect"
	"runtime"
	"sort"
	"strings"
	"sync"

	"github.com/tmc/fuzztape"
)

// StateMachineOption configures [RunStateful] and [Machine].
type StateMachineOption func(*statefulConfig)

type statefulConfig struct {
	stepCount      int
	maxConcurrency int
}

// WithConcurrency allows state machine rules to run concurrently in rounds
// using up to [runtime.GOMAXPROCS] workers. Invariants run sequentially at
// join points after all rule workers in a round complete.
func WithConcurrency() StateMachineOption {
	return WithBoundedConcurrency(runtime.GOMAXPROCS(0))
}

// WithBoundedConcurrency is like [WithConcurrency], with n as the maximum
// worker count per round.
func WithBoundedConcurrency(n int) StateMachineOption {
	return func(c *statefulConfig) {
		c.maxConcurrency = n
	}
}

// WithStatefulStepCount sets the maximum number of rules executed per case
// (default 50).
func WithStatefulStepCount(n int) StateMachineOption {
	return func(c *statefulConfig) {
		if n > 0 {
			c.stepCount = n
		}
	}
}

// WithAlwaysCheckInvariants is accepted for source compatibility; this shim
// checks all Invariant* methods after every accepted rule.
func WithAlwaysCheckInvariants(_ ...string) StateMachineOption {
	return func(*statefulConfig) {}
}

type namedRule struct {
	name string
	fn   func(TestCase)
}

var testCaseType = reflect.TypeFor[TestCase]()

func discoverMethods(target any) (rules, invariants []namedRule, err error) {
	rv := reflect.ValueOf(target)
	rt := rv.Type()
	for i := range rt.NumMethod() {
		m := rt.Method(i)
		isRule := strings.HasPrefix(m.Name, "Rule")
		isInv := strings.HasPrefix(m.Name, "Invariant")
		if !isRule && !isInv {
			continue
		}
		mt := m.Type
		if mt.NumIn() != 2 || mt.NumOut() != 0 || mt.In(1) != testCaseType {
			return nil, nil, fmt.Errorf("hegel: method %s must have signature func(hegel.TestCase)", m.Name)
		}
		mv := rv.Method(i)
		entry := namedRule{
			name: m.Name,
			fn: func(tc TestCase) {
				mv.Call([]reflect.Value{reflect.ValueOf(tc)})
			},
		}
		if isRule {
			rules = append(rules, entry)
		} else {
			invariants = append(invariants, entry)
		}
	}
	sort.Slice(rules, func(i, j int) bool { return rules[i].name < rules[j].name })
	sort.Slice(invariants, func(i, j int) bool { return invariants[i].name < invariants[j].name })
	if len(rules) == 0 {
		return nil, nil, fmt.Errorf("hegel: %T has no Rule* methods", target)
	}
	return rules, invariants, nil
}

func invokeRule(tc TestCase, fn func(TestCase)) (accepted bool) {
	accepted = true
	defer func() {
		if r := recover(); r != nil {
			if _, ok := r.(assumeAbort); ok {
				accepted = false
				return
			}
			panic(r)
		}
	}()
	fn(tc)
	return accepted
}

// RunStateful executes machine's Rule* and Invariant* methods for up to
// stepCount steps (default 50) using tc. An unmet [TestCase.Assume] inside a
// rule skips that rule and redraws, matching hegel-go.
//
// When [WithConcurrency] or [WithBoundedConcurrency] is enabled with
// concurrency > 1, rules run concurrently in rounds (each worker receiving its
// own [TestCase]) and invariants run sequentially at join points between rounds.
func RunStateful[M any, P interface{ *M }](tc TestCase, machine P, opts ...StateMachineOption) {
	cfg := statefulConfig{stepCount: 50, maxConcurrency: 1}
	for _, opt := range opts {
		if opt != nil {
			opt(&cfg)
		}
	}
	if cfg.maxConcurrency < 1 {
		panic("hegel: state machine maximum concurrency must be positive")
	}
	rules, invariants, err := discoverMethods(machine)
	if err != nil {
		tc.Errorf("%v", err)
		return
	}
	if cfg.maxConcurrency > 1 {
		runStatefulConcurrent(tc, rules, invariants, cfg)
		return
	}
	ft := tc.ft()
	ht, _ := tc.(*T)
	traceSteps := ht != nil && ht.wantsTrace
	maxRejects := cfg.stepCount*3 + 10
	rejects := 0
	for step := 0; step < cfg.stepCount && rejects < maxRejects; {
		if ft.Done() {
			break
		}
		var r namedRule
		var accepted bool
		ft.Span("step", func() {
			r = rules[ft.IntN(len(rules))]
			ft.Span(r.name, func() {
				accepted = invokeRule(tc, r.fn)
			})
		})
		if !accepted {
			rejects++
			continue
		}
		step++
		if traceSteps {
			tc.Note(fmt.Sprintf("Step %d: %s", step, r.name))
		}
		for _, inv := range invariants {
			inv.fn(tc)
		}
	}
}

type workerFailAbort struct{}

type workerTarget struct {
	value float64
	label string
}

// workerTC is an isolated TestCase for a single concurrent rule worker.
// It owns its own fuzztape.Tape and buffers notes, targets, and failures so
// the parent TestCase is only touched sequentially at the round join point.
type workerTC struct {
	f       *fuzztape.T
	notes   []string
	targets []workerTarget
	failed  bool
	failMsg string
}

func (w *workerTC) ft() *fuzztape.T { return w.f }

func (w *workerTC) Assume(condition bool) {
	if !condition {
		panic(assumeAbort{})
	}
}

func (w *workerTC) Note(message string) {
	w.notes = append(w.notes, message)
}

func (w *workerTC) Event(string)               {}
func (w *workerTC) EventValue(string, float64) {}

func (w *workerTC) Target(value float64, label string) {
	if math.IsNaN(value) || math.IsInf(value, 0) {
		return
	}
	w.targets = append(w.targets, workerTarget{value: value, label: label})
}

func (w *workerTC) Errorf(format string, args ...any) {
	w.failed = true
	w.failMsg = fmt.Sprintf(format, args...)
	panic(workerFailAbort{})
}

func (w *workerTC) Fail() {
	w.failed = true
	w.failMsg = "failed"
	panic(workerFailAbort{})
}

func (w *workerTC) FailNow() {
	w.failed = true
	w.failMsg = "failed"
	panic(workerFailAbort{})
}

func (w *workerTC) Log(args ...any) {
	w.Note(fmt.Sprint(args...))
}

func runStatefulConcurrent(tc TestCase, rules, invariants []namedRule, cfg statefulConfig) {
	ft := tc.ft()
	ht, _ := tc.(*T)
	traceSteps := ht != nil && ht.wantsTrace
	const workerTapeLen = 256

	for round := 0; round < cfg.stepCount; round++ {
		if ft.Done() {
			break
		}
		var stopped bool
		ft.Span("round", func() {
			nWorkers := 1 + ft.IntN(cfg.maxConcurrency)
			if nWorkers == 1 {
				r := rules[ft.IntN(len(rules))]
				if invokeRule(tc, r.fn) {
					if traceSteps {
						tc.Note(fmt.Sprintf("Round %d (1 worker): [%s]", round+1, r.name))
					}
					for _, inv := range invariants {
						inv.fn(tc)
					}
				}
				return
			}

			type workerResult struct {
				wtc      *workerTC
				panicked bool
				panicVal any
				accepted bool
			}

			selected := make([]namedRule, nWorkers)
			ruleNames := make([]string, nWorkers)
			for i := range nWorkers {
				selected[i] = rules[ft.IntN(len(rules))]
				ruleNames[i] = selected[i].name
			}
			// Draw one round seed (not one per worker) so short random tapes in
			// hegel.Test complete full rounds without premature exhaustion.
			roundSeed := ft.Uint64()
			seeds := make([]uint64, nWorkers)
			for i := range nWorkers {
				seeds[i] = roundSeed ^ (uint64(i+1) * 0x9e3779b97f4a7c15)
			}
			if traceSteps {
				tc.Note(fmt.Sprintf("Round %d (%d workers): [%s]", round+1, nWorkers, strings.Join(ruleNames, ", ")))
			}

			results := make([]workerResult, nWorkers)
			var wg sync.WaitGroup
			wg.Add(nWorkers)
			for i := range nWorkers {
				go func(idx int) {
					defer wg.Done()
					rng := mathrand.New(mathrand.NewPCG(seeds[idx], uint64(idx+1)))
					buf := make([]byte, workerTapeLen)
					fillRandomBytes(rng, buf)
					wtc := &workerTC{f: &fuzztape.T{Tape: fuzztape.New(buf)}}
					res := workerResult{wtc: wtc, accepted: true}
					defer func() {
						if r := recover(); r != nil {
							switch r.(type) {
							case assumeAbort:
								res.accepted = false
							case workerFailAbort:
								// Failure already recorded on wtc.
							default:
								res.panicked = true
								res.panicVal = r
							}
						}
						results[idx] = res
					}()
					selected[idx].fn(wtc)
				}(i)
			}
			wg.Wait()

			anyAccepted := false
			for _, res := range results {
				for _, note := range res.wtc.notes {
					tc.Note(note)
				}
				for _, tgt := range res.wtc.targets {
					tc.Target(tgt.value, tgt.label)
				}
				if res.accepted {
					anyAccepted = true
				}
			}
			for _, res := range results {
				if res.panicked {
					panic(res.panicVal)
				}
				if res.wtc.failed {
					tc.Errorf("%s", res.wtc.failMsg)
					stopped = true
					return
				}
			}
			if anyAccepted {
				for _, inv := range invariants {
					inv.fn(tc)
				}
			}
		})
		if stopped {
			return
		}
	}
}

// Machine converts a hegel-go stateful struct (with Rule* and Invariant*
// methods) into a native [fuzztape.Machine] so it can be run with Machine.Run
// or Machine.Fuzz and get per-op spans and choice shrinking.
func Machine[M any, P interface{ *M }](name string, init func() P, opts ...StateMachineOption) fuzztape.Machine[P] {
	cfg := statefulConfig{stepCount: 50}
	for _, opt := range opts {
		if opt != nil {
			opt(&cfg)
		}
	}
	sample := init()
	rules, invariants, err := discoverMethods(sample)
	if err != nil {
		panic(err)
	}
	var ops []fuzztape.Op[P]
	for _, r := range rules {
		methodName := r.name
		ops = append(ops, fuzztape.Op[P]{
			Name: methodName,
			Apply: func(ft *fuzztape.T, s P) {
				ht := &T{f: ft}
				mv := reflect.ValueOf(s).MethodByName(methodName)
				if !invokeRule(ht, func(tc TestCase) {
					mv.Call([]reflect.Value{reflect.ValueOf(tc)})
				}) {
					ft.Rejectf("%s assumed false", methodName)
				}
			},
		})
	}
	var check func(*fuzztape.T, P)
	if len(invariants) > 0 {
		invNames := make([]string, len(invariants))
		for i, inv := range invariants {
			invNames[i] = inv.name
		}
		check = func(ft *fuzztape.T, s P) {
			ht := &T{f: ft}
			rv := reflect.ValueOf(s)
			for _, invName := range invNames {
				rv.MethodByName(invName).Call([]reflect.Value{reflect.ValueOf(TestCase(ht))})
			}
		}
	}
	return fuzztape.Machine[P]{
		Name:   name,
		Init:   func(*fuzztape.T) P { return init() },
		Ops:    ops,
		Check:  check,
		MaxOps: cfg.stepCount,
	}
}
