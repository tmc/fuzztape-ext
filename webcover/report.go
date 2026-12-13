package webcover

import (
	"fmt"
	"hash/fnv"
	"slices"
	"strings"
	"time"

	"github.com/tmc/fuzztape"
)

// A Report records all scripts and the build that ran them.
type Report struct {
	Run, Build, Mode string
	Scripts          []*Script
	Backend          []Step // suite or script snapshots, outside command windows
	Unloaded         []string
	Warnings         []string
}

// A Script records one execution including commands that did not run.
type Script struct {
	File  string
	Steps []*Step
	Error string
}

// A Step records one command or aggregate coverage interval.
type Step struct {
	Line            int
	Command, Status string
	Assertion       bool
	Duration        time.Duration
	Blocks          []Block
	Ranges          []Range
	Requests        []string // server ID, method and path
	Responses       []string // server IDs observed by the browser
	Pod             string
}

// A Block is a Go unit, JavaScript source segment or CSS rule.
// Lines are one-based. JS and CSS columns are zero-based UTF-16 offsets.
type Block struct {
	Layer, File, Function            string
	Line, Column, EndLine, EndColumn int
	Hit                              bool
}

// A Range is a raw half-open profiler range in a generated asset.
type Range struct {
	Asset, Digest, Target, Function string
	Start, End, Count               int
}

func (b Block) key() string {
	return fmt.Sprintf("%s:%s:%s:%d:%d-%d:%d", b.Layer, b.File, b.Function, b.Line, b.Column, b.EndLine, b.EndColumn)
}

func (s *Step) features() []string {
	var keys []string
	for _, b := range s.Blocks {
		if b.Hit {
			keys = append(keys, b.key())
		}
	}
	for _, req := range s.Requests {
		_, route, _ := strings.Cut(req, " ")
		keys = append(keys, "route:"+route)
	}
	slices.Sort(keys)
	return slices.Compact(keys)
}

func hash(key string) uint64 {
	h := fnv.New64a()
	h.Write([]byte(key))
	return h.Sum64()
}

// Guide reports block, route and command-window novelty to a fuzz run.
// The transition key represents co-occurrence, not a causal relationship.
func (s *Step) Guide(t *fuzztape.T) {
	keys := s.features()
	for _, key := range keys {
		kind, _, _ := strings.Cut(key, ":")
		t.Feature(kind, hash(key))
	}
	if len(keys) > 0 {
		t.Feature("transition", hash(s.Command+"\x00"+strings.Join(keys, "\x00")))
	}
}

// WhoHits lists commands or aggregate intervals covering file at line.
func (r *Report) WhoHits(file string, line int) []string {
	return r.Lookup(file, line).Windows
}

// Distill selects a deterministic greedy cover of observed blocks and
// routes, keeping failed scripts. Suite-wide backend hits cannot be
// assigned to individual scripts, so suite mode retains all scripts.
func (r *Report) Distill() []string {
	sets := map[string]map[string]bool{}
	for _, sc := range r.Scripts {
		set := sets[sc.File]
		if set == nil {
			set = make(map[string]bool)
		}
		add := func(s *Step) {
			for _, k := range s.features() {
				set[k] = true
			}
		}
		for _, s := range sc.Steps {
			add(s)
		}
		for i := range r.Backend {
			if r.Backend[i].Command == sc.File {
				add(&r.Backend[i])
			}
		}
		if sc.Error != "" || r.Mode == "suite" {
			set["keep:"+sc.File] = true
		}
		sets[sc.File] = set
	}
	var keep []string
	for {
		best := ""
		for file, set := range sets {
			if len(set) > len(sets[best]) || len(set) == len(sets[best]) && file < best {
				best = file
			}
		}
		if best == "" {
			return keep
		}
		keep = append(keep, best)
		selected := sets[best]
		delete(sets, best)
		for _, set := range sets {
			for k := range selected {
				delete(set, k)
			}
		}
	}
}
