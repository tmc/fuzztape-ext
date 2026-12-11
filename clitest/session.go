package clitest

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"

	"rsc.io/script"

	"github.com/tmc/fuzztape"
	"github.com/tmc/fuzztape-exp/clitest/internal/scriptemit"
	"github.com/tmc/fuzztape-exp/clitest/internal/covcounter"
)

// A Result is the outcome of one program invocation.
type Result struct {
	Exit   int // exit status; -1 if the program did not exit normally
	Stdout []byte
	Stderr []byte
	Err    error
}

// A RecStep is one recorded invocation. Stdout and Stderr have the working
// directory replaced by $WORK; HadWork reports that a replacement happened.
type RecStep struct {
	Args    []string
	Exit    int
	Stdout  []byte
	Stderr  []byte
	HadWork bool
}

// A Recording is what the sessions created under [Binaries.Record] did.
type Recording struct {
	Env   []scriptemit.EnvVar
	Files []scriptemit.File
	Steps []RecStep
	// Blocks is the union of blocks executed by the recorded steps.
	Blocks *covcounter.BitSet
	// Err is the first reason the recording cannot be written as a script.
	Err error
}

func newRecording() *Recording { return &Recording{Blocks: new(covcounter.BitSet)} }

func (r *Recording) fail(format string, args ...any) {
	if r.Err == nil {
		r.Err = fmt.Errorf("%w: %s", scriptemit.ErrUnrepresentable, fmt.Sprintf(format, args...))
	}
}

// Record runs f and returns what sessions created during f did.
// Records do not nest and f must not run concurrently with another Record.
func (b *Binaries) Record(f func()) *Recording {
	rec := newRecording()
	b.mu.Lock()
	b.rec = rec
	b.mu.Unlock()
	defer func() {
		b.mu.Lock()
		b.rec = nil
		b.mu.Unlock()
	}()
	f()
	return rec
}

// swapRec replaces the active recording with a fresh one and returns the old.
func (b *Binaries) swapRec() *Recording {
	b.mu.Lock()
	defer b.mu.Unlock()
	old := b.rec
	b.rec = newRecording()
	return old
}

// A Session is the working state of one input: a scratch directory and a
// script state over which programs run.
type Session struct {
	// Blocks is the union of blocks executed in this session.
	Blocks *covcounter.BitSet
	// ScriptFeatures holds synthetic features such as "cmd:mytool:exit=1".
	ScriptFeatures map[string]struct{}

	b         *Binaries
	rec       *Recording
	work      string
	realWork  string
	state     *script.State
	last      Result
	cmdBlocks *covcounter.BitSet
	steps     int
}

// NewSession returns a session with a fresh $WORK directory. The directory
// is removed, and the novelty the session found reported to t with
// [fuzztape.T.Target] under the labels "blocks" and "script", when t's input
// finishes.
func (b *Binaries) NewSession(t *fuzztape.T) *Session {
	work, err := os.MkdirTemp("", "scripttest-work-*")
	if err != nil {
		t.Fatalf("scripttest: %v", err)
	}
	if err := os.Mkdir(filepath.Join(work, "tmp"), 0o755); err != nil {
		t.Fatalf("scripttest: %v", err)
	}
	s := &Session{
		Blocks:         new(covcounter.BitSet),
		ScriptFeatures: make(map[string]struct{}),
		b:              b,
		work:           work,
	}
	if real, err := filepath.EvalSymlinks(work); err == nil {
		s.realWork = real
	}
	env := []string{
		"PATH=" + os.Getenv("PATH"),
		"HOME=" + work,
		"WORK=" + work,
		"TMPDIR=" + filepath.Join(work, "tmp"),
	}
	ctx, cancel := context.WithCancel(context.Background())
	st, err := script.NewState(ctx, work, env)
	if err != nil {
		cancel()
		os.RemoveAll(work)
		t.Fatalf("scripttest: %v", err)
	}
	s.state = st
	b.mu.Lock()
	s.rec = b.rec
	b.sessions[st] = s
	b.mu.Unlock()
	t.Cleanup(func() {
		st.CloseAndWait(io.Discard)
		cancel()
		os.RemoveAll(work)
		b.mu.Lock()
		delete(b.sessions, st)
		newBlocks := s.Blocks.Diff(b.seen)
		b.seen.Union(s.Blocks)
		newScript := 0
		for f := range s.ScriptFeatures {
			if !b.seenFeat[f] {
				b.seenFeat[f] = true
				newScript++
			}
		}
		b.mu.Unlock()
		t.Target(float64(newBlocks), "blocks")
		t.Target(float64(newScript), "script")
	})
	return s
}

