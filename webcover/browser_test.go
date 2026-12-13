package webcover

import (
	"encoding/base64"
	"os"
	"path/filepath"
	"testing"

	"github.com/chromedp/cdproto/css"
)

func TestStyleSheetOffset(t *testing.T) {
	h := &css.StyleSheetHeader{IsInline: true, StartLine: 9, StartColumn: 15}
	src := indexSource("😀a{}\nb{}")
	first, ok := src.cssBlock("index.html", h, 2, 6, true)
	if !ok || first.Line != 10 || first.Column != 17 || first.EndLine != 10 || first.EndColumn != 21 || !first.Hit {
		t.Errorf("first rule %+v, %v", first, ok)
	}
	second, ok := src.cssBlock("index.html", h, 6, 9, false)
	if !ok || second.Line != 11 || second.Column != 0 || second.EndColumn != 3 || second.Hit {
		t.Errorf("second rule %+v, %v", second, ok)
	}
	if _, ok := src.cssBlock("index.html", h, 9, 10, false); ok {
		t.Error("accepted invalid CSS range")
	}
}

func TestMapResources(t *testing.T) {
	const base = "http://127.0.0.1:1234"
	const raw = base + "/bundles/app.js"
	x := &execution{Report: &Report{}, server: &server{url: base}, assets: t.TempDir()}
	data := []byte(`{"version":3,"sources":["app.ts"],"mappings":"AAAA"}`)
	if err := os.WriteFile(filepath.Join(x.assets, "app.map"), data, 0600); err != nil {
		t.Fatal(err)
	}
	for _, ref := range []string{"../app.map", "data:application/json;base64," + base64.StdEncoding.EncodeToString(data)} {
		sm := x.sourceMap(raw, "bundles/app.js", ref)
		if len(sm[1]) != 1 || sm[1][0].file != "app.ts" {
			t.Errorf("%s: %v", ref, sm)
		}
	}
	if len(x.Warnings) != 0 {
		t.Fatalf("unexpected warnings %q", x.Warnings)
	}
	if sm := x.sourceMap(raw, "bundles/app.js", "gone.map"); sm != nil || len(x.Warnings) != 1 {
		t.Errorf("missing map=%v warnings=%v", sm, x.Warnings)
	}
	if got := assetName(base+"/", base); got != "index.html" {
		t.Errorf("root asset=%q", got)
	}
	if got := assetName(raw+"?cache=7", base); got != "bundles/app.js" {
		t.Errorf("asset=%q", got)
	}
}
