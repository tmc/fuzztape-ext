package clitest

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"golang.org/x/tools/txtar"
	"rsc.io/script"
	rscscripttest "rsc.io/script/scripttest"

	"github.com/tmc/fuzztape"
	"github.com/tmc/fuzztape-ext/clitest/internal/covcounter"
)

const fixtureMain = `package main

import (
	"fmt"
	"os"
	"strconv"
	"strings"
)

func main() {
	if len(os.Args) < 2 {
		fmt.Fprintln(os.Stderr, "usage: mycli command")
		os.Exit(2)
	}
	switch os.Args[1] {
	case "add":
		sum := 0
		for _, a := range os.Args[2:] {
			n, err := strconv.Atoi(a)
			if err != nil {
				fmt.Fprintln(os.Stderr, "bad number:", a)
				os.Exit(1)
			}
			sum += n
		}
		switch {
		case sum < 0:
			fmt.Println("negative")
		case sum == 0:
			fmt.Println("zero")
		case sum > 100:
			fmt.Println("big", sum)
		default:
			fmt.Println(sum)
		}
	case "list":
		data, err := os.ReadFile("items.txt")
		if err != nil {
			fmt.Println("no items")
			return
		}
		lines := strings.Split(strings.TrimSpace(string(data)), "\n")
		if len(lines) > 2 {
			fmt.Println("many items")
		} else {
			fmt.Println("few items")
		}
		for _, l := range lines {
			fmt.Println("-", l)
		}
	case "mode":
		if len(os.Args) < 3 {
			fmt.Fprintln(os.Stderr, "mode needs an argument")
			os.Exit(1)
		}
		switch os.Args[2] {
		case "fast":
			fmt.Println("going fast")
		case "slow":
			fmt.Println("going slow")
		default:
			fmt.Fprintln(os.Stderr, "unknown mode")
			os.Exit(4)
		}
	case "fail":
		fmt.Fprintln(os.Stderr, "failing")
		os.Exit(3)
	case "version":
		fmt.Println("mycli 1.0")
	default:
		fmt.Fprintln(os.Stderr, "unknown command")
		os.Exit(2)
	}
}
`

func buildFixture(t *testing.T) *Binaries {
	t.Helper()
	return buildFixtureSource(t, fixtureMain)
}

func buildFixtureSource(t *testing.T, src string) *Binaries {
	t.Helper()
	dir := t.TempDir()
	for name, data := range map[string]string{
		"go.mod":  "module mycli\n\ngo 1.24\n",
		"main.go": src,
	} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(data), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	b, err := Build(context.Background(), Bin{Name: "mycli", Pkg: ".", Dir: dir})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { b.Close() })
	return b
}

func fixtureMachine(b *Binaries) fuzztape.Machine[*Session] {
	cmd := func(name string, argSets ...[]string) fuzztape.Op[*Session] {
		return fuzztape.Op[*Session]{
			Name: name,
			Apply: func(t *fuzztape.T, s *Session) {
				args := append([]string{name}, fuzztape.Pick(t.Tape, argSets)...)
				r := s.Run("mycli", args...)
				if r.Exit < 0 {
					t.Fatalf("mycli %v: %v", args, r.Err)
				}
			},
		}
	}
	return fuzztape.Machine[*Session]{
		Init: func(t *fuzztape.T) *Session {
			s := b.NewSession(t)
			if t.IntN(2) == 0 { // files must exist before the first command
				s.WriteFile("items.txt", []byte(strings.Repeat("x\n", 1+t.IntN(4))))
			}
			return s
		},
		Ops: []fuzztape.Op[*Session]{
			cmd("add", []string{"1", "2"}, []string{"-5"}, []string{"0"}, []string{"500"}, []string{"x"}),
			cmd("list", nil),
			cmd("mode", []string{"fast"}, []string{"slow"}, []string{"warp"}, nil),
			cmd("fail", nil),
			cmd("version", nil),
		},
		Check:  func(t *fuzztape.T, s *Session) {},
		MaxOps: 8,
	}
}

func TestBuildAndInstall(t *testing.T) {
	b := buildFixture(t)
	e := &script.Engine{Cmds: rscscripttest.DefaultCmds()}
	b.Install(e)

	var sets []*covcounter.BitSet
	b.Record(func() {
		st, err := script.NewState(context.Background(), t.TempDir(), nil)
		if err != nil {
			t.Fatal(err)
		}
		for _, args := range [][]string{{"version"}, {"add", "1", "2"}, {"mode", "fast"}, {"fail"}} {
			bb := b.Record(func() {
				wait, err := e.Cmds["mycli"].Run(st, args...)
				if err != nil {
					t.Fatal(err)
				}
				wait(st) // a non-zero exit is expected for fail
			})
			got := bb.Blocks
			if got.Count() == 0 {
				t.Fatalf("%v: no blocks decoded", args)
			}
			sets = append(sets, got)
		}
	})
	for i := range sets {
		for j := i + 1; j < len(sets); j++ {
			if sets[i].Diff(sets[j]) == 0 && sets[j].Diff(sets[i]) == 0 {
				t.Errorf("subcommands %d and %d have identical block sets", i, j)
			}
		}
	}
}