// Dir returns the session's working directory, $WORK.
func (s *Session) Dir() string { return s.work }

// Run runs the installed program or standard script command name with args
// in $WORK.
func (s *Session) Run(name string, args ...string) Result {
	cmd, ok := s.b.getEngine().Cmds[name]
	if !ok {
		s.last = Result{Exit: -1, Err: fmt.Errorf("scripttest: unknown command %q", name)}
		return s.last
	}
	s.cmdBlocks = nil
	var r Result
	wait, err := cmd.Run(s.state, args...)
	if err == nil && wait != nil {
		var stdout, stderr string
		stdout, stderr, err = wait(s.state)
		r.Stdout, r.Stderr = []byte(stdout), []byte(stderr)
	}
	r.Err = err
	r.Exit = exitCode(err)
	s.last = r
	s.b.mu.Lock()
	s.ScriptFeatures[fmt.Sprintf("cmd:%s:exit=%d", name, r.Exit)] = struct{}{}
	s.b.mu.Unlock()
	s.record(name, args, r)
	return r
}

func exitCode(err error) int {
	if err == nil {
		return 0
	}
	var ee *exec.ExitError
	if errors.As(err, &ee) {
		return ee.ExitCode()
	}
	return -1
}

func (s *Session) record(name string, args []string, r Result) {
	if s.rec == nil {
		return
	}
	s.b.mu.Lock()
	defer s.b.mu.Unlock()
	st := RecStep{Args: append([]string{name}, args...), Exit: r.Exit}
	for _, a := range args {
		if s.hasWork(a) {
			s.rec.fail("argument %q names $WORK", a)
		}
	}
	st.Stdout, st.HadWork = s.normalize(r.Stdout)
	var had bool
	st.Stderr, had = s.normalize(r.Stderr)
	st.HadWork = st.HadWork || had
	s.rec.Steps = append(s.rec.Steps, st)
	s.steps++
}

func (s *Session) hasWork(a string) bool {
	return strings.Contains(a, s.work) || (s.realWork != "" && strings.Contains(a, s.realWork))
}

func (s *Session) normalize(b []byte) ([]byte, bool) {
	str := string(b)
	out := str
	if s.realWork != "" {
		out = strings.ReplaceAll(out, s.realWork, "$WORK")
	}
	out = strings.ReplaceAll(out, s.work, "$WORK")
	return []byte(out), out != str
}

// WriteFile writes data to rel under $WORK and records it as a script file.
// A txtar script extracts all its files before its first command, so a file
// written after the first [Session.Run] cannot be emitted: [Emit] then
// returns an error wrapping [scriptemit.ErrUnrepresentable]. Call WriteFile
// before the first Run if the tape will be emitted.
func (s *Session) WriteFile(rel string, data []byte) {
	if !filepath.IsLocal(rel) {
		s.noteFail("file %q is not a local path", rel)
		return
	}
	path := filepath.Join(s.work, rel)
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		s.noteFail("%v", err)
		return
	}
	if err := os.WriteFile(path, data, 0o644); err != nil {
		s.noteFail("%v", err)
		return
	}
	if s.rec == nil {
		return
	}
	s.b.mu.Lock()
	defer s.b.mu.Unlock()
	name := filepath.ToSlash(rel)
	if s.steps > 0 {
		s.rec.fail("file %q written after a command ran", name)
		return
	}
	for _, f := range s.rec.Files {
		if f.Name == name {
			s.rec.fail("file %q written twice", name)
			return
		}
	}
	s.rec.Files = append(s.rec.Files, scriptemit.File{Name: name, Data: append([]byte(nil), data...)})
}

// Setenv sets an environment variable for later runs and records it.
// An environment variable set after the first run cannot be emitted.
func (s *Session) Setenv(k, v string) {
	if err := s.state.Setenv(k, v); err != nil {
		s.noteFail("%v", err)
		return
	}
	if s.rec == nil {
		return
	}
	s.b.mu.Lock()
	defer s.b.mu.Unlock()
	if s.steps > 0 {
		s.rec.fail("env %s set after a command ran", k)
		return
	}
	for i, e := range s.rec.Env {
		if e.Key == k {
			s.rec.Env[i].Value = v
			return
		}
	}
	s.rec.Env = append(s.rec.Env, scriptemit.EnvVar{Key: k, Value: v})
}

func (s *Session) noteFail(format string, args ...any) {
	if s.rec == nil {
		return
	}
	s.b.mu.Lock()
	defer s.b.mu.Unlock()
	s.rec.fail(format, args...)
}

// Last returns the result of the most recent Run.
func (s *Session) Last() Result { return s.last }
