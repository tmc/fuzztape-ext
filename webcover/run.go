package webcover

import (
	"bufio"
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/chromedp/chromedp"
	"github.com/tmc/cdp/cdpscripttest"
	"golang.org/x/tools/txtar"
	"rsc.io/script"
)

// Options specifies the covered server executable, optional browser path,
// new output directory, optional local JS build tree and backend granularity.
// Mode is step (default), script or suite. Observe runs after each measured step.
type Options struct {
	Server, Browser, Dir, Assets, Mode string
	Observe                            func(*Step)
}

type execution struct {
	*Report
	server       *server
	root, assets string
	loaded       map[string]bool
	pages        []*page
	seen         map[string]bool
	observe      func(*Step)
}

func (x *execution) warn(msg string) {
	if !slices.Contains(x.Warnings, msg) {
		x.Warnings = append(x.Warnings, msg)
	}
}

// Run executes trusted cdpscripttest archives and writes report.json and
// coverage pods. It returns a partial report on a script failure. Supply
// a deadline on ctx to bound browser and server startup and execution.
func Run(ctx context.Context, o Options, files ...string) (*Report, error) {
	if len(files) == 0 || o.Dir == "" || o.Server == "" {
		return nil, errors.New("server, output directory and scripts required")
	}
	if o.Mode == "" {
		o.Mode = "step"
	}
	if o.Mode != "step" && o.Mode != "script" && o.Mode != "suite" {
		return nil, fmt.Errorf("unknown mode %q", o.Mode)
	}
	root, err := filepath.Abs(o.Dir)
	if err != nil {
		return nil, err
	}
	serverPath, err := filepath.Abs(o.Server)
	if err != nil {
		return nil, err
	}
	bin, err := os.ReadFile(serverPath)
	if err != nil {
		return nil, err
	}
	if err := os.Mkdir(root, 0700); err != nil {
		return nil, err
	}
	r := &Report{Run: filepath.Base(root), Build: fmt.Sprintf("%x", sha256.Sum256(bin)), Mode: o.Mode}
	x := &execution{Report: r, root: root, assets: o.Assets, loaded: map[string]bool{}, observe: o.Observe}
	opts := slices.Clone(chromedp.DefaultExecAllocatorOptions[:])
	if o.Browser != "" {
		opts = append(opts, chromedp.ExecPath(o.Browser))
	}
	alloc, cancel := chromedp.NewExecAllocator(ctx, opts...)
	defer cancel()
	var result error
	for i, file := range files {
		if x.server == nil {
			x.server, err = startServer(ctx, serverPath)
			if err != nil {
				return r, err
			}
		}
		sc := &Script{File: file}
		r.Scripts = append(r.Scripts, sc)
		err = x.execute(alloc, sc, i)
		if o.Mode == "script" || o.Mode == "suite" && i == len(files)-1 {
			label := file
			if o.Mode == "suite" {
				label = "suite"
			}
			step := Step{Command: label, Status: "aggregate"}
			if e := x.server.snapshot(root, fmt.Sprintf("backend-%d", i), &step); e != nil {
				err = errors.Join(err, e)
			} else {
				r.Backend = append(r.Backend, step)
			}
		}
		if o.Mode != "suite" || i == len(files)-1 {
			err = errors.Join(err, x.server.close())
			x.server = nil
		}
		if err != nil {
			sc.Error = err.Error()
			result = errors.Join(result, fmt.Errorf("%s: %w", file, err))
		}
	}
	if o.Assets != "" {
		err := fs.WalkDir(os.DirFS(o.Assets), ".", func(path string, d fs.DirEntry, err error) error {
			if err != nil {
				return err
			}
			if !d.IsDir() && (strings.HasSuffix(path, ".js") || strings.HasSuffix(path, ".mjs")) && !x.loaded[path] {
				r.Unloaded = append(r.Unloaded, path)
			}
			return nil
		})
		result = errors.Join(result, err)
	}
	data, err := json.MarshalIndent(r, "", "  ")
	if err == nil {
		err = os.WriteFile(filepath.Join(root, "report.json"), data, 0600)
	}
	return r, errors.Join(result, err)
}

func (x *execution) execute(alloc context.Context, sc *Script, index int) error {
	a, err := txtar.ParseFile(sc.File)
	if err != nil {
		return err
	}
	work, err := os.MkdirTemp("", "webcover-")
	if err != nil {
		return err
	}
	defer os.RemoveAll(work)
	ctx, cancel := chromedp.NewContext(alloc)
	defer cancel()
	dir := fmt.Sprintf("script-%03d", index)
	state, err := cdpscripttest.NewStateWithArtifactDir(ctx, work, x.server.url, filepath.Join(x.root, dir), nil)
	if err != nil {
		return err
	}
	if err := state.ExtractFiles(a); err != nil {
		return err
	}
	main, err := startPage(ctx, "page")
	if err != nil {
		return err
	}
	x.pages = []*page{main}
	x.seen = map[string]bool{}
	engine := cdpscripttest.NewCLIEngine()
	engine.Cmds["wait-js"] = script.Command(script.CmdUsage{Summary: "wait for a JS predicate"}, func(_ *script.State, args ...string) (script.WaitFunc, error) {
		if len(args) == 0 {
			return nil, script.ErrUsage
		}
		// Evaluate predicates in the page world so they can read application globals.
		wait, cancel := context.WithTimeout(ctx, 5*time.Second)
		defer cancel()
		check := chromedp.Evaluate[bool]("Boolean(" + strings.Join(args, " ") + ")")
		ticker := time.NewTicker(25 * time.Millisecond)
		defer ticker.Stop()
		for {
			ok, err := chromedp.Run(wait, check)
			if ok || err != nil {
				return nil, err
			}
			select {
			case <-wait.Done():
				return nil, wait.Err()
			case <-ticker.C:
			}
		}
	})
	var measurement error
	runErr := runScript(engine, state.State, sc, a.Comment, func(s *Step) {
		if measurement != nil {
			return
		}
		if err := x.snapshot(ctx, s, dir); err != nil {
			measurement = err
			return
		}
		if x.observe != nil {
			x.observe(s)
		}
	})
	return errors.Join(runErr, measurement, export(x.root, dir, sc))
}

