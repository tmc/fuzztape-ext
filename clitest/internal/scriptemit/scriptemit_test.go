package scriptemit

import (
	"errors"
	"reflect"
	"regexp"
	"strings"
	"testing"
)

func TestQuote(t *testing.T) {
	tests := []struct {
		in   string
		want string
		ok   bool
	}{
		{"abc", "abc", true},
		{"a/b-c.d=e", "a/b-c.d=e", true},
		{"", "''", true},
		{"a b", "'a b'", true},
		{"it's", "'it''s'", true},
		{"'", "''''", true},
		{"$WORK/x", "'$WORK/x'", true},
		{"a#b", "'a#b'", true},
		{"&", "'&'", true},
		{"a\tb", "'a\tb'", true},
		{"héllo", "héllo", true},
		{"a\nb", "", false},
		{"a\rb", "", false},
		{"a\x00b", "", false},
		{"a\xffb", "", false},
	}
	for _, tt := range tests {
		got, ok := Quote(tt.in)
		if got != tt.want || ok != tt.ok {
			t.Errorf("Quote(%q) = %q, %v; want %q, %v", tt.in, got, ok, tt.want, tt.ok)
		}
	}
}

func TestFormat(t *testing.T) {
	tests := []struct {
		name string
		s    Script
		want string
	}{
		{"empty", Script{}, ""},
		{"comments env", Script{
			Comments: []string{"hello", "world"},
			Env:      []EnvVar{{"A", "b c"}, {"X", ""}},
		}, "# hello\n# world\nenv 'A=b c'\nenv X=\n"},
		{"pass fail maybe", Script{Steps: []Step{
			{Args: []string{"mycli", "add", "x"}},
			{Args: []string{"exec", "mycli", "bad arg"}, Status: StatusFail, Comment: "boom"},
			{Args: []string{"mycli"}, Status: StatusMaybe},
		}}, "mycli add x\n# boom\n! exec mycli 'bad arg'\n? mycli\n"},
		{"expectations", Script{Steps: []Step{
			{Args: []string{"mycli"}, Stdout: "out\n", Stderr: "err\n", NoPanic: true},
		}}, "mycli\nstdout '^out$'\nstderr '^err$'\n" +
			"! stderr '^(panic: |fatal error: )'\n"},
		{"inline escapes", Script{Steps: []Step{
			{Args: []string{"mycli", "v"}, Stdout: "v1.0 (a+b) $x\n"},
		}}, "mycli v\nstdout '^v1\\.0 \\(a\\+b\\) \\$x$'\n"},
		{"role fixtures", Script{Steps: []Step{
			{Args: []string{"mycli", "list"}, Stdout: "a\nb\n"},
			{Args: []string{"mycli", "list"}, Stdout: "c\nd\n", Stderr: "e\nf\n"},
			{Args: []string{"mycli", "Add!"}, Stdout: strings.Repeat("x", 90) + "\n"},
			{Args: []string{"mycli"}, Stdout: "g\nh\n"},
		}}, "mycli list\ncmp stdout list.stdout\n" +
			"mycli list\ncmp stdout list-2.stdout\ncmp stderr list.stderr\n" +
			"mycli Add!\ncmp stdout step3.stdout\n" +
			"mycli\ncmp stdout mycli.stdout\n" +
			"-- list.stdout --\na\nb\n-- list-2.stdout --\nc\nd\n-- list.stderr --\ne\nf\n" +
			"-- step3.stdout --\n" + strings.Repeat("x", 90) + "\n-- mycli.stdout --\ng\nh\n"},
		{"role collides with file", Script{
			Steps: []Step{{Args: []string{"mycli", "list"}, Stdout: "a\nb\n"}},
			Files: []File{{"list.stdout", []byte("u\n")}},
		}, "mycli list\ncmp stdout list-2.stdout\n-- list.stdout --\nu\n-- list-2.stdout --\na\nb\n"},
		{"files", Script{
			Steps: []Step{{Args: []string{"cat", "a/b.txt"}}},
			Files: []File{{"a/b.txt", []byte("x\n")}, {"empty", nil}},
		}, "cat a/b.txt\n-- a/b.txt --\nx\n-- empty --\n"},
	}
	for _, tt := range tests {
		got, err := Format(&tt.s)
		if err != nil || string(got) != tt.want {
			t.Errorf("%s: Format = %q, %v; want %q", tt.name, got, err, tt.want)
		}
	}
}

