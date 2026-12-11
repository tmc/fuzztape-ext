package scriptemit

import (
	"bytes"
	"errors"
	"fmt"
	"regexp"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"
)

// ErrUnrepresentable is wrapped by errors from [Format] when the script
// cannot be written as a txtar archive without changing its meaning.
var ErrUnrepresentable = errors.New("scriptemit: unrepresentable script input")

// Status is the expected outcome of a command.
type Status int

const (
	// StatusPass expects the command to succeed.
	StatusPass Status = iota
	// StatusFail expects the command to fail; it is written with a "! " prefix.
	StatusFail
	// StatusMaybe accepts success or failure; it is written with a "? " prefix.
	StatusMaybe
)

// An EnvVar is an environment setting written as "env Key=Value".
type EnvVar struct {
	Key, Value string
}

// A Step is a single script command with optional expectations.
type Step struct {
	// Args is the command name followed by its arguments.
	Args []string
	// Status is the expected outcome of the command.
	Status Status
	// Stdout and Stderr, if non-empty, are the expected output. A short
	// single line is asserted with an anchored regexp; anything else is
	// stored in a fixture file named for the command and compared exactly.
	Stdout string
	Stderr string
	// NoPanic asserts that stderr does not contain a Go panic or fatal error.
	NoPanic bool
	// Comment, if non-empty, is written as a comment line before the step.
	Comment string
}

// A File is a fixture stored in the archive.
type File struct {
	Name string
	Data []byte
}

// A Script is a sequence of steps and the files they use.
type Script struct {
	// Comments are written as comment lines at the top of the script.
	Comments []string
	Env      []EnvVar
	Steps    []Step
	Files    []File
}

// Quote returns arg in the quoting syntax of rsc.io/script. Words with no
// special characters are returned unchanged; others are wrapped in single
// quotes with embedded single quotes doubled. Quoting also disables
// environment expansion, so a "$" is always literal.
//
// Quote reports false if arg cannot be written on one script line: it
// contains a newline, a carriage return, NUL, or invalid UTF-8.
func Quote(arg string) (string, bool) {
	if !utf8.ValidString(arg) || strings.ContainsAny(arg, "\n\r\x00") {
		return "", false
	}
	if arg != "" && arg != "&" && !strings.ContainsAny(arg, "' \t#$") {
		return arg, true
	}
	return "'" + strings.ReplaceAll(arg, "'", "''") + "'", true
}

// Format renders s as a txtar archive. The script is the archive comment;
// each file follows. It returns an error wrapping [ErrUnrepresentable]
// if s cannot be written exactly.
func Format(s *Script) ([]byte, error) {
	var script bytes.Buffer
	files := make(map[string]bool)
	var order []File
	addFile := func(name string, data []byte) error {
		if err := checkFile(name, data); err != nil {
			return err
		}
		if files[name] {
			return fmt.Errorf("%w: duplicate file %q", ErrUnrepresentable, name)
		}
		files[name] = true
		order = append(order, File{name, data})
		return nil
	}
	for _, f := range s.Files {
		if err := addFile(f.Name, f.Data); err != nil {
			return nil, err
		}
	}

	line := func(words ...string) {
		script.WriteString(strings.Join(words, " "))
		script.WriteByte('\n')
	}
	comment := func(c string) error {
		if !utf8.ValidString(c) || strings.ContainsAny(c, "\n\r\x00") {
			return fmt.Errorf("%w: comment %q", ErrUnrepresentable, c)
		}
		line("#", c)
		return nil
	}
	for _, c := range s.Comments {
		if err := comment(c); err != nil {
			return nil, err
		}
	}
	for _, e := range s.Env {
		if e.Key == "" || strings.Contains(e.Key, "=") {
			return nil, fmt.Errorf("%w: env key %q", ErrUnrepresentable, e.Key)
		}
		q, ok := Quote(e.Key + "=" + e.Value)
		if !ok {
			return nil, fmt.Errorf("%w: env %q", ErrUnrepresentable, e.Key)
		}
		line("env", q)
	}
	// Generated file names are claimed up front so that a collision with
	// a user file is reported against the step that needs it.
	for i, st := range s.Steps {
		if len(st.Args) == 0 {
			return nil, fmt.Errorf("%w: step %d has no command", ErrUnrepresentable, i+1)
		}
		if q, ok := Quote(st.Args[0]); !ok || q != st.Args[0] || isPrefixWord(st.Args[0]) {
			return nil, fmt.Errorf("%w: step %d command %q is not a bare word", ErrUnrepresentable, i+1, st.Args[0])
		}
		words := make([]string, len(st.Args))
		words[0] = st.Args[0]
		for j, a := range st.Args[1:] {
			q, ok := Quote(a)
			if !ok {
				return nil, fmt.Errorf("%w: step %d argument %q", ErrUnrepresentable, i+1, a)
			}
			words[j+1] = q
		}
		if st.Comment != "" {
			if err := comment(st.Comment); err != nil {
				return nil, err
			}
		}
		switch st.Status {
		case StatusPass:
		case StatusFail:
			words = append([]string{"!"}, words...)
		case StatusMaybe:
			words = append([]string{"?"}, words...)
		default:
			return nil, fmt.Errorf("%w: step %d status %d", ErrUnrepresentable, i+1, st.Status)
		}
		line(words...)
		for _, o := range []struct{ stream, data string }{{"stdout", st.Stdout}, {"stderr", st.Stderr}} {
			if o.data == "" {
				continue
			}
			if re, ok := inlineRegexp(o.data); ok {
				q, _ := Quote(re)
				line(o.stream, q)
				continue
			}
			name, err := fixtureName(st, i, o.stream, files)
			if err != nil {
				return nil, err
			}
			if err := addFile(name, []byte(o.data)); err != nil {
				return nil, err
			}
			line("cmp", o.stream, name)
		}
		if st.NoPanic {
			line("!", "stderr", "'^(panic: |fatal error: )'")
		}
	}

	out := script.Bytes()
	for _, f := range order {
		out = append(out, "-- "+f.Name+" --\n"...)
		out = append(out, f.Data...)
	}
	return out, nil
}

