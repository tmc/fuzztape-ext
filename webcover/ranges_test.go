package webcover

import (
	"slices"
	"testing"
)

func TestNestedRanges(t *testing.T) {
	src := indexSource("🔥a\r\nb\nc\nd\ne")
	ranges := []Range{
		{Function: "cold", Start: 5, End: 11},
		{Function: "hot", Start: 0, End: 12, Count: 1},
		{Function: "inner", Start: 7, End: 9, Count: 1},
	}
	got := src.segments(ranges, nil, 4, 10)
	want := []Block{
		{Layer: "js", Function: "hot", Line: 5, EndLine: 5, Column: 10, EndColumn: 15, Hit: true},
		{Layer: "js", Function: "cold", Line: 6, EndLine: 6, EndColumn: 2},
		{Layer: "js", Function: "inner", Line: 7, EndLine: 7, EndColumn: 2, Hit: true},
		{Layer: "js", Function: "cold", Line: 8, EndLine: 8, EndColumn: 2},
		{Layer: "js", Function: "hot", Line: 9, EndLine: 9, EndColumn: 1, Hit: true},
	}
	if !slices.Equal(got, want) {
		t.Errorf("blocks = %+v, want %+v", got, want)
	}
	if ranges[0].Function != "cold" {
		t.Error("changed raw ranges")
	}
}

func TestMinifiedMap(t *testing.T) {
	// 0 -> a.ts:1, 2 -> b.ts:2, 4 -> generated only, 6 -> a.ts:3.
	sm, err := parseMap([]byte(`{"version":3,"sourceRoot":"src","sources":["a.ts","b.ts"],"names":["doIt"],"mappings":"AAAAA,ECCA,E,EDCA"}`))
	if err != nil {
		t.Fatal(err)
	}
	src := indexSource("😀bbccdd")
	got := src.segments([]Range{{Asset: "all.js", Start: 0, End: 8, Count: 1}, {Asset: "all.js", Start: 2, End: 4}}, sm, 10, 2)
	want := []Block{
		{Layer: "js", File: "src/a.ts", Function: "doIt", Line: 1, EndLine: 1, EndColumn: 1, Hit: true},
		{Layer: "js", File: "src/b.ts", Line: 2, EndLine: 2, EndColumn: 1},
		{Layer: "js", File: "all.js", Line: 11, Column: 6, EndLine: 11, EndColumn: 8, Hit: true},
		{Layer: "js", File: "src/a.ts", Line: 3, EndLine: 3, EndColumn: 1, Hit: true},
	}
	if !slices.Equal(got, want) {
		t.Errorf("blocks = %+v, want %+v", got, want)
	}
}

func TestMalformedMaps(t *testing.T) {
	for _, s := range []string{"A!", "AAA", "ACAA", "AAAAA", "D", "/////////", "ggggggE", "AAAAAA"} {
		if _, err := parseMap([]byte(`{"version":3,"sources":["a.ts"],"mappings":"` + s + `"}`)); err == nil {
			t.Errorf("accepted %q", s)
		}
	}
}
