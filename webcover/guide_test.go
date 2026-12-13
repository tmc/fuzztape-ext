package webcover_test

import (
	"context"
	"crypto/sha256"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/tmc/fuzztape"
	"github.com/tmc/fuzztape-ext/webcover"
)

func ExampleStep_Guide() {
	// Call Guide from the operation that produced the observations.
	// Run uses the features for search. Exec replays the same operation.
	m := fuzztape.Machine[struct{}]{
		Init: func(*fuzztape.T) struct{} { return struct{}{} },
		Ops: []fuzztape.Op[struct{}]{{Name: "add", Apply: func(t *fuzztape.T, _ struct{}) {
			step := webcover.Step{Command: "click", Requests: []string{"1 POST /api/cart/add"}}
			step.Guide(t)
			fmt.Println(step.Command, step.Requests)
		}}},
	}
	m.Exec([]byte{0})
	// Output: click [1 POST /api/cart/add]
}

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

// TestShopGuide draws a cart action and passes its live step observations
// to the current fuzztape run. Opt in with the covered shop executable
// in WEBCOVER_GUIDE_SERVER and the browser path in WEBCOVER_BROWSER.
func TestShopGuide(t *testing.T) {
	server, browser := os.Getenv("WEBCOVER_GUIDE_SERVER"), os.Getenv("WEBCOVER_BROWSER")
	if server == "" || browser == "" {
		t.Skip("set WEBCOVER_GUIDE_SERVER and WEBCOVER_BROWSER for live guidance")
	}
	m := fuzztape.Machine[struct{}]{
		MaxOps: 1,
		Init:   func(*fuzztape.T) struct{} { return struct{}{} },
		Ops: []fuzztape.Op[struct{}]{{Name: "add", Apply: func(ft *fuzztape.T, _ struct{}) {
			item := []string{"widget", "pro"}[ft.IntN(2)]
			src := "navigate /\nwait-js 'window.__shopState != null'\nclick '#add-" + item + "'\nwait-js 'window.__shopState.items === 1'\n"
			dir := ft.TempDir()
			path := filepath.Join(dir, "add.txt")
			if err := os.WriteFile(path, []byte(src), 0600); err != nil {
				ft.Fatalf("write script: %v", err)
			}
			ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
			defer cancel()
			opts := webcover.Options{
				Browser: browser,
				Server:  server,
				Dir:     filepath.Join(dir, "out"),
				Observe: func(step *webcover.Step) { step.Guide(ft) },
			}
			if _, err := webcover.Run(ctx, opts, path); err != nil {
				ft.Fatalf("add %s: %v", item, err)
			}
		}}},
	}
	m.Run(t, 4)
}
