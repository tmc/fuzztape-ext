package clitest

import (
	"bytes"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"
)

func TestBuildMutantReport(t *testing.T) {
	t.Run("empty", func(t *testing.T) {
		rep := BuildMutantReport(nil)
		if rep.TotalMutants != 0 {
			t.Fatalf("TotalMutants = %d, want 0", rep.TotalMutants)
		}
		if len(rep.Humans) != 0 {
			t.Fatalf("len(Humans) = %d, want 0", len(rep.Humans))
		}
		got := rep.Format()
		if !strings.Contains(got, "0 hand-written scripts, 0 total mutants") {
			t.Fatalf("unexpected empty Format():\n%s", got)
		}
		var nilRep *MutantReport
		if !strings.Contains(nilRep.Format(), "report only") {
			t.Fatalf("nil Format() missing report-only note:\n%s", nilRep.Format())
		}
	})

	t.Run("unique_and_merge_candidates", func(t *testing.T) {
		input := []ScriptKills{
			{
				Path:        "testdata/gen/gen_a.txt",
				Generated:   true,
				AssertKills: []string{"m1", "m2"},
			},
			{
				Path:        "testdata/gen/gen_b.txt",
				Generated:   true,
				AssertKills: []string{"m3", "m4"},
			},
			{
				Path:        "testdata/human_unique.txt",
				Generated:   false,
				AssertKills: []string{"m1", "m5", "m5"}, // duplicate m5 should deduplicate
			},
			{
				Path:        "testdata/human_single_cover.txt",
				Generated:   false,
				AssertKills: []string{"m1", "m2"},
			},
			{
				Path:        "testdata/human_union_cover.txt",
				Generated:   false,
				AssertKills: []string{"m2", "m3"},
			},
			{
				Path:        "testdata/human_zero.txt",
				Generated:   false,
				AssertKills: nil,
			},
		}

		rep := BuildMutantReport(input)
		if rep.TotalMutants != 5 {
			t.Fatalf("TotalMutants = %d, want 5", rep.TotalMutants)
		}
		if len(rep.Humans) != 4 {
			t.Fatalf("len(Humans) = %d, want 4 (generated scripts must be excluded)", len(rep.Humans))
		}

		// Verify sorted order by Path and no generated scripts in Humans.
		wantPaths := []string{
			"testdata/human_single_cover.txt",
			"testdata/human_union_cover.txt",
			"testdata/human_unique.txt",
			"testdata/human_zero.txt",
		}
		for i, want := range wantPaths {
			if rep.Humans[i].Path != want {
				t.Fatalf("Humans[%d].Path = %q, want %q", i, rep.Humans[i].Path, want)
			}
		}

		// human_single_cover: 0 unique kills, covered by single generated script gen_a.txt.
		single := rep.Humans[0]
		if single.TotalKills != 2 || len(single.UniqueKills) != 0 {
			t.Fatalf("single = %+v, want TotalKills=2 UniqueKills=empty", single)
		}
		if len(single.MergeCandidates) != 1 {
			t.Fatalf("single MergeCandidates = %+v, want 1 candidate", single.MergeCandidates)
		}
		if !reflect.DeepEqual(single.MergeCandidates[0].CoveredBy, []string{"testdata/gen/gen_a.txt"}) {
			t.Fatalf("single CoveredBy = %v, want [testdata/gen/gen_a.txt]", single.MergeCandidates[0].CoveredBy)
		}
		if single.MergeCandidates[0].Overlap != 2 {
			t.Fatalf("single Overlap = %d, want 2", single.MergeCandidates[0].Overlap)
		}

		// human_union_cover: 0 unique kills, covered by union of gen_a.txt and gen_b.txt.
		union := rep.Humans[1]
		if union.TotalKills != 2 || len(union.UniqueKills) != 0 {
			t.Fatalf("union = %+v, want TotalKills=2 UniqueKills=empty", union)
		}
		if len(union.MergeCandidates) != 1 {
			t.Fatalf("union MergeCandidates = %+v, want 1 candidate", union.MergeCandidates)
		}
		wantUnion := []string{"testdata/gen/gen_a.txt", "testdata/gen/gen_b.txt"}
		if !reflect.DeepEqual(union.MergeCandidates[0].CoveredBy, wantUnion) {
			t.Fatalf("union CoveredBy = %v, want %v", union.MergeCandidates[0].CoveredBy, wantUnion)
		}
		if union.MergeCandidates[0].Overlap != 2 {
			t.Fatalf("union Overlap = %d, want 2", union.MergeCandidates[0].Overlap)
		}

		// human_unique: kills m5 uniquely; no merge candidates.
		uniq := rep.Humans[2]
		if uniq.TotalKills != 2 {
			t.Fatalf("uniq.TotalKills = %d, want 2 (deduplicated)", uniq.TotalKills)
		}
		if !reflect.DeepEqual(uniq.UniqueKills, []string{"m5"}) {
			t.Fatalf("uniq.UniqueKills = %v, want [m5]", uniq.UniqueKills)
		}
		if len(uniq.MergeCandidates) != 0 {
			t.Fatalf("uniq.MergeCandidates = %+v, want empty", uniq.MergeCandidates)
		}

		// human_zero: 0 kills, 0 unique, 0 merge candidates.
		zero := rep.Humans[3]
		if zero.TotalKills != 0 || len(zero.UniqueKills) != 0 || len(zero.MergeCandidates) != 0 {
			t.Fatalf("zero = %+v, want all empty/zero", zero)
		}

		// Format smoke check.
		out := rep.Format()
		for _, want := range []string{
			"4 hand-written scripts, 5 total mutants",
			"testdata/human_unique.txt: 2 kills, 1 unique",
			"unique: m5",
			"merge candidate: covered by testdata/gen/gen_a.txt (2/2 kills)",
			"merge candidate: covered by testdata/gen/gen_a.txt, testdata/gen/gen_b.txt (2/2 kills)",
			"kills no mutants by assertion",
			"report only: no scripts were modified.",
		} {
			if !strings.Contains(out, want) {
				t.Errorf("Format() missing %q:\n%s", want, out)
			}
		}
	})

	t.Run("deterministic_ordering", func(t *testing.T) {
		a := []ScriptKills{
			{Path: "h2.txt", Generated: false, AssertKills: []string{"m2", "m1"}},
			{Path: "g2.txt", Generated: true, AssertKills: []string{"m2"}},
			{Path: "h1.txt", Generated: false, AssertKills: []string{"m3", "m1"}},
			{Path: "g1.txt", Generated: true, AssertKills: []string{"m1"}},
		}
		b := []ScriptKills{
			{Path: "g1.txt", Generated: true, AssertKills: []string{"m1"}},
			{Path: "h1.txt", Generated: false, AssertKills: []string{"m1", "m3"}},
			{Path: "g2.txt", Generated: true, AssertKills: []string{"m2"}},
			{Path: "h2.txt", Generated: false, AssertKills: []string{"m1", "m2"}},
		}
		ra := BuildMutantReport(a)
		rb := BuildMutantReport(b)
		if !reflect.DeepEqual(ra, rb) {
			t.Fatalf("reports differ for reordered input:\nra=%+v\nrb=%+v", ra, rb)
		}
		if ra.Format() != rb.Format() {
			t.Fatalf("Format() differs for reordered input:\n%s\n---\n%s", ra.Format(), rb.Format())
		}
	})
}

