package clitest

import (
	"bytes"
	"regexp"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/tmc/fuzztape-exp/clitest/internal/scriptemit"
)

// EmitStats summarizes how [EmitWithStats] handled step output assertions.
type EmitStats struct {
	Kept     int // exact assertions kept unchanged
	Scrubbed int // volatile assertions normalized into looser inline regexps
	Dropped  int // assertions dropped as still unstable or unrepresentable
}

// Why [Binaries.Scrub] is used for runtime output normalization instead of
// [Bin.ExtraReplace]:
//
// [Bin.ExtraReplace] rewrites Go source files at compile time via go build
// -overlay. That only applies to Pkg binaries, requires rebuilding the target,
// and alters the program under test. [Binaries.Scrub] runs at emission time on
// captured stdout and stderr after execution, works uniformly across Pkg, Path,
// and Func binaries, leaves the binary under test untouched, and lets callers
// mask program-specific volatile tokens (such as request IDs or session tokens)
// into looser assertions or suppress them entirely by returning "".

// maxScrubbed is the longest single-line output normalized into an inline
// regexp assertion.
const maxScrubbed = 160

// Internal placeholder tokens used while normalizing volatile spans before
// escaping literal text with regexp.QuoteMeta. NUL bytes cannot appear in
// printable single-line output, so these tokens cannot collide with output.
const (
	tokPath     = "\x00FT_PATH\x00"
	tokTS       = "\x00FT_TS\x00"
	tokTime     = "\x00FT_TIME\x00"
	tokHex      = "\x00FT_HEX\x00"
	tokDur      = "\x00FT_DUR\x00"
	tokScrub    = "\x00FT_SCRUB\x00"
	tokScrubAny = "\x00FT_SCRUBANY\x00"
)

type volatileRule struct {
	match *regexp.Regexp
	tok   string
	re    string
}

// volatileRules defines built-in volatile token matchers and their replacement
// regexp fragments. Order matters: temp paths run before durations and hex
// pointers, and full timestamps run before bare clock times.
var volatileRules = []volatileRule{
	{
		match: regexp.MustCompile(`(?:/tmp/|/var/folders/|[^\s"'\x00]*go-build\d)[^\s"'\x00]*`),
		tok:   tokPath,
		re:    `[^\s"']+`,
	},
	{
		match: regexp.MustCompile(`\d{4}-\d{2}-\d{2}[T ]\d{2}:\d{2}:\d{2}(?:\.\d+)?(?:Z|[+-]\d{2}:?\d{2})?`),
		tok:   tokTS,
		re:    `[0-9]{4}-[0-9]{2}-[0-9]{2}[T ][0-9:.+Z-]+`,
	},
	{
		match: regexp.MustCompile(`\b\d{1,2}:\d{2}:\d{2}(?:\.\d+)?\b`),
		tok:   tokTime,
		re:    `[0-9]{1,2}:[0-9]{2}:[0-9]{2}(\.[0-9]+)?`,
	},
	{
		match: regexp.MustCompile(`\b0x[0-9a-fA-F]{6,}\b`),
		tok:   tokHex,
		re:    `0x[0-9a-fA-F]+`,
	},
	{
		match: regexp.MustCompile(`\b\d+(\.\d+)?(ns|us|µs|ms|s)\b`),
		tok:   tokDur,
		re:    `[0-9]+(\.[0-9]+)?(ns|us|µs|ms|s)`,
	},
}

// volatileRE matches text that tends to change from run to run: durations,
// clock times, temporary paths and pointers.
var volatileRE = regexp.MustCompile(`\b\d+(\.\d+)?(ns|us|µs|ms|s)\b|` +
	`\d{4}-\d{2}-\d{2}[T ]\d{2}:\d{2}:\d{2}|\b\d{1,2}:\d{2}:\d{2}\b|` +
	`/tmp/|/var/folders/|go-build\d|\b0x[0-9a-fA-F]{6,}\b`)

// hasVolatileOutput reports whether s contains text that is likely to
// differ between runs.
func hasVolatileOutput(s string) bool { return volatileRE.MatchString(s) }

type assertionKind int

const (
	assertionNone assertionKind = iota
	assertionKept
	assertionScrubbed
	assertionDropped
)

// classifyOutput decides whether the output captured across replays should be
// kept verbatim, normalized into a looser inline regexp, or dropped.
func classifyOutput(b *Binaries, a []byte, others []RecStep, get func(RecStep) []byte, hadWork bool) (kind assertionKind, text string) {
	if !hasAnyOutput(a, others, get) {
		return assertionNone, ""
	}
	if fixture(b, a, others, get, hadWork) {
		return assertionKept, string(a)
	}
	had := hadWork
	for _, c := range others {
		had = had || c.HadWork
	}
	if had {
		return assertionDropped, ""
	}
	raws := make([][]byte, 0, 1+len(others))
	raws = append(raws, a)
	for _, c := range others {
		raws = append(raws, get(c))
	}
	if pattern, ok := normalizeReplays(b, raws); ok {
		return assertionScrubbed, pattern
	}
	return assertionDropped, ""
}

func hasAnyOutput(a []byte, others []RecStep, get func(RecStep) []byte) bool {
	if len(a) > 0 {
		return true
	}
	for _, c := range others {
		if len(get(c)) > 0 {
			return true
		}
	}
	return false
}