func TestCoverageSteeredRun(t *testing.T) {
	b := buildFixture(t)
	m := fixtureMachine(b)
	m.Run(t, 60)
	if b.seen.Count() == 0 {
		t.Fatal("no blocks seen")
	}
	if len(b.seenFeat) < 3 {
		t.Errorf("script features = %d, want at least 3", len(b.seenFeat))
	}
	t.Logf("blocks=%d features=%d", b.seen.Count(), len(b.seenFeat))
}

func TestSynthesizeAndStockReplay(t *testing.T) {
	b := buildFixture(t)
	m := fixtureMachine(b)
	dir := t.TempDir()
	suite, err := Synthesize(m, b, SynthOptions{Seed: 1, Cases: 150, Dir: dir, Write: true})
	if err != nil {
		t.Fatal(err)
	}
	if len(suite.Scripts) < 2 {
		t.Fatalf("scripts = %d, want at least 2", len(suite.Scripts))
	}

	// The suite covers every stable block the exploration found.
	suiteBlocks := new(covcounter.BitSet)
	shrank := false
	for _, s := range suite.Scripts {
		stable, _, ok := stableBlocks(m, b, s.Tape)
		if !ok {
			t.Fatalf("%s: tape does not replay", s.Name)
		}
		suiteBlocks.Union(stable)
		if len(s.Tape) < s.OrigLen {
			shrank = true
		}
		if !IsGenerated(s.Text) {
			t.Errorf("%s: not marked as generated", s.Name)
		}
		if mentionsFuzztape(s.Text) {
			t.Errorf("%s mentions fuzztape outside the header and regenerate hint", s.Name)
		}
	}
	if got := suiteBlocks.Count(); got < suite.TotalBlocks {
		t.Errorf("suite covers %d stable blocks, archive has %d", got, suite.TotalBlocks)
	}
	if !shrank {
		t.Error("Minimize shrank no tape")
	}
	t.Logf("scripts=%d blocks=%d", len(suite.Scripts), suite.TotalBlocks)

	// Scripts are in gen/, each beside its tape; tapes are not in the txtar.
	txts, err := filepath.Glob(filepath.Join(dir, "gen", "*.txt"))
	if err != nil {
		t.Fatal(err)
	}
	if len(txts) != len(suite.Scripts) {
		t.Fatalf("gen/*.txt = %d files, want %d", len(txts), len(suite.Scripts))
	}
	if top, _ := filepath.Glob(filepath.Join(dir, "*.txt")); len(top) != 0 {
		t.Errorf("scripts written outside gen/: %v", top)
	}
	for _, txt := range txts {
		data, err := os.ReadFile(txt)
		if err != nil {
			t.Fatal(err)
		}
		tape, err := os.ReadFile(strings.TrimSuffix(txt, ".txt") + ".tape")
		if err != nil {
			t.Errorf("%s: no sibling tape: %v", txt, err)
		}
		if len(tape) == 0 {
			t.Errorf("%s: empty tape", txt)
		}
		for _, f := range txtar.Parse(data).Files {
			if strings.HasSuffix(f.Name, ".tape") {
				t.Errorf("%s: tape %s inside the txtar", txt, f.Name)
			}
		}
	}

	// Emitted scripts pass twice on a stock engine.
	env := []string{"PATH=" + os.Getenv("PATH")}
	for i := range 2 {
		t.Run("stock"+string(rune('A'+i)), func(t *testing.T) {
			rscscripttest.Test(t, context.Background(), b.StockEngine(), env, filepath.Join(dir, "gen", "*.txt"))
		})
	}
}

// mentionsFuzztape reports whether text mentions fuzztape anywhere but the
// generated header line and the "# Regenerate:" hint.
func mentionsFuzztape(text []byte) bool {
	for i, line := range strings.Split(string(text), "\n") {
		if i == 0 && line == "# "+GeneratedHeader || strings.HasPrefix(line, "# Regenerate: ") {
			continue
		}
		if strings.Contains(line, "fuzztape") {
			return true
		}
	}
	return false
}
