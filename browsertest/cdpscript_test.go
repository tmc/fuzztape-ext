package browsertest_test

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/tmc/fuzztape-ext/browsertest"
)

func ExampleExportCDPScript() {
	src := browsertest.ExportCDPScript(
		browsertest.CDPScriptOptions{
			Title:  "stale profile response race",
			Seed:   1,
			Replay: "go test -run '^TestStaleResponseRace$' -fuzztape.replay=ft1_example",
			Assert: []browsertest.ScriptStep{
				{Comment: "invariant: rendered profile matches last clicked user", Cmd: "text", Args: []string{"#rendered"}},
				{Cmd: "stdout", Args: []string{"^bob$"}},
			},
		},
		[]browsertest.ScriptStep{
			{Cmd: "navigate", Args: []string{"/"}},
			{Cmd: "wait-visible", Args: []string{"#btn-alice"}},
			{Cmd: "click", Args: []string{"#btn-alice"}},
			{Cmd: "click", Args: []string{"#btn-bob"}},
		},
	)
	fmt.Print(src)
	// Output:
	// # stale profile response race
	// # seed: 1
	// # replay: go test -run '^TestStaleResponseRace$' -fuzztape.replay=ft1_example
	//
	// navigate /
	// wait-visible '#btn-alice'
	// click '#btn-alice'
	// click '#btn-bob'
	//
	// # invariant: rendered profile matches last clicked user
	// text '#rendered'
	// stdout ^bob$
}

func TestExportCDPScriptQuotingAndFiles(t *testing.T) {
	src := browsertest.ExportCDPScript(
		browsertest.CDPScriptOptions{
			Title: "quoting & txtar sections",
			Files: map[string][]byte{
				"z.json": []byte(`{"order":[1,0]}`),
				"a.txt":  []byte("hello\n"),
			},
		},
		[]browsertest.ScriptStep{
			{Cmd: "eval", Args: []string{"document.querySelector('#status').textContent = 'it''s ok'"}},
			{Cmd: "eval", Args: []string{""}},
			{Negate: true, Cmd: "stdout", Args: []string{"stale response"}},
		},
	)

	// Embedded single quotes must be doubled per rsc.io/script rules (not POSIX double quotes).
	if !strings.Contains(src, "eval 'document.querySelector(''#status'').textContent = ''it''''s ok'''") {
		t.Fatalf("unexpected rsc.io/script quoting:\n%s", src)
	}
	if !strings.Contains(src, "eval ''\n") {
		t.Fatalf("empty arg not quoted as '':\n%s", src)
	}
	if !strings.Contains(src, "! stdout 'stale response'\n") {
		t.Fatalf("missing negated stdout step:\n%s", src)
	}
	// Files must appear in deterministic sorted order with trailing newline.
	idxA := strings.Index(src, "-- a.txt --\nhello\n")
	idxZ := strings.Index(src, "-- z.json --\n{\"order\":[1,0]}\n")
	if idxA < 0 || idxZ < 0 || idxA > idxZ {
		t.Fatalf("txtar sections missing or unsorted:\n%s", src)
	}

	outPath := filepath.Join(t.TempDir(), "race.txt")
	if err := browsertest.WriteCDPScriptFile(outPath, browsertest.CDPScriptOptions{Title: "file write"}, []browsertest.ScriptStep{
		{Cmd: "navigate", Args: []string{"/"}},
	}); err != nil {
		t.Fatalf("WriteCDPScriptFile: %v", err)
	}
	got, err := os.ReadFile(outPath)
	if err != nil {
		t.Fatalf("ReadFile: %v", err)
	}
	if !strings.Contains(string(got), "navigate /\n") {
		t.Fatalf("unexpected written file:\n%s", got)
	}
}
