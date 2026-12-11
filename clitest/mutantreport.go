package clitest

import (
	"fmt"
	"slices"
	"strings"
)

// Provisional API: all exported types, fields, and functions in this file
// are a spike for the mutant-report seam with internal/exp/diffmut and may
// change before release.

// ScriptKills records the mutants killed by one script's explicit assertions.
// Panic and timeout kills are excluded by the caller (internal/exp/diffmut)
// so only real assertion kills count toward covering hand-written scripts.
//
// Provisional API.
type ScriptKills struct {
	Path        string
	Generated   bool     // the script was written by [Emit]
	AssertKills []string // mutant IDs killed by an explicit script assertion
}

// HumanScriptReport summarizes the assertion-level mutant kills of one
// hand-written script relative to the rest of the corpus.
//
// Provisional API.
type HumanScriptReport struct {
	Path            string
	TotalKills      int
	UniqueKills     []string         // mutants killed by this script and no other
	MergeCandidates []MergeCandidate // minimal covers when UniqueKills is empty
}

// MergeCandidate identifies one or more corpus scripts whose combined
// AssertKills cover a hand-written script's kills.
//
// Provisional API.
type MergeCandidate struct {
	CoveredBy []string // sorted script paths forming a minimal cover
	Overlap   int      // number of the human script's kills covered
	Note      string
}

// MutantReport is the report-only output of [BuildMutantReport].
// It never modifies or deletes scripts on disk.
//
// Provisional API.
type MutantReport struct {
	Humans       []HumanScriptReport // one entry per !Generated script, sorted by Path
	TotalMutants int                 // distinct mutant IDs killed by any script
}

type scriptKillSet struct {
	path      string
	generated bool
	kills     map[string]struct{}
}

// BuildMutantReport computes unique mutant kills and merge candidates for
// every hand-written script (!s.Generated) in scripts. Generated scripts are
// excluded from Humans but still count toward TotalMutants, disqualify unique
// kills, and participate in covering hand-written scripts.
//
// BuildMutantReport is pure and report-only: it never reads or modifies files.
//
// Provisional API.
func BuildMutantReport(scripts []ScriptKills) *MutantReport {
	if len(scripts) == 0 {
		return &MutantReport{}
	}

	// Copy and sort deterministically so output does not depend on input order.
	sets := make([]scriptKillSet, len(scripts))
	for i, s := range scripts {
		km := make(map[string]struct{}, len(s.AssertKills))
		for _, id := range s.AssertKills {
			if id == "" {
				continue
			}
			km[id] = struct{}{}
		}
		sets[i] = scriptKillSet{
			path:      s.Path,
			generated: s.Generated,
			kills:     km,
		}
	}
	slices.SortFunc(sets, func(a, b scriptKillSet) int {
		if c := strings.Compare(a.path, b.path); c != 0 {
			return c
		}
		if a.generated != b.generated {
			if a.generated {
				return -1
			}
			return 1
		}
		return 0
	})

	// Count how many scripts kill each mutant.
	killCount := make(map[string]int)
	for _, s := range sets {
		for id := range s.kills {
			killCount[id]++
		}
	}

	rep := &MutantReport{
		TotalMutants: len(killCount),
	}

	for i, h := range sets {
		if h.generated {
			continue
		}
		hr := HumanScriptReport{
			Path:       h.path,
			TotalKills: len(h.kills),
		}
		for id := range h.kills {
			if killCount[id] == 1 {
				hr.UniqueKills = append(hr.UniqueKills, id)
			}
		}
		slices.Sort(hr.UniqueKills)

		if len(hr.UniqueKills) == 0 && len(h.kills) > 0 {
			hr.MergeCandidates = findMergeCandidates(i, sets)
		}
		rep.Humans = append(rep.Humans, hr)
	}

	return rep
}

