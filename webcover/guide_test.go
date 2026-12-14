package webcover_test

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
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
