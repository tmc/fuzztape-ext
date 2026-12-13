package webcover

import (
	"bufio"
	"fmt"
	"io"
	"path"
	"regexp"
	"slices"
	"strconv"
	"strings"
)

// LineCoverage describes a source line in the measured build. Covered means
// at least one block on the line ran. Uncovered means blocks were present but
// none ran. Unmapped, ambiguous and unloaded lines have no reliable count.
type LineCoverage struct {
	File    string
	Line    int
	Status  string
	Windows []string
	Scripts []string
}

// Lookup returns coverage for one source or script line. An exact path takes
// precedence over a unique path suffix, for example a Go import path prefix.
func (r *Report) Lookup(file string, line int) LineCoverage {
	lines := []LineCoverage{{File: file, Line: line}}
	r.attribute(lines)
	return lines[0]
}

// Diff looks up additions in a unified diff, in patch order. The report must
// cover the new tree. Deleted lines have no location in that tree. Suite-wide
// backend hits retain all scripts without assigning the hit to a command.
func (r *Report) Diff(patch io.Reader) ([]LineCoverage, error) {
	lines, err := additions(patch)
	if err != nil {
		return nil, err
	}
	r.attribute(lines)
	return lines, nil
}

// Index the requested lines instead of expanding every multi-line Go block.
func (r *Report) attribute(lines []LineCoverage) {
	files := map[string]bool{}
	for _, f := range r.Unloaded {
		files[f] = true
	}
	visit := func(f func(script, window string, b Block)) {
		for _, sc := range r.Scripts {
			for _, s := range sc.Steps {
				id := fmt.Sprintf("%s:%d %s", sc.File, s.Line, s.Command)
				ran := s.Status != "skipped" && s.Status != "not-run" && s.Status != ""
				f(sc.File, id, Block{File: sc.File, Line: s.Line, EndLine: s.Line, Hit: ran})
				for _, b := range s.Blocks {
					f(sc.File, id, b)
				}
			}
		}
		for _, s := range r.Backend {
			for _, b := range s.Blocks {
				f(s.Command, s.Command, b)
			}
		}
	}
	visit(func(_, _ string, b Block) { files[b.File] = true })
	queries := map[string][]*LineCoverage{}
	for i := range lines {
		l := &lines[i]
		queries[l.File] = append(queries[l.File], l)
	}
	index := map[string][]*LineCoverage{}
	for file, group := range queries {
		match, status := resolve(files, file)
		if slices.Contains(r.Unloaded, match) {
			status = "unloaded"
		}
		for _, l := range group {
			l.Status = status
		}
		if match != "" {
			index[match] = append(index[match], group...)
		}
	}
	for _, group := range index {
		slices.SortFunc(group, func(a, b *LineCoverage) int { return a.Line - b.Line })
	}
	visit(func(script, window string, b Block) {
		group := index[b.File]
		if len(group) == 0 {
			return
		}
		i, _ := slices.BinarySearchFunc(group, b.Line, func(l *LineCoverage, n int) int { return l.Line - n })
		for _, l := range group[i:] {
			if l.Line > b.EndLine {
				break
			}
			if !b.Hit {
				if l.Status == "unmapped" {
					l.Status = "uncovered"
				}
				continue
			}
			l.Status = "covered"
			if !slices.Contains(l.Windows, window) {
				l.Windows = append(l.Windows, window)
			}
			if r.Mode == "suite" && script == "suite" {
				for _, sc := range r.Scripts {
					if !slices.Contains(l.Scripts, sc.File) {
						l.Scripts = append(l.Scripts, sc.File)
					}
				}
			} else if !slices.Contains(l.Scripts, script) {
				l.Scripts = append(l.Scripts, script)
			}
		}
	})
}

func resolve(files map[string]bool, name string) (string, string) {
	name = path.Clean(name)
	if files[name] {
		return name, "unmapped"
	}
	match := ""
	for file := range files {
		s := path.Clean(file)
		if s == name || strings.HasSuffix(s, "/"+name) || strings.HasSuffix(name, "/"+s) {
			if match != "" {
				return "", "ambiguous"
			}
			match = file
		}
	}
	return match, "unmapped"
}

var hunk = regexp.MustCompile(`^@@ -([0-9]+)(,[0-9]+)? \+([0-9]+)(,[0-9]+)? @@`)

func additions(patch io.Reader) ([]LineCoverage, error) {
	in := bufio.NewScanner(patch)
	in.Buffer(nil, 16<<20)
	var lines []LineCoverage
	var file string
	var old, newLeft, next int
	for n := 1; in.Scan(); n++ {
		s := in.Text()
		if strings.HasPrefix(s, `\ No newline`) {
			continue
		}
		if old > 0 || newLeft > 0 {
			if s == "" {
				return nil, fmt.Errorf("diff line %d: missing prefix", n)
			}
			switch s[0] {
			case '+':
				if file == "" || next < 1 {
					return nil, fmt.Errorf("diff line %d: addition without a destination", n)
				}
				lines = append(lines, LineCoverage{File: file, Line: next})
				newLeft--
				next++
			case '-':
				old--
			case ' ':
				old--
				newLeft--
				next++
			default:
				return nil, fmt.Errorf("diff line %d: invalid hunk", n)
			}
			if old < 0 || newLeft < 0 {
				return nil, fmt.Errorf("diff line %d: inconsistent line count", n)
			}
			continue
		}
		switch {
		case strings.HasPrefix(s, "diff "), strings.HasPrefix(s, "--- "):
			file = ""
		case strings.HasPrefix(s, "+++ "):
			file, _, _ = strings.Cut(s[4:], "\t")
			if strings.HasPrefix(file, `"`) {
				var err error
				file, err = strconv.Unquote(file)
				if err != nil {
					return nil, fmt.Errorf("diff line %d: invalid path: %w", n, err)
				}
			}
			if file == "/dev/null" {
				file = ""
			}
			file = strings.TrimPrefix(file, "b/")
		case strings.HasPrefix(s, "@@"):
			m := hunk.FindStringSubmatch(s)
			if m == nil {
				return nil, fmt.Errorf("diff line %d: invalid hunk header", n)
			}
			for i, p := range []*int{&old, &next, &newLeft} {
				field := m[i+2]
				*p = 1
				if field != "" {
					v, err := strconv.ParseInt(strings.TrimPrefix(field, ","), 10, 32)
					if err != nil {
						return nil, fmt.Errorf("diff line %d: %w", n, err)
					}
					*p = int(v)
				}
			}
		}
	}
	if err := in.Err(); err != nil {
		return nil, err
	}
	if old != 0 || newLeft != 0 {
		return nil, fmt.Errorf("truncated diff hunk")
	}
	return lines, nil
}
