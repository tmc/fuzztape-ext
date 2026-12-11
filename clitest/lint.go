package clitest

import (
	"bytes"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/tmc/fuzztape"
)

// Default lint limits derived from the cmd/fuzztape CLI pilot (8 generated
// scripts: 1–2 command steps, median 1, max 2; 8–11 script lines before the
// first "-- file --" marker, median 9, max 11).
//
// Eight steps gives 4x headroom over the pilot max for multi-step stateful
// CLIs (matching typical MaxOps=8 machines), and 60 lines gives ~5.5x headroom
// for up to 8 steps with stdout/stderr assertions, env lines, and coverage
// header comments while still catching sprawling scripts.
const (
	defaultMaxSteps = 8
	defaultMaxLines = 60
)

// LintOptions configures [LintScript], [LintDir], and [ShrinkToLint].
// Zero or negative fields use the corresponding values from [DefaultLintOptions].
type LintOptions struct {
	MaxSteps int
	MaxLines int
}

// DefaultLintOptions returns the default lint limits derived from the
// cmd/fuzztape CLI pilot (8 generated scripts: 1–2 command steps, median 1,
// max 2; 8–11 script lines before the first "-- file --" marker, median 9,
// max 11).
func DefaultLintOptions() LintOptions {
	return LintOptions{
		MaxSteps: defaultMaxSteps,
		MaxLines: defaultMaxLines,
	}
}

func (o LintOptions) withDefaults() LintOptions {
	def := DefaultLintOptions()
	if o.MaxSteps <= 0 {
		o.MaxSteps = def.MaxSteps
	}
	if o.MaxLines <= 0 {
		o.MaxLines = def.MaxLines
	}
	return o
}

// A LintViolation reports a single lint rule failure in a generated script.
type LintViolation struct {
	File   string
	Line   int
	Rule   string
	Detail string
}

// Error formats v as "file:line: rule: detail", omitting the line number if
// Line is not positive.
func (v LintViolation) Error() string {
	loc := v.File
	if loc == "" {
		loc = "<script>"
	}
	if v.Line > 0 {
		return fmt.Sprintf("%s:%d: %s: %s", loc, v.Line, v.Rule, v.Detail)
	}
	return fmt.Sprintf("%s: %s: %s", loc, v.Rule, v.Detail)
}

