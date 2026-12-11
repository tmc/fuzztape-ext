package clitest

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	rscscripttest "rsc.io/script/scripttest"
)

func scrubFixtureSource(counterPath string) string {
	return fmt.Sprintf(`package main

import (
	"fmt"
	"os"
	"strconv"
	"strings"
)

const counterFile = %q

func nextRun() int {
	data, _ := os.ReadFile(counterFile)
	n, _ := strconv.Atoi(strings.TrimSpace(string(data)))
	_ = os.WriteFile(counterFile, []byte(strconv.Itoa(n+1)), 0o644)
	return n
}

func main() {
	if len(os.Args) < 2 {
		os.Exit(2)
	}
	switch os.Args[1] {
	case "tick":
		durs := []string{"12ms", "19ms", "47ms"}
		n := nextRun()
		d := "999ms"
		if n < len(durs) {
			d = durs[n]
		}
		fmt.Printf("took (%%s)\n", d)
	case "chaos":
		outs := []string{
			"alpha\nbeta\n",
			"gamma\ndelta\nepsilon\n",
			"zeta\neta\n",
		}
		n := nextRun()
		if n < len(outs) {
			fmt.Print(outs[n])
		} else {
			fmt.Print("theta\niota\n")
		}
	case "token":
		toks := []string{"tok-111", "tok-222", "tok-333"}
		n := nextRun()
		tok := "tok-999"
		if n < len(toks) {
			tok = toks[n]
		}
		fmt.Printf("session=%%s ok\n", tok)
	case "stable":
		fmt.Println("steady")
	default:
		os.Exit(2)
	}
}
`, counterPath)
}

func TestEmitScrubsVolatileToLooserRegexp(t *testing.T) {
	counterPath := filepath.Join(t.TempDir(), "count")
	b := buildFixtureSource(t, scrubFixtureSource(counterPath))
	m := oneOp(b, func(s *Session) {
		s.Run("mycli", "tick")
	})

	text, stats, err := EmitWithStats(m, b, []byte{1})
	if err != nil {
		t.Fatal(err)
	}
	if stats.Scrubbed < 1 {
		t.Fatalf("stats.Scrubbed = %d, want >= 1 (stats=%+v)\n%s", stats.Scrubbed, stats, text)
	}
	if stats.Dropped != 0 {
		t.Fatalf("stats.Dropped = %d, want 0 (stats=%+v)\n%s", stats.Dropped, stats, text)
	}
	got := string(text)
	wantHeader := fmt.Sprintf("# assertions: %d kept, %d scrubbed, 0 dropped\n", stats.Kept, stats.Scrubbed)
	if !strings.Contains(got, wantHeader) {
		t.Errorf("header missing %q:\n%s", wantHeader, got)
	}
	for _, frozen := range []string{"12ms", "19ms", "47ms"} {
		if strings.Contains(got, frozen) {
			t.Errorf("script froze volatile duration %q:\n%s", frozen, got)
		}
	}
	if !strings.Contains(got, "stdout '^took \\([0-9]+(\\.[0-9]+)?(ns|us|µs|ms|s)\\)$'\n") {
		t.Errorf("script missing looser duration regexp:\n%s", got)
	}

	// Run 4 prints took (999ms); the emitted script must pass StockEngine.
	scriptPath := filepath.Join(t.TempDir(), "scrub_dur.txt")
	if err := os.WriteFile(scriptPath, text, 0o644); err != nil {
		t.Fatal(err)
	}
	env := []string{"PATH=" + os.Getenv("PATH")}
	rscscripttest.Test(t, context.Background(), b.StockEngine(), env, scriptPath)
}

func TestEmitCountsDroppedAssertions(t *testing.T) {
	counterPath := filepath.Join(t.TempDir(), "count")
	b := buildFixtureSource(t, scrubFixtureSource(counterPath))
	m := oneOp(b, func(s *Session) {
		s.Run("mycli", "chaos")
		s.Run("mycli", "stable")
	})

	text, stats, err := EmitWithStats(m, b, []byte{1})
	if err != nil {
		t.Fatal(err)
	}
	if stats.Dropped < 1 {
		t.Fatalf("stats.Dropped = %d, want >= 1 (stats=%+v)\n%s", stats.Dropped, stats, text)
	}
	if stats.Kept != 1 {
		t.Fatalf("stats.Kept = %d, want 1 (stats=%+v)\n%s", stats.Kept, stats, text)
	}
	got := string(text)
	if !strings.Contains(got, "# assertions: 1 kept, 0 scrubbed, 1 dropped\n") {
		t.Errorf("header missing dropped count:\n%s", got)
	}
	if !strings.Contains(got, "stdout '^steady$'\n") {
		t.Errorf("script lost stable assertion:\n%s", got)
	}

	scriptPath := filepath.Join(t.TempDir(), "dropped.txt")
	if err := os.WriteFile(scriptPath, text, 0o644); err != nil {
		t.Fatal(err)
	}
	env := []string{"PATH=" + os.Getenv("PATH")}
	rscscripttest.Test(t, context.Background(), b.StockEngine(), env, scriptPath)
}