// isPrefixWord reports whether w would be read as a command prefix
// rather than a command name.
func isPrefixWord(w string) bool {
	return w == "!" || w == "?" || strings.HasPrefix(w, "[")
}

// checkFile reports whether a file can be stored in an archive byte for byte.
func checkFile(name string, data []byte) error {
	bad := func(why string) error {
		return fmt.Errorf("%w: file %q: %s", ErrUnrepresentable, name, why)
	}
	switch {
	case name == "":
		return bad("empty name")
	case !utf8.ValidString(name) || strings.ContainsAny(name, "\n\r\x00"):
		return bad("invalid name")
	case name != strings.TrimSpace(name):
		return bad("name has surrounding space")
	case strings.HasPrefix(name, "/") || strings.Contains(name, "\\"):
		return bad("absolute or non-slash path")
	}
	for _, elem := range strings.Split(name, "/") {
		if elem == "" || elem == "." || elem == ".." {
			return bad("unclean path")
		}
	}
	if len(data) > 0 && data[len(data)-1] != '\n' {
		return bad("data lacks trailing newline")
	}
	for _, l := range bytes.Split(data, []byte("\n")) {
		if isMarker(l) {
			return bad("data contains archive marker line")
		}
	}
	return nil
}

// isMarker reports whether l could be read as a txtar file marker line.
// It is deliberately conservative: any line of the form "-- ... --" counts.
func isMarker(l []byte) bool {
	l = bytes.TrimSuffix(l, []byte("\r"))
	return len(l) >= 6 && bytes.HasPrefix(l, []byte("-- ")) && bytes.HasSuffix(l, []byte(" --"))
}

// maxInline is the longest output asserted inline rather than in a fixture.
const maxInline = 80

// inlineRegexp returns an anchored regexp matching out if out is a short
// single line of printable text.
func inlineRegexp(out string) (string, bool) {
	l := strings.TrimSuffix(out, "\n")
	if l == "" || len(out) > maxInline || strings.Contains(l, "\n") || !utf8.ValidString(l) {
		return "", false
	}
	for _, r := range l {
		if !unicode.IsPrint(r) {
			return "", false
		}
	}
	return "^" + regexp.QuoteMeta(l) + "$", true
}

// fixtureName returns an unused file name for the output stream of step i,
// named for the step's subcommand: "list.stdout", then "list-2.stdout".
// It falls back to "stepN.stdout" if the step has no usable word.
func fixtureName(st Step, i int, stream string, used map[string]bool) (string, error) {
	base := "step" + strconv.Itoa(i+1)
	if w := roleWord(st.Args); w != "" {
		base = w
	}
	for n := 1; ; n++ {
		name := base + "." + stream
		if n > 1 {
			name = base + "-" + strconv.Itoa(n) + "." + stream
		}
		if !used[name] {
			return name, nil
		}
		if base == "step"+strconv.Itoa(i+1) {
			return "", fmt.Errorf("%w: duplicate file %q", ErrUnrepresentable, name)
		}
	}
}

// roleWord returns the subcommand of args, or its command if there is none,
// if it is a plain lowercase word.
func roleWord(args []string) string {
	for _, a := range args[min(1, len(args)-1):][:1] {
		w := strings.ToLower(a)
		if w == "" || len(w) > 24 || w[0] == '-' {
			return ""
		}
		for _, r := range w {
			if !(r >= 'a' && r <= 'z' || r >= '0' && r <= '9' || r == '-' || r == '_') {
				return ""
			}
		}
		return w
	}
	return ""
}
