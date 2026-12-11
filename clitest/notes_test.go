package clitest

import (
	"bytes"
	"context"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"

	rscscripttest "rsc.io/script/scripttest"

	"github.com/tmc/fuzztape"
)

func TestRecordNotesCapturedInExec(t *testing.T) {
	m := fuzztape.Machine[int]{
		Init: func(ft *fuzztape.T) int {
			ft.Logf("init should not be attached to an op")
			ft.Cleanup(func() {
				ft.Logf("cleanup should not be attached to an op")
			})
			return 0
		},
		Ops: []fuzztape.Op[int]{
			{
				Name: "add",
				Apply: func(ft *fuzztape.T, _ int) {
					ft.RecordArgs("key=foo\ncount=3")
				},
			},
			{
				Name:  "noop",
				Apply: func(_ *fuzztape.T, _ int) {},
			},
		},
		Check: func(ft *fuzztape.T, _ int) {
			ft.Logf("check should not be attached to an op")
		},
		MaxOps: 2,
	}

	var tape []byte
	for a := range 4 {
		for b := range 4 {
			cand := []byte{byte(a), byte(b)}
			res := m.Exec(cand)
			if len(res.Records) == 2 && res.Records[0].Name == "add" && res.Records[1].Name == "noop" {
				tape = cand
				break
			}
		}
		if tape != nil {
			break
		}
	}
	if tape == nil {
		t.Fatal("failed to find tape running add then noop")
	}

	res := m.Exec(tape)
	if res.Failure != nil {
		t.Fatalf("Exec failed: %v", res.Failure)
	}
	if len(res.Records) != 2 {
		t.Fatalf("Records = %d, want 2", len(res.Records))
	}
	wantArgs := "key=foo\ncount=3"
	if res.Records[0].Args != wantArgs {
		t.Errorf("Records[0].Args = %q, want %q", res.Records[0].Args, wantArgs)
	}
	if res.Records[1].Args != "" {
		t.Errorf("Records[1].Args = %q, want empty", res.Records[1].Args)
	}

	// Verify FormatStepComment formatting, $WORK normalization, and no-date cleanup.
	workDir := filepath.Join(t.TempDir(), "work")
	got := FormatStepComment(fuzztape.Record{
		Name: "add",
		Args: strings.Join([]string{"key=foo", "path=" + filepath.Join(workDir, "items.txt"), "at 2026-12-06T08:45:54Z", "count=3"}, "\n"),
	}, workDir)
	want := "add: key=foo, path=$WORK/items.txt, at, count=3"
	if got != want {
		t.Errorf("FormatStepComment = %q, want %q", got, want)
	}
	if gotPlain := FormatStepComment(fuzztape.Record{Name: "noop"}, workDir); gotPlain != "noop" {
		t.Errorf("FormatStepComment(no notes) = %q, want %q", gotPlain, "noop")
	}
}

func TestNotesHeaderStepCommentsAndOutputForms(t *testing.T) {
	b := buildFixture(t)
	var lastWork string
	m := fuzztape.Machine[*Session]{
		Init: func(ft *fuzztape.T) *Session {
			s := b.NewSession(ft)
			lastWork = s.Dir()
			s.WriteFile("items.txt", []byte("x\ny\n"))
			return s
		},
		Ops: []fuzztape.Op[*Session]{
			{
				Name: "add",
				Apply: func(ft *fuzztape.T, s *Session) {
					ft.RecordArgs("key=foo\ncount=3")
					s.Run("mycli", "add", "1", "2")
				},
			},
			{
				Name: "list",
				Apply: func(ft *fuzztape.T, s *Session) {
					ft.RecordArgs("file=" + filepath.Join(s.Dir(), "items.txt"))
					s.Run("mycli", "list")
				},
			},
			{
				Name: "fail",
				Apply: func(ft *fuzztape.T, s *Session) {
					ft.RecordArgs("expected exit=3")
					s.Run("mycli", "fail")
				},
			},
		},
		MaxOps: 3,
	}

	tape := findTape(t, m, "add", "list", "fail")
	raw, err := Emit(m, b, tape)
	if err != nil {
		t.Fatalf("Emit: %v", err)
	}
	res := m.Exec(tape)
	if res.Failure != nil {
		t.Fatalf("Exec: %v", res.Failure)
	}

	annotated := AnnotateScript(raw, res.Records, lastWork)
	// AnnotateScript must be idempotent.
	if again := AnnotateScript(annotated, res.Records, lastWork); !bytes.Equal(again, annotated) {
		t.Errorf("AnnotateScript is not idempotent:\nfirst:\n%s\nsecond:\n%s", annotated, again)
	}

	s := string(annotated)
	for _, want := range []string{
		"# " + GeneratedHeader + "\n",
		"# Shows: add, list, fail (3 steps)\n",
		"# Regenerate: " + defaultRegenerate + "\n",
		"# " + CharacterizationNote + "\n",
		"# add: key=foo, count=3\nmycli add 1 2\nstdout '^3$'\n",
		"# list: file=$WORK/items.txt\nmycli list\ncmp stdout list.stdout\n",
		"# fail: expected exit=3\n! mycli fail\nstderr '^failing$'\n",
		"-- list.stdout --\nfew items\n- x\n- y\n",
	} {
		if !strings.Contains(s, want) {
			t.Errorf("annotated script missing %q:\n%s", want, s)
		}
	}
	scriptPart := strings.Split(s, "-- ")[0]
	if regexp.MustCompile(`\b(19|20)\d\d\b|\d\d:\d\d`).MatchString(scriptPart) {
		t.Errorf("annotated script contains a date or time:\n%s", scriptPart)
	}
	if strings.Contains(s, lastWork) {
		t.Errorf("annotated script leaked raw $WORK path %q:\n%s", lastWork, s)
	}

	dir := t.TempDir()
	path := filepath.Join(dir, "notes.txt")
	if err := os.WriteFile(path, annotated, 0o644); err != nil {
		t.Fatal(err)
	}
	env := []string{"PATH=" + os.Getenv("PATH")}
	rscscripttest.Test(t, context.Background(), b.StockEngine(), env, path)
}

