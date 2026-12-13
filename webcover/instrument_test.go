package webcover

import (
	"errors"
	"slices"
	"strings"
	"testing"

	"github.com/tmc/cdp/cdpscripttest"
	"rsc.io/script"
)

func TestCommands(t *testing.T) {
	for _, tt := range []struct {
		name, src, want string
	}{
		{"guards", "# intro\n[!off] echo yes\n[off] unknown\n[stdout yes] stdout yes\n! stdout no\n? stdout no", "pass skipped pass pass allowed"},
		{"failed assertion", "echo ok\nstdout nope\necho after", "pass fail not-run"},
		{"unexpected success", "! echo yes\necho after", "fail not-run"},
		{"unknown", "echo ok\nunknown\necho after", "pass fail not-run"},
		{"bad guard", "echo ok\n[unknown] echo bad\necho after", "pass fail not-run"},
		{"syntax", "echo 'unfinished\necho after", "fail not-run"},
		{"stop", "echo ok\nstop\necho after", "pass pass not-run"},
		{"skip", "skip\necho after", "skipped not-run"},
		{"async", "! delayed &\necho yes", "pass pass"},
		{"async error", "delayed &\necho yes", "fail pass"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			e := cdpscripttest.NewCLIEngine()
			e.Conds["off"] = script.BoolCondition("off", false)
			e.Cmds["delayed"] = script.Command(script.CmdUsage{Async: true}, func(*script.State, ...string) (script.WaitFunc, error) {
				return func(*script.State) (string, string, error) { return "", "", errors.New("late") }, nil
			})
			state, err := script.NewState(t.Context(), t.TempDir(), nil)
			if err != nil {
				t.Fatal(err)
			}
			sc := &Script{File: "fixture.txt"}
			var order []int
			err = runScript(e, state, sc, []byte(tt.src), func(s *Step) { order = append(order, s.Line) })
			if (err != nil) != strings.Contains(tt.want, "fail") {
				t.Errorf("error = %v", err)
			}
			var got []string
			for _, s := range sc.Steps {
				got = append(got, s.Status)
				if s.Command == "stdout" && !s.Assertion {
					t.Errorf("missing assertion at line %d", s.Line)
				}
			}
			if strings.Join(got, " ") != tt.want {
				t.Errorf("statuses = %v, want %s", got, tt.want)
			}
			if strings.HasPrefix(tt.name, "async") && !slices.Equal(order, []int{2, 1}) {
				t.Errorf("completion order = %v", order)
			}
		})
	}
}
