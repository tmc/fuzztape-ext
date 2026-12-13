package webcover

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
)

func TestShop(t *testing.T) {
	browser := os.Getenv("WEBCOVER_BROWSER")
	if browser == "" {
		t.Skip("set WEBCOVER_BROWSER to a Chromium executable")
	}
	root := t.TempDir()
	bin := filepath.Join(root, "shop")
	cmd := exec.Command("go", "build", "-p=4", "-cover", "-covermode=atomic", "-coverpkg=./testdata/shop,github.com/tmc/fuzztape-examples/fullstackshop", "-o", bin, "./testdata/shop")
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("build: %v: %s", err, out)
	}
	for _, mode := range []string{"step", "script", "suite"} {
		t.Run(mode, func(t *testing.T) {
			ctx, cancel := context.WithTimeout(t.Context(), 2*time.Minute)
			defer cancel()
			files := []string{"testdata/browse.txt", "testdata/checkout.txt"}
			if mode == "step" {
				files = []string{"testdata/browse.txt", "testdata/add.txt", "testdata/checkout.txt"}
			}
			dir := filepath.Join(root, mode)
			var observed int
			opts := Options{Server: bin, Browser: browser, Dir: dir, Assets: "testdata/shop", Mode: mode, Observe: func(*Step) { observed++ }}
			r, err := Run(ctx, opts, files...)
			if err != nil {
				t.Fatal(err)
			}
			if !slices.Equal(r.Unloaded, []string{"assets/unloaded.js"}) {
				t.Errorf("unloaded = %v", r.Unloaded)
			}
			if count := len(r.Backend); count != map[string]int{"step": 0, "script": 2, "suite": 1}[mode] {
				t.Fatalf("backend snapshots = %d", count)
			}
			for _, at := range []struct {
				file string
				line int
			}{
				{"assets/frame.html", 3}, {"assets/lazy.js", 2}, {"assets/worker.js", 2}, {"assets/shop.css", 1}, {"app.js", 40},
			} {
				if len(r.WhoHits(at.file, at.line)) == 0 {
					t.Errorf("no hits on %s:%d (warnings %v)", at.file, at.line, r.Warnings)
				}
			}
			if got := r.WhoHits("app.js", 57); len(got) != 0 {
				t.Errorf("unexecuted promo handler reached by %v", got)
			}
			var executed int
			for i, sc := range r.Scripts {
				var requests, responses []string
				var blocks []Block
				for _, s := range sc.Steps {
					if i == 0 && s.Line == 6 {
						if s.Status != "skipped" || len(s.Blocks) != 0 || s.Pod != "" {
							t.Fatalf("conditional command unexpectedly measured: %v", s.Status)
						}
						continue
					}
					if s.Status != "pass" {
						t.Fatalf("%s:%d status = %s", sc.File, s.Line, s.Status)
					}
					executed++
					if mode == "step" {
						want := filepath.Join("backend", "cmd-")
						if !strings.Contains(s.Pod, want) {
							t.Errorf("unexpected backend pod %q", s.Pod)
						}
						if _, err := os.Stat(filepath.Join(dir, s.Pod, "manifest.json")); err != nil {
							t.Fatal(err)
						}
					} else if s.Pod != "" || len(s.Requests) > 0 {
						t.Errorf("assigned aggregate counters to line %d", s.Line)
					}
					requests = append(requests, s.Requests...)
					responses = append(responses, s.Responses...)
					blocks = append(blocks, s.Blocks...)
				}
				if mode == "suite" && i == 0 {
					continue
				}
				if mode != "step" {
					backend := r.Backend[min(i, len(r.Backend)-1)]
					requests = backend.Requests
					blocks = backend.Blocks
				}
				hits := map[string]bool{}
				for _, b := range blocks {
					if b.Layer == "go" && b.Hit {
						hits[strings.TrimPrefix(b.Function, "*Server.")] = true
					}
				}
				for _, tt := range []struct {
					name string
					want bool
				}{
					{"handleState", true}, {"handleAdd", i > 0}, {"handleCheckout", i == len(files)-1}, {"handlePromo", false},
				} {
					if hits[tt.name] != tt.want {
						t.Errorf("%s %s = %t, want %t (hits %v)", sc.File, tt.name, hits[tt.name], tt.want, hits)
					}
				}
				if i == len(files)-1 {
					var checkoutID string
					for _, request := range requests {
						id, route, _ := strings.Cut(request, " ")
						if route == "POST /api/checkout" {
							checkoutID = id
						}
					}
					if checkoutID == "" || !slices.Contains(responses, checkoutID) {
						t.Errorf("missing checkout response, requests %v, responses %v", requests, responses)
					}
				}
			}
			if observed != executed {
				t.Errorf("observed %d commands, executed %d", observed, executed)
			}
			t.Logf("%d commands, %d aggregates, warnings %v", executed, len(r.Backend), r.Warnings)
		})
	}
}