func TestRegenSummaryUnchangedRewritten(t *testing.T) {
	b := buildFixture(t)
	m := fuzztape.Machine[*Session]{
		Init: func(ft *fuzztape.T) *Session {
			s := b.NewSession(ft)
			if ft.IntN(2) == 0 {
				s.WriteFile("items.txt", []byte("x\ny\n"))
			}
			return s
		},
		Ops: []fuzztape.Op[*Session]{
			{
				Name: "add",
				Apply: func(ft *fuzztape.T, s *Session) {
					ft.RecordArgs("op=add")
					s.Run("mycli", "add", "1", "2")
				},
			},
			{
				Name: "list",
				Apply: func(ft *fuzztape.T, s *Session) {
					ft.RecordArgs("dir=" + s.Dir())
					s.Run("mycli", "list")
				},
			},
			{
				Name: "version",
				Apply: func(ft *fuzztape.T, s *Session) {
					ft.RecordArgs("op=version")
					s.Run("mycli", "version")
				},
			},
		},
		MaxOps: 4,
	}

	dir := t.TempDir()
	var logs1 []string
	opts1 := SynthOptions{
		Seed:  7,
		Cases: 40,
		Dir:   dir,
		Write: true,
		Logf: func(format string, args ...any) {
			msg := fmt.Sprintf(format, args...)
			logs1 = append(logs1, msg)
			t.Logf("%s", msg)
		},
	}
	suite1, err := Synthesize(m, b, opts1)
	if err != nil {
		t.Fatalf("first Synthesize: %v", err)
	}
	n := len(suite1.Scripts)
	if n == 0 {
		t.Fatal("first Synthesize produced 0 scripts")
	}
	want1 := fmt.Sprintf("0 unchanged, %d rewritten", n)
	if got := suite1.RegenSummary(); got != want1 {
		t.Errorf("first RegenSummary() = %q, want %q", got, want1)
	}
	if len(logs1) != 1 || logs1[0] != want1 {
		t.Errorf("first Logf = %q, want [%q]", logs1, want1)
	}
	for _, sc := range suite1.Scripts {
		s := string(sc.Text)
		if !strings.Contains(s, "# "+CharacterizationNote+"\n") {
			t.Errorf("%s: missing CharacterizationNote:\n%s", sc.Name, s)
		}
		if regexp.MustCompile(`\b(19|20)\d\d\b|\d\d:\d\d`).MatchString(strings.Split(s, "-- ")[0]) {
			t.Errorf("%s: contains date or time:\n%s", sc.Name, s)
		}
	}

	// Wind back all mtimes in gen/ so any rewrite on the second run is detectable.
	genDir := filepath.Join(dir, "gen")
	entries, err := os.ReadDir(genDir)
	if err != nil {
		t.Fatal(err)
	}
	past := time.Now().Add(-time.Hour).Truncate(time.Second)
	for _, e := range entries {
		p := filepath.Join(genDir, e.Name())
		if err := os.Chtimes(p, past, past); err != nil {
			t.Fatal(err)
		}
	}

	var logs2 []string
	opts2 := opts1
	opts2.Logf = func(format string, args ...any) {
		msg := fmt.Sprintf(format, args...)
		logs2 = append(logs2, msg)
		t.Logf("%s", msg)
	}
	suite2, err := Synthesize(m, b, opts2)
	if err != nil {
		t.Fatalf("second Synthesize: %v", err)
	}
	want2 := fmt.Sprintf("%d unchanged, 0 rewritten", n)
	if got := suite2.RegenSummary(); got != want2 {
		t.Errorf("second RegenSummary() = %q, want %q", got, want2)
	}
	if len(logs2) != 1 || logs2[0] != want2 {
		t.Errorf("second Logf = %q, want [%q]", logs2, want2)
	}
	for _, e := range entries {
		p := filepath.Join(genDir, e.Name())
		fi, err := os.Stat(p)
		if err != nil {
			t.Fatal(err)
		}
		if !fi.ModTime().Equal(past) {
			t.Errorf("%s was touched on unchanged regen: mtime %v, want %v", e.Name(), fi.ModTime(), past)
		}
	}
}