func (x *execution) snapshot(ctx context.Context, s *Step, dir string) error {
	targets, err := chromedp.Targets(ctx)
	if err != nil {
		return err
	}
	for _, t := range targets {
		switch t.Type {
		case "worker", "shared_worker", "service_worker", "iframe":
		default:
			continue
		}
		name := t.Type + ":" + string(t.TargetID)
		if x.seen[name] {
			continue
		}
		x.seen[name] = true
		child, cancel := chromedp.NewContext(ctx, chromedp.WithTargetID(t.TargetID), chromedp.WithDetachOnCancel())
		p, err := startPage(child, name)
		if err != nil {
			cancel()
			x.warn("attach " + name + ": " + err.Error())
			continue
		}
		x.warn("coverage starts at attachment for " + name)
		x.pages = append(x.pages, p)
	}
	live := x.pages[:0]
	for _, p := range x.pages {
		if err := p.snapshot(x, s); err != nil {
			if p.name == "page" {
				return err
			}
			x.warn("incomplete target " + p.name + ": " + err.Error())
			continue
		}
		live = append(live, p)
	}
	x.pages = live
	if x.Mode == "step" {
		return x.server.snapshot(x.root, filepath.Join(dir, "backend", fmt.Sprintf("cmd-%d", s.Line)), s)
	}
	return nil
}

var condition = regexp.MustCompile(`\[[^\]]+\]`)
var prefix = regexp.MustCompile(`^\s*((?:(?:\[[^\]]+\]|[!?])\s+)*)([^\s#]+)`)

// A leading guard lets the engine distinguish a skipped command from
// one never reached. Keep the original guards and expected exit status.
func runScript(e *cdpscripttest.Engine, state *script.State, sc *Script, src []byte, done func(*Step)) error {
	lines := strings.Split(string(src), "\n")
	var current *Step
	var expectation string
	for i, line := range lines {
		m := prefix.FindStringSubmatch(line)
		if m == nil {
			continue
		}
		st := &Step{Line: i + 1, Command: m[2], Status: "not-run"}
		switch st.Command {
		case "stdout", "stderr", "cmp", "cmpenv", "grep", "exists", "wait-js", "wait", "waitVisible", "wait-visible", "waitNotVisible", "wait-not-visible", "screenshot-compare":
			st.Assertion = true
		}
		sc.Steps = append(sc.Steps, st)
		tag := fmt.Sprintf("webcover-%d", i+1)
		e.Conds[tag] = script.Condition("record command", func(*script.State) (bool, error) {
			current = st
			expectation = strings.TrimSpace(condition.ReplaceAllString(m[1], ""))
			st.Status = "skipped"
			return true, nil
		})
		lines[i] = "[" + tag + "] " + line
	}
	for name, cmd := range e.Cmds {
		e.Cmds[name] = script.Command(*cmd.Usage(), func(s *script.State, args ...string) (script.WaitFunc, error) {
			// A background command can complete after other commands.
			step, want := current, expectation
			step.Status = "running"
			start := time.Now()
			finish := func(err error) {
				step.Duration = time.Since(start)
				step.Status = "pass"
				switch {
				case errors.Is(err, cdpscripttest.ErrSkip):
					step.Status = "skipped"
				case errors.Is(err, cdpscripttest.ErrStop):
					step.Status = "pass"
				case want == "?":
					step.Status = "allowed"
				case (err != nil) != (want == "!"), errors.Is(err, context.DeadlineExceeded), errors.Is(err, context.Canceled):
					step.Status = "fail"
				}
				done(step)
			}
			wait, err := cmd.Run(s, args...)
			if wait == nil {
				finish(err)
				return nil, err
			}
			return func(s *script.State) (string, string, error) {
				out, stderr, err := wait(s)
				finish(err)
				return out, stderr, err
			}, err
		})
	}
	runErr := e.Execute(state, sc.File, bufio.NewReader(strings.NewReader(strings.Join(lines, "\n"))), io.Discard)
	closeErr := state.CloseAndWait(io.Discard)
	if errors.Is(runErr, cdpscripttest.ErrStop) || errors.Is(runErr, cdpscripttest.ErrSkip) {
		runErr = nil
	}
	// Parser and guard failures can precede Cmd.Run. Use the line number
	// supplied by the engine, including for an unknown command.
	if runErr != nil {
		var cmdErr *script.CommandError
		line := 0
		if errors.As(runErr, &cmdErr) {
			line = cmdErr.Line
		} else if tail, ok := strings.CutPrefix(runErr.Error(), sc.File+":"); ok {
			fmt.Sscanf(tail, "%d:", &line)
		}
		for _, step := range sc.Steps {
			if step.Line == line {
				step.Status = "fail"
				break
			}
		}
	}
	return errors.Join(runErr, closeErr)
}