// findMergeCandidates finds minimal covering sets from sets[j] (j != idx)
// for all kills of sets[idx]. Single-script covers are reported first; if
// none exists, a minimal greedy union is returned.
func findMergeCandidates(idx int, sets []scriptKillSet) []MergeCandidate {
	target := sets[idx].kills

	var singles []MergeCandidate
	for j, other := range sets {
		if j == idx || len(other.kills) < len(target) {
			continue
		}
		if coversAll(other.kills, target) {
			kind := "hand-written"
			if other.generated {
				kind = "generated"
			}
			singles = append(singles, MergeCandidate{
				CoveredBy: []string{other.path},
				Overlap:   len(target),
				Note:      fmt.Sprintf("covered by single %s script; report only, review manually", kind),
			})
		}
	}
	if len(singles) > 0 {
		return singles
	}

	// No single script covers target; find a small union via greedy set cover.
	uncovered := make(map[string]struct{}, len(target))
	for id := range target {
		uncovered[id] = struct{}{}
	}
	picked := make([]bool, len(sets))
	var chosen []int
	for len(uncovered) > 0 {
		best := -1
		bestGain := 0
		for j, other := range sets {
			if j == idx || picked[j] {
				continue
			}
			gain := intersectionCount(other.kills, uncovered)
			if gain == 0 {
				continue
			}
			if best < 0 || betterCover(gain, other, bestGain, sets[best]) {
				best = j
				bestGain = gain
			}
		}
		if best < 0 {
			break
		}
		picked[best] = true
		chosen = append(chosen, best)
		for id := range sets[best].kills {
			delete(uncovered, id)
		}
	}
	if len(uncovered) > 0 || len(chosen) == 0 {
		return nil
	}

	// Prune any picked script whose kills are covered by the remaining picks.
	killFreq := make(map[string]int, len(target))
	for _, j := range chosen {
		for id := range target {
			if _, ok := sets[j].kills[id]; ok {
				killFreq[id]++
			}
		}
	}
	// Try dropping later picks first so early high-gain picks stay.
	var kept []int
	for k := len(chosen) - 1; k >= 0; k-- {
		j := chosen[k]
		redundant := true
		for id := range target {
			if _, ok := sets[j].kills[id]; ok && killFreq[id] == 1 {
				redundant = false
				break
			}
		}
		if redundant {
			for id := range target {
				if _, ok := sets[j].kills[id]; ok {
					killFreq[id]--
				}
			}
			continue
		}
		kept = append(kept, j)
	}

	paths := make([]string, len(kept))
	for k, j := range kept {
		paths[k] = sets[j].path
	}
	slices.Sort(paths)

	return []MergeCandidate{{
		CoveredBy: paths,
		Overlap:   len(target),
		Note:      fmt.Sprintf("covered by union of %d scripts; report only, review manually", len(paths)),
	}}
}

func coversAll(have, want map[string]struct{}) bool {
	for id := range want {
		if _, ok := have[id]; !ok {
			return false
		}
	}
	return true
}

func intersectionCount(a, b map[string]struct{}) int {
	n := 0
	for id := range b {
		if _, ok := a[id]; ok {
			n++
		}
	}
	return n
}

func betterCover(gain int, cand scriptKillSet, bestGain int, best scriptKillSet) bool {
	if gain != bestGain {
		return gain > bestGain
	}
	if cand.generated != best.generated {
		return cand.generated
	}
	return cand.path < best.path
}

// Format returns a human-readable, deterministic summary of r.
//
// Provisional API.
func (r *MutantReport) Format() string {
	if r == nil {
		return "mutant report: 0 hand-written scripts, 0 total mutants\nreport only: no scripts were modified.\n"
	}
	var b strings.Builder
	fmt.Fprintf(&b, "mutant report: %d hand-written scripts, %d total mutants\n", len(r.Humans), r.TotalMutants)
	for _, h := range r.Humans {
		fmt.Fprintf(&b, "  %s: %d kills, %d unique\n", h.Path, h.TotalKills, len(h.UniqueKills))
		switch {
		case len(h.UniqueKills) > 0:
			fmt.Fprintf(&b, "    unique: %s\n", strings.Join(h.UniqueKills, ", "))
		case h.TotalKills == 0:
			fmt.Fprintf(&b, "    note: kills no mutants by assertion; review manually\n")
		default:
			for _, mc := range h.MergeCandidates {
				fmt.Fprintf(&b, "    merge candidate: covered by %s (%d/%d kills) — %s\n",
					strings.Join(mc.CoveredBy, ", "), mc.Overlap, h.TotalKills, mc.Note)
			}
		}
	}
	b.WriteString("report only: no scripts were modified.\n")
	return b.String()
}