func TestFormatUnrepresentable(t *testing.T) {
	step := func(args ...string) []Step { return []Step{{Args: args}} }
	file := func(name, data string) []File { return []File{{name, []byte(data)}} }
	tests := []struct {
		name string
		s    Script
	}{
		{"newline arg", Script{Steps: step("c", "a\nb")}},
		{"nul arg", Script{Steps: step("c", "a\x00")}},
		{"invalid utf8", Script{Steps: step("c", "\xff")}},
		{"no command", Script{Steps: step()}},
		{"quoted command", Script{Steps: step("a b")}},
		{"prefix command", Script{Steps: step("!")}},
		{"cond command", Script{Steps: step("[x]")}},
		{"bad status", Script{Steps: []Step{{Args: []string{"c"}, Status: 9}}}},
		{"comment newline", Script{Comments: []string{"a\nb"}}},
		{"step comment newline", Script{Steps: []Step{{Args: []string{"c"}, Comment: "a\nb"}}}},
		{"env newline", Script{Env: []EnvVar{{"A", "x\ny"}}}},
		{"env empty key", Script{Env: []EnvVar{{"", "x"}}}},
		{"env eq key", Script{Env: []EnvVar{{"A=B", "x"}}}},
		{"marker collision", Script{Files: file("a", "x\n-- b --\n")}},
		{"marker with cr", Script{Files: file("a", "-- b --\r\n")}},
		{"blank marker", Script{Files: file("a", "--   --\n")}},
		{"no trailing newline", Script{Files: file("a", "x")}},
		{"empty name", Script{Files: file("", "x\n")}},
		{"absolute", Script{Files: file("/etc/x", "x\n")}},
		{"dotdot", Script{Files: file("../x", "x\n")}},
		{"dotdot mid", Script{Files: file("a/../x", "x\n")}},
		{"dot", Script{Files: file("./x", "x\n")}},
		{"trailing slash", Script{Files: file("a/", "x\n")}},
		{"backslash", Script{Files: file(`a\b`, "x\n")}},
		{"space name", Script{Files: file(" a", "x\n")}},
		{"duplicate", Script{Files: []File{{"a", nil}, {"a", nil}}}},
		{"generated collision", Script{
			Steps: []Step{{Args: []string{"-"}, Stdout: "x\ny\n"}},
			Files: file("step1.stdout", "y\n"),
		}},
		{"stdout no newline", Script{Steps: []Step{{Args: []string{"c"}, Stdout: "x\ny"}}}},
		{"stdout marker", Script{Steps: []Step{{Args: []string{"c"}, Stderr: "x\n-- a --\n"}}}},
	}
	for _, tt := range tests {
		got, err := Format(&tt.s)
		if !errors.Is(err, ErrUnrepresentable) || got != nil {
			t.Errorf("%s: Format = %q, %v; want ErrUnrepresentable", tt.name, got, err)
		}
	}
}

// parseArchive splits a txtar archive into its comment and files.
func parseArchive(data string) (comment string, files map[string]string) {
	files = make(map[string]string)
	var name string
	var buf strings.Builder
	flush := func() {
		if name == "" {
			comment = buf.String()
		} else {
			files[name] = buf.String()
		}
		buf.Reset()
	}
	for _, l := range strings.SplitAfter(data, "\n") {
		t := strings.TrimSuffix(l, "\n")
		if strings.HasPrefix(t, "-- ") && strings.HasSuffix(t, " --") && len(t) >= 6 {
			flush()
			name = strings.TrimSpace(t[3 : len(t)-3])
			continue
		}
		buf.WriteString(l)
	}
	flush()
	return
}