func TestMutantReportNeverModifiesFiles(t *testing.T) {
	dir := t.TempDir()
	humanPath := filepath.Join(dir, "hand_written.txt")
	genPath := filepath.Join(dir, "gen_cover.txt")

	humanContent := []byte("# hand-written regression test\nexec tool --check\nstdout 'ok'\n")
	genContent := []byte("# " + GeneratedHeader + "\nexec tool --check\nstdout 'ok'\n")

	if err := os.WriteFile(humanPath, humanContent, 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(genPath, genContent, 0o644); err != nil {
		t.Fatal(err)
	}

	past := time.Date(2025, 1, 2, 3, 4, 5, 0, time.UTC)
	if err := os.Chtimes(humanPath, past, past); err != nil {
		t.Fatal(err)
	}
	if err := os.Chtimes(genPath, past, past); err != nil {
		t.Fatal(err)
	}

	beforeHumanStat, err := os.Stat(humanPath)
	if err != nil {
		t.Fatal(err)
	}
	beforeGenStat, err := os.Stat(genPath)
	if err != nil {
		t.Fatal(err)
	}

	rep := BuildMutantReport([]ScriptKills{
		{Path: humanPath, Generated: false, AssertKills: []string{"m1", "m2"}},
		{Path: genPath, Generated: true, AssertKills: []string{"m1", "m2", "m3"}},
	})
	_ = rep.Format()

	if len(rep.Humans) != 1 || len(rep.Humans[0].MergeCandidates) != 1 {
		t.Fatalf("unexpected report: %+v", rep)
	}

	// Verify human and generated files on disk are completely untouched.
	afterHumanBytes, err := os.ReadFile(humanPath)
	if err != nil {
		t.Fatalf("human script missing or unreadable: %v", err)
	}
	if !bytes.Equal(afterHumanBytes, humanContent) {
		t.Fatalf("human script bytes modified:\ngot:  %q\nwant: %q", afterHumanBytes, humanContent)
	}
	afterHumanStat, err := os.Stat(humanPath)
	if err != nil {
		t.Fatal(err)
	}
	if !afterHumanStat.ModTime().Equal(beforeHumanStat.ModTime()) {
		t.Fatalf("human script mtime changed: got %v, want %v", afterHumanStat.ModTime(), beforeHumanStat.ModTime())
	}

	afterGenBytes, err := os.ReadFile(genPath)
	if err != nil {
		t.Fatalf("generated script missing or unreadable: %v", err)
	}
	if !bytes.Equal(afterGenBytes, genContent) {
		t.Fatalf("generated script bytes modified")
	}
	afterGenStat, err := os.Stat(genPath)
	if err != nil {
		t.Fatal(err)
	}
	if !afterGenStat.ModTime().Equal(beforeGenStat.ModTime()) {
		t.Fatalf("generated script mtime changed: got %v, want %v", afterGenStat.ModTime(), beforeGenStat.ModTime())
	}

	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 2 {
		t.Fatalf("temp dir file count = %d, want 2 (no extra files created)", len(entries))
	}
}
