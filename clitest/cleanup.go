package clitest

import (
	"bytes"

	"github.com/tmc/fuzztape"
)

// ReadabilityScore rates how readable a script, or the arguments in a tape,
// look: higher is better. Lowercase letters and digits score the most;
// uppercase letters, quotes, punctuation and bytes outside printable ASCII
// score less, and long unbroken runs of letters and digits, which look like
// opaque identifiers, are penalized per extra byte.
func ReadabilityScore(scriptBytes []byte) int {
	score, run := 0, 0
	for _, c := range scriptBytes {
		switch {
		case c >= 'a' && c <= 'z' || c >= '0' && c <= '9':
			score += 2
			run++
			if run > 16 {
				score -= 3
			}
			continue
		case c >= 'A' && c <= 'Z':
			score--
			run++
			if run > 16 {
				score -= 3
			}
			continue
		case c == ' ' || c == '\n' || c == '-' || c == '_' || c == '.' || c == '/':
		case c == '\'' || c == '"' || c == '`' || c == '\\' || c == '$' || c == '#':
			score -= 4
		case c > ' ' && c < 0x7f:
			score -= 3
		default:
			score -= 5
		}
		run = 0
	}
	return score
}

// cleanBytes are the literals CleanupTape tries in place of an ugly byte.
var cleanBytes = []byte{'a', 'x', '0', '1'}

// CleanupTape makes a shrunk tape easier to read without changing what it
// demonstrates. It tries, within budget calls to m.Exec, to delete a byte or
// replace an ugly one (uppercase, punctuation, or outside printable ASCII)
// with a clean lowercase letter or digit, and keeps a candidate only if
// keep accepts the result of running it and the candidate strictly improves
// the tuple of fewer steps, fewer bytes and a higher readability score, in
// that order of priority. Both the steps and the readability come from
// score, which is given the candidate tape; a nil score counts no steps and
// uses [ReadabilityScore]. CleanupTape returns tape itself if nothing
// improved.
func CleanupTape[S any](m fuzztape.Machine[S], tape []byte, budget int, keep func(fuzztape.Result) bool, score func([]byte) (steps int, readability int)) []byte {
	if score == nil {
		score = func(b []byte) (int, int) { return 0, ReadabilityScore(b) }
	}
	better := func(a, b []byte) bool { // reports whether a beats b
		as, ar := score(a)
		bs, br := score(b)
		if as != bs {
			return as < bs
		}
		if len(a) != len(b) {
			return len(a) < len(b)
		}
		return ar > br
	}
	cur := bytes.Clone(tape)
	try := func(cand []byte) bool {
		if budget <= 0 || !better(cand, cur) {
			return false
		}
		budget--
		if !keep(m.Exec(cand)) {
			return false
		}
		cur = cand
		return true
	}
	for improved := true; improved && budget > 0; {
		improved = false
		for i := 0; i < len(cur); i++ {
			if try(append(bytes.Clone(cur[:i]), cur[i+1:]...)) {
				improved = true
				i--
				continue
			}
			if isClean(cur[i]) {
				continue
			}
			for _, c := range cleanBytes {
				cand := bytes.Clone(cur)
				cand[i] = c
				if try(cand) {
					improved = true
					break
				}
			}
		}
	}
	return cur
}

// isClean reports whether c is a lowercase letter or digit.
func isClean(c byte) bool { return c >= 'a' && c <= 'z' || c >= '0' && c <= '9' }

// minimizeTape shrinks tape within budget calls to m.Exec while keep accepts
// the execution result. It first binary-searches away any unused suffix, then
// deletes chunks (ddmin-style), and finally lowers remaining bytes toward zero.
func minimizeTape[S any](m fuzztape.Machine[S], tape []byte, budget int, keep func(fuzztape.Result) bool) []byte {
	if budget <= 0 {
		budget = 64
	}
	cur := bytes.Clone(tape)
	try := func(cand []byte) bool {
		if budget <= 0 {
			return false
		}
		budget--
		if !keep(m.Exec(cand)) {
			return false
		}
		cur = cand
		return true
	}
	// Phase 0: binary-search the shortest prefix that satisfies keep.
	if len(cur) > 1 && budget > 0 {
		lo, hi := 0, len(cur)
		for lo < hi && budget > 0 {
			mid := lo + (hi-lo)/2
			if try(bytes.Clone(cur[:mid])) {
				hi = mid
			} else {
				lo = mid + 1
			}
		}
	}
	// Phase 1: chunk deletion (powers of 2 down to 1).
	for chunk := len(cur) / 2; chunk >= 1 && budget > 0; chunk /= 2 {
		for i := 0; i+chunk <= len(cur) && budget > 0; {
			cand := make([]byte, 0, len(cur)-chunk)
			cand = append(cand, cur[:i]...)
			cand = append(cand, cur[i+chunk:]...)
			if try(cand) {
				continue
			}
			i += chunk
		}
	}
	// Phase 2: lower bytes toward zero.
	for i := 0; i < len(cur) && budget > 0; i++ {
		if cur[i] == 0 {
			continue
		}
		for _, v := range []byte{0, cur[i] / 2, cur[i] - 1} {
			if v >= cur[i] {
				continue
			}
			cand := bytes.Clone(cur)
			cand[i] = v
			if try(cand) {
				break
			}
		}
	}
	return cur
}
