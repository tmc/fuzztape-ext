//go:build fuzztape_v0_6

package webcover_test

import (
	"crypto/sha256"
	"os"
	"os/exec"
	"regexp"
	"strings"
	"testing"

	"github.com/tmc/fuzztape"
	"github.com/tmc/fuzztape-ext/webcover"
)

// These synthetic windows combine two click handlers with two responses.
// The third pair adds a transition without visiting a new block. The
// fourth repeats that pair with a different request ID.
func cartWindows() []webcover.Step {
	click := func(id string, js, goLine int) webcover.Step {
		return webcover.Step{
			Command:  "click",
			Requests: []string{id + " POST /api/cart/add"},
			Blocks: []webcover.Block{
				{Layer: "js", File: "app.js", Line: js, EndLine: js, Hit: true},
				{Layer: "js", File: "app.js", Line: 57, EndLine: 57},
				{Layer: "go", File: "shop.go", Line: goLine, EndLine: goLine, Hit: true},
			},
		}
	}
	return []webcover.Step{
		click("4", 51, 174), click("5", 52, 170),
		click("6", 51, 170), click("7", 51, 170),
	}
}

func TestStepGuide(t *testing.T) {
	if mode := os.Getenv("WEBCOVER_TEST_GUIDE"); mode != "" {
		t.Chdir(t.TempDir())
		m := fuzztape.Machine[struct{}]{
			MaxOps: 1,
			Init:   func(*fuzztape.T) struct{} { return struct{}{} },
			Ops: []fuzztape.Op[struct{}]{{Name: "replay", Apply: func(ft *fuzztape.T, _ struct{}) {
				for _, step := range cartWindows() {
					if mode == "on" {
						step.Guide(ft)
					}
				}
			}}},
			OnExec: func(data []byte, _ fuzztape.Result) { t.Logf("tape=%x", sha256.Sum256(data)) },
		}
		// Compare the first tape, before any feedback can change generation.
		m.Run(t, 1)
		return
	}
	var tape string
	for _, mode := range []string{"off", "on"} {
		cmd := exec.Command(os.Args[0], "-test.run=^TestStepGuide$", "-test.v", "-fuzztape.seed=1")
		cmd.Env = append(os.Environ(), "WEBCOVER_TEST_GUIDE="+mode)
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("guide %s: %v\n%s", mode, err, out)
		}
		got := regexp.MustCompile(`tape=[0-9a-f]{64}`).FindString(string(out))
		if got == "" || tape != "" && got != tape {
			t.Fatalf("unmatched input %q vs %q\n%s", tape, got, out)
		}
		tape = got
		const census = `features 2 "go", 2 "js", 1 "route", 3 "transition"`
		if mode == "on" && !strings.Contains(string(out), census) ||
			mode == "off" && strings.Contains(string(out), "; features ") {
			t.Errorf("unexpected feature census with guide %s\n%s", mode, out)
		}
		t.Logf("guide %s\n%s", mode, out)
	}
}