// normalizeReplays tries to collapse all replay outputs into a single anchored
// regexp matching every replay. It returns false if any output is empty,
// multi-line, non-printable, longer than maxScrubbed, suppressed by b.Scrub,
// or still differs after normalization.
func normalizeReplays(b *Binaries, raws [][]byte) (string, bool) {
	origLines := make([]string, len(raws))
	var canonical string
	for i, raw := range raws {
		if len(raw) == 0 || raw[len(raw)-1] != '\n' {
			return "", false
		}
		line := string(raw[:len(raw)-1])
		if !isScrubbableLine(line) {
			return "", false
		}
		origLines[i] = line

		norm := line
		if b != nil && b.Scrub != nil {
			sc := b.Scrub(string(raw))
			if sc == "" {
				return "", false
			}
			scLine := strings.TrimSuffix(sc, "\n")
			if strings.Contains(scLine, "\n") {
				return "", false
			}
			if scLine != line {
				norm = diffToScrubTokens(line, scLine)
			}
		}
		norm = applyVolatileRules(norm)
		if i == 0 {
			canonical = norm
		} else if norm != canonical {
			return "", false
		}
	}
	if canonical == "" || !containsPlaceholder(canonical) {
		return "", false
	}
	pattern := "^" + expandPlaceholders(canonical) + "$"
	if _, ok := scriptemit.Quote(pattern); !ok {
		return "", false
	}
	re, err := regexp.Compile(pattern)
	if err != nil {
		return "", false
	}
	for _, line := range origLines {
		if !re.MatchString(line) {
			return "", false
		}
	}
	return pattern, true
}

func isScrubbableLine(line string) bool {
	if line == "" || len(line) > maxScrubbed || strings.Contains(line, "\n") || !utf8.ValidString(line) {
		return false
	}
	for _, r := range line {
		if !unicode.IsPrint(r) {
			return false
		}
	}
	return true
}

// applyVolatileRules replaces known volatile tokens in s with placeholder
// tokens while preserving any existing NUL-delimited placeholders.
func applyVolatileRules(s string) string {
	for _, r := range volatileRules {
		s = r.match.ReplaceAllString(s, r.tok)
	}
	return s
}

func containsPlaceholder(s string) bool {
	return strings.ContainsRune(s, '\x00')
}

// expandPlaceholders escapes all literal text in s with regexp.QuoteMeta and
// replaces internal placeholder tokens with their regexp fragments.
func expandPlaceholders(s string) string {
	// QuoteMeta leaves NUL bytes untouched; escape literal text between tokens
	// by splitting on tokens cleanly via a single Replacer after QuoteMeta.
	escaped := regexp.QuoteMeta(s)
	repl := strings.NewReplacer(
		tokPath, volatileRules[0].re,
		tokTS, volatileRules[1].re,
		tokTime, volatileRules[2].re,
		tokHex, volatileRules[3].re,
		tokDur, volatileRules[4].re,
		tokScrub, `[^\s]+`,
		tokScrubAny, `.+`,
	)
	return repl.Replace(escaped)
}

// diffToScrubTokens turns the spans where scrubbed differs from orig into
// scrub placeholder tokens. When orig and scrubbed share the same whitespace
// layout, each changed non-whitespace field is narrowed by its common prefix
// and suffix; otherwise the whole line is narrowed by common prefix and suffix.
func diffToScrubTokens(orig, scrubbed string) string {
	oParts, oSeps := splitSpaces(orig)
	sParts, sSeps := splitSpaces(scrubbed)
	if len(oParts) == len(sParts) && slicesEqualStr(oSeps, sSeps) {
		var out strings.Builder
		for i := range oParts {
			out.WriteString(oSeps[i])
			if oParts[i] == sParts[i] {
				out.WriteString(oParts[i])
			} else {
				pre, suf := commonAffixes(oParts[i], sParts[i])
				out.WriteString(pre)
				out.WriteString(tokScrub)
				out.WriteString(suf)
			}
		}
		out.WriteString(oSeps[len(oParts)])
		return out.String()
	}
	pre, suf := commonAffixes(orig, scrubbed)
	return pre + tokScrubAny + suf
}

// splitSpaces splits s into alternating whitespace separators and
// non-whitespace tokens: len(seps) == len(parts)+1.
func splitSpaces(s string) (parts, seps []string) {
	i := 0
	for {
		start := i
		for i < len(s) && (s[i] == ' ' || s[i] == '\t') {
			i++
		}
		seps = append(seps, s[start:i])
		if i >= len(s) {
			break
		}
		start = i
		for i < len(s) && s[i] != ' ' && s[i] != '\t' {
			i++
		}
		parts = append(parts, s[start:i])
	}
	return parts, seps
}

func slicesEqualStr(a, b []string) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}

// commonAffixes returns the longest non-overlapping common prefix and suffix
// of a and b, aligned on UTF-8 rune boundaries.
func commonAffixes(a, b string) (prefix, suffix string) {
	// Common prefix by rune.
	pa := 0
	for pa < len(a) && pa < len(b) {
		ra, wa := utf8.DecodeRuneInString(a[pa:])
		rb, wb := utf8.DecodeRuneInString(b[pa:])
		if ra != rb || wa != wb {
			break
		}
		pa += wa
	}
	prefix = a[:pa]

	// Common suffix by rune, not overlapping prefix.
	ea, eb := len(a), len(b)
	for ea > pa && eb > pa {
		ra, wa := utf8.DecodeLastRuneInString(a[pa:ea])
		rb, wb := utf8.DecodeLastRuneInString(b[pa:eb])
		if ra != rb || wa != wb {
			break
		}
		ea -= wa
		eb -= wb
	}
	suffix = a[ea:]
	return prefix, suffix
}

type scrubReplacement struct {
	stream   string
	sentinel string
	quoted   string
}

func applyScrubReplacements(out []byte, repls []scrubReplacement) []byte {
	for _, r := range repls {
		old := []byte(r.stream + " '^" + r.sentinel + "$'\n")
		rep := []byte(r.stream + " " + r.quoted + "\n")
		out = bytes.Replace(out, old, rep, 1)
	}
	return out
}
