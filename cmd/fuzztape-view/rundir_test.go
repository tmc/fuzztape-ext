package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

const failureLine = `{"v":1,"kind":"failure","test":"TestA","package":"p","token":"final","source":"search","replay":"go test","phase":"check","message":"oops","op":1,"shrunk_from":6}`

func TestRun(t *testing.T) {
	const replay = "cover/go/demo/seeds/final"
	const cumulative = "cover/go/demo/run"
	const index = `{"v":2,"discovery":{"exit_status":1,"args":["private-argument"]},
    "captures":[
      {"scope":"run","path":"cover/go/demo/run","collector":"go","build":"demo","unit":"blocks","status":"complete"},
      {"scope":"replay","path":"cover/go/demo/seeds/final","collector":"go","build":"demo","unit":"blocks","status":"complete",
       "package":"p","test":"TestA","report_line":2,"input":{"id":"final","token":"final"}}
    ],
    "records":[{"line":2,"test":"TestA","kind":"failure","token":"final","captures":["cover/go/demo/run","cover/go/demo/seeds/final"]}]}`
	dir := t.TempDir()
	write := func(path, s string) {
		t.Helper()
		name := filepath.Join(dir, path)
		if err := os.MkdirAll(filepath.Dir(name), 0700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(name, []byte(s), 0600); err != nil {
			t.Fatal(err)
		}
	}
	write("report.jsonl", "\n"+failureLine+"\n"+health+"\n")
	for _, path := range []string{replay, cumulative} {
		write(path+"/covmeta.abc", "meta")
		write(path+"/covcounters.abc.1.2", "counter")
	}
	for _, tt := range []struct {
		name, from, to string
		want           int
	}{
		{"linked", "", "", 1},
		{"wrong line", `"line":2`, `"line":1`, 0},
		{"wrong scope", `"scope":"replay"`, `"scope":"other"`, 0},
		{"wrong token", `"token":"final"`, `"token":"search"`, 0},
		{"wrong package", `"package":"p"`, `"package":"q"`, 0},
		{"wrong capture line", `"report_line":2`, `"report_line":1`, 0},
	} {
		t.Run(tt.name, func(t *testing.T) {
			write("manifest.json", strings.Replace(index, tt.from, tt.to, 1))
			d, err := load([]string{dir}, "", nil)
			if err != nil {
				t.Fatal(err)
			}
			info := d.Run
			if info == nil || info.Exit == nil || *info.Exit != 1 || len(d.Records) != 2 || len(info.Replays) != 2 ||
				len(info.Replays[0]) != tt.want || len(info.Replays[1]) != 0 || len(info.Cumulative) != 1 || !info.Cumulative[0].Available {
				t.Fatalf("run = %+v", info)
			}
			if tt.want == 1 && !info.Replays[0][0].Available {
				t.Fatal("missing replay capture")
			}
			if b, err := json.Marshal(d); err != nil || strings.Contains(string(b), "private-argument") {
				t.Fatal("unexpected manifest data", err)
			}
		})
	}
	write("manifest.json", index)
	if err := os.Remove(filepath.Join(dir, replay, "covmeta.abc")); err != nil {
		t.Fatal(err)
	}
	write(replay+"/covmeta.different", "meta")
	d, err := loadRun(dir)
	if err != nil || d.Run.Replays[0][0].Available {
		t.Fatal("mismatched metadata was accepted", err)
	}
	write("report.jsonl", "")
	d, err = loadRun(dir)
	if err != nil || len(d.Records) != 0 || *d.Run.Exit != 1 {
		t.Fatalf("empty run: %+v %v", d, err)
	}
	if _, err := load([]string{dir, "-"}, "", nil); err == nil {
		t.Error("accepted mixed input")
	}
	write("manifest.json", `{"v":3}`)
	if _, err := loadRun(dir); err == nil {
		t.Error("accepted unknown manifest version")
	}
}
