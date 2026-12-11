package clitest

import (
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"unicode/utf8"

	"github.com/tmc/fuzztape"
)

// CharacterizationNote is the header comment marking a synthesized script as a
// characterization test that pins current behaviour. Provisional.
const CharacterizationNote = "Note: pins today's behaviour (characterization test; promote with git mv and remove header)"

var (
	noteDateTimeRE = regexp.MustCompile(`\d{4}-\d{2}-\d{2}(?:[T ]\d{2}:\d{2}:\d{2}(?:\.\d+)?(?:Z|[+-]\d{2}:?\d{2})?)?|\b\d{1,2}:\d{2}:\d{2}\b`)
	noteWorkDirRE  = regexp.MustCompile(`(?:/private)?(?:/tmp|/var/folders/[^\s/,'"]+/[^\s/,'"]+/T)/scripttest-work-[^\s/,'"]+`)
)

// FormatStepComment formats rec.Name and any $WORK-normalized rec.Args into a
// single clean, deterministic, no-date comment string (for example,
// "add: key=foo, count=3"). Provisional.
func FormatStepComment(rec fuzztape.Record, workDir string) string {
	name := cleanCommentText(rec.Name)
	var realWork string
	if workDir != "" {
		if r, err := filepath.EvalSymlinks(workDir); err == nil && r != workDir {
			realWork = r
		}
	}
	var tempWorkRE *regexp.Regexp
	if td := filepath.Clean(os.TempDir()); td != "" && td != "/tmp" {
		tempWorkRE = regexp.MustCompile(regexp.QuoteMeta(td) + `/scripttest-work-[^\s/,'"]+`)
	}

	var notes []string
	if rec.Args != "" {
		for _, raw := range strings.Split(rec.Args, "\n") {
			s := normalizeNote(raw, workDir, realWork, tempWorkRE)
			if s != "" {
				notes = append(notes, s)
			}
		}
	}
	if len(notes) == 0 {
		return name
	}
	joined := strings.Join(notes, ", ")
	if name == "" {
		return joined
	}
	return name + ": " + joined
}

func normalizeNote(s, workDir, realWork string, tempWorkRE *regexp.Regexp) string {
	if realWork != "" {
		s = strings.ReplaceAll(s, realWork, "$WORK")
	}
	if workDir != "" {
		s = strings.ReplaceAll(s, workDir, "$WORK")
	}
	if tempWorkRE != nil {
		s = tempWorkRE.ReplaceAllString(s, "$WORK")
	}
	s = noteWorkDirRE.ReplaceAllString(s, "$WORK")
	s = noteDateTimeRE.ReplaceAllString(s, "")
	return cleanCommentText(s)
}

func cleanCommentText(s string) string {
	if !utf8.ValidString(s) {
		s = strings.ToValidUTF8(s, "")
	}
	s = strings.ReplaceAll(s, "\x00", "")
	s = strings.Join(strings.Fields(s), " ")
	return strings.TrimSpace(s)
}

// AnnotateScript ensures txt carries the [CharacterizationNote] header comment
// (with no dates) and enriches per-step comments with $WORK-normalized
// [fuzztape.Record.Args] when ops correspond one-to-one with the script's
// command steps. Provisional.
func AnnotateScript(txt []byte, ops []fuzztape.Record, workDir string) []byte {
	lines := strings.Split(string(txt), "\n")
	bodyEnd := len(lines)
	for i, l := range lines {
		if isTxtarMarker(l) {
			bodyEnd = i
			break
		}
	}

	headerEnd := 0
	for headerEnd < bodyEnd && strings.HasPrefix(lines[headerEnd], "#") {
		headerEnd++
	}

	// Find all command step lines in the script body (everything before bodyEnd).
	var allStepIndices []int
	for i := 0; i < bodyEnd; i++ {
		if isStepCommandLine(lines[i]) {
			allStepIndices = append(allStepIndices, i)
		}
	}
	stepOps := matchStepOps(ops, len(allStepIndices))

	// scriptemit.Format writes step 0's comment immediately after the file
	// header comments when there are no env lines. Keep step 0's comment out of
	// the file header block so CharacterizationNote lands in the header and
	// step 0's comment is enriched in place.
	if headerEnd > 0 && headerEnd < bodyEnd && isStepCommandLine(lines[headerEnd]) && len(stepOps) > 0 {
		prev := lines[headerEnd-1]
		opName := cleanCommentText(stepOps[0].Name)
		if opName != "" && (prev == "# "+opName || strings.HasPrefix(prev, "# "+opName+": ")) {
			headerEnd--
		}
	}

	hasNote := false
	for _, l := range lines[:headerEnd] {
		if l == "# "+CharacterizationNote || strings.HasPrefix(l, "# Note: pins today's behaviour") {
			hasNote = true
			break
		}
	}
	header := make([]string, 0, headerEnd+1)
	header = append(header, lines[:headerEnd]...)
	if !hasNote {
		header = append(header, "# "+CharacterizationNote)
	}

	body := lines[headerEnd:bodyEnd]
	var newBody []string
	if len(stepOps) == len(allStepIndices) && len(allStepIndices) > 0 {
		stepAt := make(map[int]int, len(allStepIndices))
		for stepNum, absIdx := range allStepIndices {
			stepAt[absIdx-headerEnd] = stepNum
		}
		newBody = make([]string, 0, len(body)+len(allStepIndices))
		for i, l := range body {
			if stepNum, ok := stepAt[i]; ok {
				if comment := FormatStepComment(stepOps[stepNum], workDir); comment != "" {
					if len(newBody) > 0 && isNoteCommentLine(newBody[len(newBody)-1]) {
						newBody[len(newBody)-1] = "# " + comment
					} else {
						newBody = append(newBody, "# "+comment)
					}
				}
			}
			newBody = append(newBody, l)
		}
	} else {
		newBody = body
	}

	out := make([]string, 0, len(header)+len(newBody)+len(lines)-bodyEnd)
	out = append(out, header...)
	out = append(out, newBody...)
	out = append(out, lines[bodyEnd:]...)
	return []byte(strings.Join(out, "\n"))
}

func matchStepOps(ops []fuzztape.Record, steps int) []fuzztape.Record {
	if len(ops) == steps {
		return ops
	}
	var applied []fuzztape.Record
	for _, op := range ops {
		if op.Outcome == fuzztape.Applied {
			applied = append(applied, op)
		}
	}
	if len(applied) == steps {
		return applied
	}
	return nil
}

func isTxtarMarker(line string) bool {
	return len(line) >= 6 && strings.HasPrefix(line, "-- ") && strings.HasSuffix(line, " --")
}

func isNoteCommentLine(line string) bool {
	return line == "#" || strings.HasPrefix(line, "# ")
}

func isStepCommandLine(line string) bool {
	s := strings.TrimSpace(line)
	if s == "" || strings.HasPrefix(s, "#") {
		return false
	}
	if rest, ok := strings.CutPrefix(s, "! "); ok {
		s = strings.TrimSpace(rest)
	} else if rest, ok := strings.CutPrefix(s, "? "); ok {
		s = strings.TrimSpace(rest)
	}
	cmd, _, _ := strings.Cut(s, " ")
	switch cmd {
	case "env", "stdout", "stderr", "cmp":
		return false
	}
	return cmd != ""
}