var (
	absPathPatterns = []string{
		"/Users/",
		"/home/",
		"/tmp/",
		"/var/folders/",
		"/private/var/",
		`C:\`,
	}
	cachePathPatterns = []string{
		"/.cache/",
		"/Library/Caches/",
		"go-build",
		"GOCACHE",
	}
)

// LintScript checks a generated txtar script against readability and
// portability rules:
//
//   - header: first line must be "# " followed by [GeneratedHeader].
//   - step-comment: every command step line (non-empty, non-comment,
//     non-assertion stdout/stderr/cmp/env) must be immediately preceded by a
//     "# ..." comment line.
//   - max-steps: total command steps must be at most opts.MaxSteps.
//   - max-lines: total script lines before the first "-- file --" marker must
//     be at most opts.MaxLines.
//   - abs-path: no absolute filesystem paths (/Users/, /home/, /tmp/,
//     /var/folders/, /private/var/, C:\) anywhere in the script or fixtures.
//   - cache-path: no cache or build paths (/.cache/, /Library/Caches/,
//     go-build, GOCACHE) anywhere in the script or fixtures.
func LintScript(name string, data []byte, opts LintOptions) []LintViolation {
	opts = opts.withDefaults()
	lines := splitLines(data)
	scriptEnd := scriptSectionEnd(lines)
	scriptLines := lines[:scriptEnd]

	var viols []LintViolation

	wantHeader := "# " + GeneratedHeader
	if len(lines) == 0 || lines[0] != wantHeader {
		viols = append(viols, LintViolation{
			File:   name,
			Line:   1,
			Rule:   "header",
			Detail: fmt.Sprintf("first line must be %q", wantHeader),
		})
	}

	steps := 0
	exceedStepLine := 0
	for i, l := range scriptLines {
		if !isCommandStep(l) {
			continue
		}
		steps++
		if steps == opts.MaxSteps+1 {
			exceedStepLine = i + 1
		}
		if i == 0 || !isCommentLine(scriptLines[i-1]) {
			viols = append(viols, LintViolation{
				File:   name,
				Line:   i + 1,
				Rule:   "step-comment",
				Detail: fmt.Sprintf("command step %q must be immediately preceded by a # comment", strings.TrimSpace(l)),
			})
		}
	}

	if steps > opts.MaxSteps {
		viols = append(viols, LintViolation{
			File:   name,
			Line:   exceedStepLine,
			Rule:   "max-steps",
			Detail: fmt.Sprintf("script has %d steps, max %d", steps, opts.MaxSteps),
		})
	}

	if len(scriptLines) > opts.MaxLines {
		viols = append(viols, LintViolation{
			File:   name,
			Line:   opts.MaxLines + 1,
			Rule:   "max-lines",
			Detail: fmt.Sprintf("script has %d lines, max %d", len(scriptLines), opts.MaxLines),
		})
	}

	for i, l := range lines {
		for _, pat := range absPathPatterns {
			if strings.Contains(l, pat) {
				viols = append(viols, LintViolation{
					File:   name,
					Line:   i + 1,
					Rule:   "abs-path",
					Detail: fmt.Sprintf("line contains absolute path %q", pat),
				})
				break
			}
		}
		for _, pat := range cachePathPatterns {
			if strings.Contains(l, pat) {
				viols = append(viols, LintViolation{
					File:   name,
					Line:   i + 1,
					Rule:   "cache-path",
					Detail: fmt.Sprintf("line contains cache/build path %q", pat),
				})
				break
			}
		}
	}

	return viols
}

// LintDir runs [LintScript] on every *.txt file in dir and reports any
// violations through t.Error.
func LintDir(t *testing.T, dir string, opts LintOptions) {
	t.Helper()
	viols, err := lintDir(dir, opts)
	if err != nil {
		t.Error(err)
		return
	}
	for _, v := range viols {
		t.Error(v.Error())
	}
}

func lintDir(dir string, opts LintOptions) ([]LintViolation, error) {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil, fmt.Errorf("scripttest: lint dir %s: %w", dir, err)
	}
	var viols []LintViolation
	for _, e := range entries {
		if e.IsDir() || !strings.HasSuffix(e.Name(), ".txt") {
			continue
		}
		path := filepath.Join(dir, e.Name())
		data, err := os.ReadFile(path)
		if err != nil {
			return nil, fmt.Errorf("scripttest: read %s: %w", path, err)
		}
		viols = append(viols, LintScript(path, data, opts)...)
	}
	return viols, nil
}

// ShrinkToLint emits tape, checks the emitted script with [LintScript], and if
// the script violates max-steps or max-lines, runs [fuzztape.Machine.Minimize]
// with a tighter predicate preserving keep while reducing steps and lines until
// the size violations clear or budget is exhausted.
//
// It returns the shrunk tape, its emitted script, any remaining lint
// violations, and any emit error. A nil keep accepts any execution without a
// failure.
func ShrinkToLint[S any](m fuzztape.Machine[S], b *Binaries, tape []byte, opts LintOptions, budget int, keep func(fuzztape.Result) bool) ([]byte, []byte, []LintViolation, error) {
	opts = opts.withDefaults()
	curTape := bytes.Clone(tape)
	curText, err := Emit(m, b, curTape)
	if err != nil {
		return nil, nil, nil, err
	}
	curViols := LintScript("", curText, opts)
	if !hasSizeViolation(curViols) {
		return curTape, curText, curViols, nil
	}
	if keep == nil {
		keep = func(r fuzztape.Result) bool { return r.Failure == nil }
	}
	remaining := budget
	if remaining <= 0 {
		remaining = 600
	}

	curSteps, curLines := scriptSize(curText)
	for remaining > 0 && hasSizeViolation(curViols) {
		hasLinesViol := hasLintRule(curViols, "max-lines")
		used := 0
		baseSteps, baseEstLines := -1, -1
		pred := func(r fuzztape.Result) bool {
			used++
			rec := b.swapRec()
			if r.Failure != nil || rec == nil || rec.Err != nil || len(rec.Steps) == 0 {
				return false
			}
			if !keep(r) {
				return false
			}
			steps := len(rec.Steps)
			estLines := estimateLines(rec)
			if baseSteps < 0 {
				baseSteps = steps
				baseEstLines = estLines
				return true
			}
			if steps > baseSteps {
				return false
			}
			if hasLinesViol && estLines > baseEstLines {
				return false
			}
			return true
		}

		b.swapRec()
		shrunk := minimizeTape(m, curTape, remaining, pred)
		b.mu.Lock()
		b.rec = nil
		b.mu.Unlock()
		remaining -= used

		if bytes.Equal(shrunk, curTape) {
			break
		}
		nextText, err := Emit(m, b, shrunk)
		if err != nil {
			break
		}
		nextViols := LintScript("", nextText, opts)
		nextSteps, nextLines := scriptSize(nextText)
		if nextSteps > curSteps || (nextSteps == curSteps && nextLines > curLines) {
			break
		}
		curTape = shrunk
		curText = nextText
		curViols = nextViols
		curSteps = nextSteps
		curLines = nextLines
	}
	return curTape, curText, curViols, nil
}

func splitLines(data []byte) []string {
	if len(data) == 0 {
		return nil
	}
	s := strings.TrimSuffix(string(data), "\n")
	lines := strings.Split(s, "\n")
	for i, l := range lines {
		lines[i] = strings.TrimSuffix(l, "\r")
	}
	return lines
}

func isArchiveMarker(line string) bool {
	if !strings.HasPrefix(line, "-- ") || !strings.HasSuffix(line, " --") || len(line) < 6 {
		return false
	}
	return strings.TrimSpace(line[3:len(line)-3]) != ""
}

func scriptSectionEnd(lines []string) int {
	for i, l := range lines {
		if isArchiveMarker(l) {
			return i
		}
	}
	return len(lines)
}

func isCommentLine(line string) bool {
	return strings.HasPrefix(strings.TrimSpace(line), "#")
}

func isCommandStep(line string) bool {
	trimmed := strings.TrimSpace(line)
	if trimmed == "" || strings.HasPrefix(trimmed, "#") {
		return false
	}
	switch scriptVerb(trimmed) {
	case "", "stdout", "stderr", "cmp", "env":
		return false
	default:
		return true
	}
}

// scriptVerb returns the command name on a trimmed rsc.io/script line,
// skipping leading "!", "?", and "[cond]" tokens.
func scriptVerb(line string) string {
	for _, tok := range strings.Fields(line) {
		if tok == "!" || tok == "?" {
			continue
		}
		if strings.HasPrefix(tok, "[") && strings.HasSuffix(tok, "]") {
			continue
		}
		return tok
	}
	return ""
}

func scriptSize(data []byte) (steps, lines int) {
	all := splitLines(data)
	scriptLines := all[:scriptSectionEnd(all)]
	for _, l := range scriptLines {
		if isCommandStep(l) {
			steps++
		}
	}
	return steps, len(scriptLines)
}

func hasSizeViolation(viols []LintViolation) bool {
	return hasLintRule(viols, "max-steps") || hasLintRule(viols, "max-lines")
}

func hasLintRule(viols []LintViolation, rule string) bool {
	for _, v := range viols {
		if v.Rule == rule {
			return true
		}
	}
	return false
}

func estimateLines(rec *Recording) int {
	n := 4 + len(rec.Env)
	for _, st := range rec.Steps {
		n += 2
		if len(st.Stdout) > 0 && !st.HadWork {
			n++
		}
		if len(st.Stderr) > 0 && !st.HadWork {
			n++
		}
	}
	return n
}
