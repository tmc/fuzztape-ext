package webcover

import (
	"context"
	"fmt"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/tmc/covutil"
	"github.com/tmc/fuzztape-ext/seedcover"
	"slices"
)

func TestBackendIntervals(t *testing.T) {
	if testing.Short() {
		t.Skip("builds a covered Go binary")
	}
	root := t.TempDir()
	bin := filepath.Join(root, "shop.exe")
	cmd := exec.Command("go", "build", "-p=4", "-cover", "-covermode=atomic", "-coverpkg=./testdata/shop,github.com/tmc/fuzztape-examples/fullstackshop", "-o", bin, "./testdata/shop")
	if data, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("build server: %v: %s", err, data)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
	defer cancel()
	s, err := startServer(ctx, bin)
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		if err := s.close(); err != nil {
			t.Error(err)
		}
		if _, err := os.Stat(s.tmp); !os.IsNotExist(err) {
			t.Errorf("backend scratch left behind: %v", err)
		}
	}()
	loader := covutil.NewBatchLoader()
	var id int
	for i, n := range []int{1, 0, 2, 1} {
		for j := 0; j < n; j++ {
			req, err := http.NewRequestWithContext(ctx, "GET", s.url+"/api/state", nil)
			if err != nil {
				t.Fatal(err)
			}
			resp, err := http.DefaultClient.Do(req)
			if err != nil {
				t.Fatal(err)
			}
			resp.Body.Close()
			id++
			if got := resp.Header.Get("X-Webcover-ID"); got != fmt.Sprint(id) {
				t.Fatalf("request ID %q, want %d", got, id)
			}
		}
		var step Step
		if err := s.snapshot(root, fmt.Sprintf("cmd-%d", i), &step); err != nil {
			t.Fatal(err)
		}
		if len(step.Requests) != n {
			t.Errorf("interval %d: %d requests, want %d", i, len(step.Requests), n)
		}
		dir := filepath.Join(root, step.Pod)
		if err := os.WriteFile(filepath.Join(dir, "manifest.json"), []byte("{}"), 0600); err != nil {
			t.Fatal(err)
		}
		pod, err := loader.LoadPodDir(dir)
		if err != nil {
			t.Fatal(err)
		}
		var hits int
		for key, counts := range pod.Counters {
			if strings.HasSuffix(key.FuncName, ".handleState") {
				hits += int(counts[0])
			}
		}
		if hits != n {
			t.Errorf("interval %d: handleState count %d, want %d", i, hits, n)
		}
	}
	corpus, err := seedcover.LoadCorpus(root)
	if err != nil {
		t.Fatal(err)
	}
	for _, b := range corpus.Blocks() {
		if strings.HasSuffix(b.Function.FuncName, ".handleState") && b.Index == 0 {
			if got := corpus.WhoHits(b); !slices.Equal(got, []seedcover.Seed{"cmd-0", "cmd-2", "cmd-3"}) {
				t.Errorf("bridge hits %v", got)
			}
			return
		}
	}
	t.Error("no handleState block in bridge")

}

func TestBackendFailure(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("requires /bin/sh")
	}
	for _, tc := range []struct{ name, body, want string }{
		{"exit", "exit 3", "exit status 3"},
		{"url", "echo '\"http://example.org:80\"'", "invalid backend URL"},
		{"snapshot", "echo '\"http://127.0.0.1:9000\"'; read dir; echo '[]'", "no coverage files"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			file := filepath.Join(dir, "server")
			if err := os.WriteFile(file, []byte("#!/bin/sh\n"+tc.body+"\n"), 0700); err != nil {
				t.Fatal(err)
			}
			ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
			defer cancel()
			s, err := startServer(ctx, file)
			if err == nil {
				err = s.snapshot(dir, "unused", new(Step))
				if e := s.close(); e != nil {
					t.Error(e)
				}
			}
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Errorf("got %v, want %q", err, tc.want)
			}
		})
	}
}

func TestBackendRejectsInvalidIntervals(t *testing.T) {
	key := covutil.PkgFuncKey{PkgPath: "p", FuncName: "f"}
	meta := covutil.MetaFile{
		Mode: covutil.ModeAtomic, Granularity: covutil.GranularityBlock,
		Packages: []covutil.PackageMeta{{Path: "p", Functions: []covutil.FuncDesc{{FuncName: "f", Units: []covutil.CoverableUnit{{NumStmt: 1}}}}}},
	}
	prev := &covutil.Profile{Meta: meta, Counters: map[covutil.PkgFuncKey][]uint32{key: {2}}}
	for _, tc := range []struct {
		name   string
		change func(*covutil.Profile)
	}{
		{"mode", func(p *covutil.Profile) { p.Meta.Mode = covutil.ModeCount }},
		{"metadata", func(p *covutil.Profile) { p.Meta.FileHash[0]++ }},
		{"missing", func(p *covutil.Profile) { delete(p.Counters, key) }},
		{"shape", func(p *covutil.Profile) { p.Counters[key] = []uint32{1, 2} }},
		{"reset", func(p *covutil.Profile) { p.Counters[key][0] = 1 }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			next := &covutil.Profile{Meta: meta, Counters: map[covutil.PkgFuncKey][]uint32{key: {3}}}
			tc.change(next)
			if _, err := interval(prev, next); err == nil {
				t.Fatal("accepted invalid counter snapshot")
			}
		})
	}
}
