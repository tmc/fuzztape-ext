package runreport

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/tmc/fuzztape"
)

// TestHelperRun is run by TestReadRealReport in a child process, with
// FUZZTAPE_REPORT set, so that its records come from the fuzztape
// version this module builds against.
func TestHelperRun(t *testing.T) {
	mode := os.Getenv("RUNREPORT_HELPER")
	if mode == "" {
		t.Skip("helper for TestReadRealReport")
	}
	m := fuzztape.Machine[*int]{
		Init: func(*fuzztape.T) *int { return new(int) },
		Ops: []fuzztape.Op[*int]{
			fuzztape.NewOp("add", fuzztape.IntRange(0, 3), func(t *fuzztape.T, n *int, v int) { *n += v }),
			fuzztape.NewOp("skip", fuzztape.IntRange(0, 3), func(t *fuzztape.T, n *int, v int) {
				if v > 0 {
					t.Rejectf("skip %d", v)
				}
			}),
		},
		Check: func(t *fuzztape.T, n *int) {
			if mode == "fail" && *n > 5 {
				t.Fatalf("n = %d", *n)
			}
		},
	}
	m.Run(t, 100)
}

func runHelper(t *testing.T, mode string) []Record {
	t.Helper()
	dir := t.TempDir()
	report := filepath.Join(dir, "report.jsonl")
	cmd := exec.Command(os.Args[0], "-test.run=^TestHelperRun$")
	cmd.Dir = dir
	cmd.Env = append(os.Environ(), "RUNREPORT_HELPER="+mode, "FUZZTAPE_REPORT="+report)
	out, err := cmd.CombinedOutput()
	if (mode == "fail") != (err != nil) {
		t.Fatalf("helper %s: err %v\n%s", mode, err, out)
	}
	f, err := os.Open(report)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	recs, err := Read(f)
	if err != nil {
		t.Fatal(err)
	}
	return recs
}

func TestReadRealReport(t *testing.T) {
	recs := runHelper(t, "pass")
	if len(recs) != 1 || recs[0].Kind != KindHealth || recs[0].Failed {
		t.Fatalf("records = %+v, want one passing health record", recs)
	}
	c, err := recs[0].Counts()
	if err != nil {
		t.Fatal(err)
	}
	if c.Cases != 100 || c.Valid+c.Rejected+c.Overrun != c.Cases || c.OpsSelected == 0 || c.OpsRejected == 0 {
		t.Errorf("counts = %+v; want 100 cases split into valid, rejected and overrun, with ops selected and rejected", c)
	}

	recs = runHelper(t, "fail")
	var fail *Record
	for i := range recs {
		if recs[i].Kind == KindFailure {
			fail = &recs[i]
		}
	}
	if fail == nil {
		t.Fatalf("records = %+v, want a failure", recs)
	}
	if fail.Source != "search" || fail.Phase != "check" || !strings.HasPrefix(fail.Message, "n = ") ||
		len(fail.Ops) == 0 || !strings.HasPrefix(fail.Token, "ft1_") || fail.Format != "n = %d" {
		t.Errorf("failure record = %+v", *fail)
	}
}

func TestRead(t *testing.T) {
	tests := []struct {
		name, in string
		n        int
		err      string
	}{
		{"empty", "", 0, ""},
		{"blank lines", "\n{\"v\":1,\"kind\":\"pass\",\"test\":\"T\"}\n\n", 1, ""},
		{"version 2", `{"v":2,"kind":"pass","test":"T"}`, 0, "version 2"},
		{"bad json", `{"v":1,`, 0, "line 1"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			recs, err := Read(strings.NewReader(tt.in))
			if tt.err != "" {
				if err == nil || !strings.Contains(err.Error(), tt.err) {
					t.Fatalf("err = %v, want one containing %q", err, tt.err)
				}
				return
			}
			if err != nil || len(recs) != tt.n {
				t.Fatalf("Read = %d records, %v; want %d", len(recs), err, tt.n)
			}
		})
	}
}

func TestCountsErrors(t *testing.T) {
	for _, r := range []Record{
		{Kind: KindPass},
		{Kind: KindHealth, Summary: "something else"},
	} {
		if _, err := r.Counts(); err == nil {
			t.Errorf("Counts(%+v) succeeded", r)
		}
	}
}