func TestEmitScrubFuncToLooserRegexp(t *testing.T) {
	tokRE := regexp.MustCompile(`tok-\d+`)

	t.Run("Normalize", func(t *testing.T) {
		counterPath := filepath.Join(t.TempDir(), "count")
		b := buildFixtureSource(t, scrubFixtureSource(counterPath))
		b.Scrub = func(s string) string { return tokRE.ReplaceAllString(s, "<tok>") }
		m := oneOp(b, func(s *Session) {
			s.Run("mycli", "token")
		})

		text, stats, err := EmitWithStats(m, b, []byte{1})
		if err != nil {
			t.Fatal(err)
		}
		if stats.Scrubbed != 1 || stats.Dropped != 0 {
			t.Fatalf("stats = %+v, want Scrubbed=1 Dropped=0\n%s", stats, text)
		}
		got := string(text)
		if strings.Contains(got, "tok-111") || strings.Contains(got, "<tok>") {
			t.Errorf("script froze token or placeholder:\n%s", got)
		}
		if !strings.Contains(got, "stdout '^session=[^\\s]+ ok$'\n") {
			t.Errorf("unexpected scrubbed assertion:\n%s", got)
		}

		// Run 4 prints session=tok-999 ok and must pass StockEngine.
		scriptPath := filepath.Join(t.TempDir(), "scrub_func.txt")
		if err := os.WriteFile(scriptPath, text, 0o644); err != nil {
			t.Fatal(err)
		}
		env := []string{"PATH=" + os.Getenv("PATH")}
		rscscripttest.Test(t, context.Background(), b.StockEngine(), env, scriptPath)
	})

	t.Run("SuppressEmpty", func(t *testing.T) {
		counterPath := filepath.Join(t.TempDir(), "count")
		b := buildFixtureSource(t, scrubFixtureSource(counterPath))
		b.Scrub = func(string) string { return "" }
		m := oneOp(b, func(s *Session) {
			s.Run("mycli", "stable")
		})

		text, stats, err := EmitWithStats(m, b, []byte{1})
		if err != nil {
			t.Fatal(err)
		}
		if stats.Dropped != 1 || stats.Scrubbed != 0 || stats.Kept != 0 {
			t.Fatalf("stats = %+v, want Dropped=1\n%s", stats, text)
		}
		if strings.Contains(string(text), "steady") {
			t.Errorf("suppressed output still asserted:\n%s", text)
		}
	})
}

func TestNormalizeReplays(t *testing.T) {
	tests := []struct {
		name    string
		replays []string
		wantOK  bool
		match   string
	}{
		{
			name:    "durations",
			replays: []string{"took (12ms)\n", "took (19ms)\n", "took (47ms)\n"},
			wantOK:  true,
			match:   "took (999ms)",
		},
		{
			name:    "timestamps",
			replays: []string{"at 2026-01-02T03:04:05Z\n", "at 2026-01-02T03:04:06Z\n", "at 2026-01-02T03:04:07Z\n"},
			wantOK:  true,
			match:   "at 2026-12-31T23:59:59.123Z",
		},
		{
			name:    "hex pointers",
			replays: []string{"ptr=0xc000123456\n", "ptr=0xc000abcdef\n", "ptr=0xc000999999\n"},
			wantOK:  true,
			match:   "ptr=0xdeadbeef",
		},
		{
			name:    "temp paths",
			replays: []string{"wrote /tmp/a-1/out\n", "wrote /var/folders/xx/T/out\n", "wrote /tmp/b-2/out\n"},
			wantOK:  true,
			match:   "wrote /tmp/c-3/out",
		},
		{
			name:    "multiline rejected",
			replays: []string{"took 12ms\ndone\n", "took 19ms\ndone\n", "took 47ms\ndone\n"},
			wantOK:  false,
		},
		{
			name:    "too long rejected",
			replays: []string{strings.Repeat("a", 160) + " 12ms\n", strings.Repeat("a", 160) + " 19ms\n", strings.Repeat("a", 160) + " 47ms\n"},
			wantOK:  false,
		},
		{
			name:    "divergent non-volatile rejected",
			replays: []string{"alpha\n", "beta\n", "gamma\n"},
			wantOK:  false,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			raws := make([][]byte, len(tt.replays))
			for i, s := range tt.replays {
				raws[i] = []byte(s)
			}
			pat, ok := normalizeReplays(nil, raws)
			if ok != tt.wantOK {
				t.Fatalf("normalizeReplays() ok = %v, want %v (pat=%q)", ok, tt.wantOK, pat)
			}
			if !ok {
				return
			}
			re, err := regexp.Compile(pat)
			if err != nil {
				t.Fatalf("compile %q: %v", pat, err)
			}
			if !re.MatchString(tt.match) {
				t.Errorf("pattern %q did not match %q", pat, tt.match)
			}
		})
	}
}