// parseLine splits a script line as rsc.io/script does: whitespace
// separates words, single quotes group text and ” is a literal quote.
// Unquoted # starts a comment. It returns nil for blank lines.
func parseLine(line string) ([]string, error) {
	var args []string
	var cur strings.Builder
	have, quoted := false, false
	for i := 0; i <= len(line); i++ {
		if !quoted && (i == len(line) || strings.IndexByte(" \t\r\n#", line[i]) >= 0) {
			if have {
				args = append(args, cur.String())
				cur.Reset()
				have = false
			}
			if i == len(line) || line[i] == '#' {
				break
			}
			continue
		}
		if i == len(line) {
			return nil, errors.New("unterminated quote")
		}
		c := line[i]
		switch {
		case c == '\'' && !quoted:
			quoted, have = true, true
		case c == '\'' && i+1 < len(line) && line[i+1] == '\'':
			cur.WriteByte('\'')
			i++
		case c == '\'':
			quoted = false
		default:
			cur.WriteByte(c)
			have = true
		}
	}
	return args, nil
}

func TestParseRoundTrip(t *testing.T) {
	s := &Script{
		Comments: []string{"c"},
		Env:      []EnvVar{{"K", "v 'w' #x"}},
		Steps: []Step{
			{Args: []string{"mycli", "", "a b", "it's", "$WORK", "#", "&"}, Status: StatusFail},
		},
		Files: []File{{"f", []byte("data\n")}},
	}
	out, err := Format(s)
	if err != nil {
		t.Fatal(err)
	}
	comment, files := parseArchive(string(out))
	if !reflect.DeepEqual(files, map[string]string{"f": "data\n"}) {
		t.Errorf("files = %q", files)
	}
	var got [][]string
	for _, l := range strings.Split(comment, "\n") {
		args, err := parseLine(l)
		if err != nil {
			t.Fatal(err)
		}
		if args != nil {
			got = append(got, args)
		}
	}
	want := [][]string{
		{"env", "K=v 'w' #x"},
		{"!", "mycli", "", "a b", "it's", "$WORK", "#", "&"},
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("got %q, want %q", got, want)
	}
}

func FuzzFormatRoundTrip(f *testing.F) {
	f.Add("mycli", "a b", "it's", "x\n", "name", "ok\n")
	f.Add("exec", "", "$X#", "-- a --\n", "a/b", "a\nb\n")
	f.Add("c", "\n", "\xff", "y", "../z", "(a+b)")
	f.Fuzz(func(t *testing.T, cmd, a1, a2, data, name, out string) {
		s := &Script{
			Steps: []Step{{Args: []string{cmd, a1, a2}, Status: StatusMaybe, Stdout: out}},
			Files: []File{{name, []byte(data)}},
		}
		arch, err := Format(s)
		if err != nil {
			if !errors.Is(err, ErrUnrepresentable) || arch != nil {
				t.Fatalf("Format = %q, %v", arch, err)
			}
			return
		}
		comment, files := parseArchive(string(arch))
		if got, ok := files[name]; !ok || got != data {
			t.Fatalf("files = %q, want %q: %q", files, name, data)
		}
		lines := strings.Split(strings.TrimSuffix(comment, "\n"), "\n")
		wantLines := 1
		if out != "" {
			wantLines = 2
		}
		if len(lines) != wantLines {
			t.Fatalf("script lines = %q", lines)
		}
		args, err := parseLine(lines[0])
		if err != nil {
			t.Fatal(err)
		}
		want := []string{"?", cmd, a1, a2}
		if !reflect.DeepEqual(args, want) {
			t.Fatalf("parsed %q, want %q (line %q)", args, want, lines[0])
		}
		if out == "" {
			return
		}
		exp, err := parseLine(lines[1])
		if err != nil {
			t.Fatal(err)
		}
		switch {
		case len(exp) == 2 && exp[0] == "stdout":
			re, err := regexp.Compile(exp[1])
			if err != nil || !re.MatchString(strings.TrimSuffix(out, "\n")) || len(out) > 80 {
				t.Fatalf("inline %q does not match %q (%v)", exp[1], out, err)
			}
		case len(exp) == 3 && exp[0] == "cmp" && exp[1] == "stdout":
			if got, ok := files[exp[2]]; !ok || got != out {
				t.Fatalf("fixture %q = %q, want %q", exp[2], got, out)
			}
		default:
			t.Fatalf("expectation line %q", lines[1])
		}
	})
}
