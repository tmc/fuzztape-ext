package webcover_test

import (
	"fmt"
	"slices"
	"strings"
	"testing"

	"github.com/tmc/fuzztape-ext/webcover"
)

func sampleReport() *webcover.Report {
	return &webcover.Report{
		Mode: "step",
		Scripts: []*webcover.Script{
			{File: "cart.txt", Steps: []*webcover.Step{
				{Command: "click", Line: 3, Status: "pass", Blocks: []webcover.Block{
					{Layer: "go", File: "example.org/shop/cart.go", Line: 7, EndLine: 8, Hit: true},
					{Layer: "js", File: "app.js", Line: 4, EndLine: 4, Hit: true},
					{Layer: "js", File: "app.js", Line: 5, EndLine: 5},
					{Layer: "js", File: "a/view.js", Line: 1, EndLine: 1, Hit: true},
					{Layer: "js", File: "b/view.js", Line: 1, EndLine: 1},
				}},
				{Command: "stdout", Line: 4, Status: "skipped"},
			}},
			{File: "search.txt"},
		},
		Unloaded: []string{"lazy.js"},
	}
}

func ExampleReport_Lookup() {
	line := sampleReport().Lookup("shop/cart.go", 8)
	fmt.Println(line.Status, line.Windows)
	// Output: covered [cart.txt:3 click]
}

func ExampleReport_Diff() {
	patch := strings.NewReader("+++ b/app.js\n@@ -3,0 +4,3 @@\n+one\n+two\n+three\n")
	lines, err := sampleReport().Diff(patch)
	if err != nil {
		panic(err)
	}
	for _, line := range lines {
		fmt.Println(line.Line, line.Status, line.Scripts)
	}
	// Output:
	// 4 covered [cart.txt]
	// 5 uncovered []
	// 6 unmapped []
}

func TestLookup(t *testing.T) {
	r := sampleReport()
	for _, tc := range []struct {
		file string
		line int
		want string
	}{
		{"cart.go", 7, "covered"},
		{"cart.go", 9, "unmapped"},
		{"other/cart.go", 7, "unmapped"},
		{"view.js", 1, "ambiguous"},
		{"b/view.js", 1, "uncovered"},
		{"lazy.js", 23, "unloaded"},
		{"web/app.js", 4, "covered"},
		{"cart.txt", 3, "covered"},
		{"cart.txt", 4, "uncovered"},
	} {
		if got := r.Lookup(tc.file, tc.line); got.Status != tc.want {
			t.Errorf("%s:%d: got %+v, want %s", tc.file, tc.line, got, tc.want)
		}
	}
}

func TestAggregateSelection(t *testing.T) {
	r := sampleReport()
	r.Backend = []webcover.Step{{Command: "suite", Blocks: []webcover.Block{{Layer: "go", File: "init.go", Line: 4, EndLine: 4, Hit: true}}}}
	r.Mode = "suite"
	if l := r.Lookup("init.go", 4); !slices.Equal(l.Scripts, []string{"cart.txt", "search.txt"}) || !slices.Equal(l.Windows, []string{"suite"}) {
		t.Fatal(l)
	}
	r.Mode = "script"
	r.Backend[0].Command = "search.txt"
	if l := r.Lookup("init.go", 4); !slices.Equal(l.Scripts, []string{"search.txt"}) {
		t.Fatal(l)
	}
}

func TestDiff(t *testing.T) {
	patch := `diff --git a/app.js b/app.js
--- a/app.js
+++ b/app.js
@@ -1,3 +3,3 @@ context
 line
-old
+++ code beginning with two pluses
+new
-gone
\ No newline at end of file
@@ -8 +9 @@
-old
+new
--- a/removed.txt
+++ /dev/null
@@ -1 +0,0 @@
-removed
--- /dev/null
+++ "b/quoted name.txt"
@@ -0,0 +1 @@
+added
`
	lines, err := sampleReport().Diff(strings.NewReader(patch))
	if err != nil {
		t.Fatal(err)
	}
	var got []string
	for _, l := range lines {
		got = append(got, fmt.Sprintf("%s:%d %s", l.File, l.Line, l.Status))
	}
	want := []string{"app.js:4 covered", "app.js:5 uncovered", "app.js:9 unmapped", "quoted name.txt:1 unmapped"}
	if !slices.Equal(got, want) {
		t.Fatalf("got %v, want %v", got, want)
	}
	for _, bad := range []string{"@@ bad", "@@ -0,0 +1 @@\n+orphan", "+++ b/app.js\n@@ -1 +1 @@\n-old"} {
		if _, err := sampleReport().Diff(strings.NewReader(bad)); err == nil {
			t.Errorf("accepted %q", bad)
		}
	}
}

func ExampleReport_WhoHits() {
	fmt.Println(sampleReport().WhoHits("app.js", 4))
	// Output: [cart.txt:3 click]
}

func ExampleReport_Distill() {
	fmt.Println(sampleReport().Distill())
	// Output: [cart.txt]
}
