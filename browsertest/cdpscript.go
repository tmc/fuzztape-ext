package browsertest

import (
	"fmt"
	"os"
	"sort"
	"strings"
)

// ScriptStep is one command in an exported cdpscripttest .txt archive.
// Canonical cdpscripttest commands are hyphenated (navigate, wait-visible,
// click, send-keys, eval, text, stdout).
type ScriptStep struct {
	// Comment is an optional line emitted as "# <Comment>" above the command.
	Comment string
	// Negate prefixes the command with "! " (expect non-zero exit).
	Negate bool
	// Cmd is the cdpscripttest command name (e.g. "navigate", "click", "text").
	Cmd string
	// Args are the command arguments, quoted in rsc.io/script syntax.
	Args []string
}

// CDPScriptOptions configures ExportCDPScript output.
type CDPScriptOptions struct {
	// Title is emitted as the first header comment if non-empty.
	Title string
	// Seed is recorded as a header comment when non-zero.
	Seed uint64
	// Replay is an optional fuzztape replay command or ft1_ token recorded as
	// a header comment for cross-referencing the original fuzz run.
	Replay string
	// Assert holds post-replay assertion steps (for example text + stdout)
	// appended after the recorded action steps.
	Assert []ScriptStep
	// Files holds optional txtar file sections ("-- name --") appended after
	// the script body, in sorted key order.
	Files map[string][]byte
}

// ExportCDPScript formats a shrunk browser trace as a standalone cdpscripttest
// (rsc.io/script txtar) reproducer with no fuzztape import.
func ExportCDPScript(opts CDPScriptOptions, steps []ScriptStep) string {
	var b strings.Builder
	if opts.Title != "" {
		fmt.Fprintf(&b, "# %s\n", singleLine(opts.Title))
	}
	if opts.Seed != 0 {
		fmt.Fprintf(&b, "# seed: %d\n", opts.Seed)
	}
	if opts.Replay != "" {
		fmt.Fprintf(&b, "# replay: %s\n", singleLine(opts.Replay))
	}
	if b.Len() > 0 {
		b.WriteByte('\n')
	}

	writeSteps(&b, steps)
	if len(opts.Assert) > 0 {
		if len(steps) > 0 {
			b.WriteByte('\n')
		}
		writeSteps(&b, opts.Assert)
	}

	if len(opts.Files) > 0 {
		names := make([]string, 0, len(opts.Files))
		for name := range opts.Files {
			names = append(names, name)
		}
		sort.Strings(names)
		for _, name := range names {
			fmt.Fprintf(&b, "\n-- %s --\n", name)
			data := opts.Files[name]
			b.Write(data)
			if len(data) > 0 && data[len(data)-1] != '\n' {
				b.WriteByte('\n')
			}
		}
	}
	return b.String()
}

// WriteCDPScriptFile writes ExportCDPScript(opts, steps) to path.
func WriteCDPScriptFile(path string, opts CDPScriptOptions, steps []ScriptStep) error {
	src := ExportCDPScript(opts, steps)
	if err := os.WriteFile(path, []byte(src), 0o644); err != nil {
		return fmt.Errorf("browser: write cdpscript %s: %w", path, err)
	}
	return nil
}

func writeSteps(b *strings.Builder, steps []ScriptStep) {
	for _, st := range steps {
		if st.Comment != "" {
			for _, line := range strings.Split(strings.TrimRight(st.Comment, "\n"), "\n") {
				fmt.Fprintf(b, "# %s\n", line)
			}
		}
		if st.Cmd == "" {
			continue
		}
		if st.Negate {
			b.WriteString("! ")
		}
		b.WriteString(st.Cmd)
		for _, arg := range st.Args {
			b.WriteByte(' ')
			b.WriteString(quoteScriptArg(arg))
		}
		b.WriteByte('\n')
	}
}

// quoteScriptArg quotes s for rsc.io/script (single-quoted with doubled
// single quotes for embedded apostrophes). Bare tokens without whitespace or
// shell metacharacters are left unquoted for readability.
func quoteScriptArg(s string) string {
	if s == "" {
		return "''"
	}
	needsQuote := false
	for i := 0; i < len(s); i++ {
		c := s[i]
		if c <= ' ' || c == '\'' || c == '"' || c == '#' || c == ';' || c == '&' || c == '|' || c == '<' || c == '>' || c == '(' || c == ')' || c == '\\' || c == '`' {
			needsQuote = true
			break
		}
	}
	if !needsQuote {
		return s
	}
	return "'" + strings.ReplaceAll(s, "'", "''") + "'"
}

func singleLine(s string) string {
	return strings.ReplaceAll(strings.TrimSpace(s), "\n", " ")
}
