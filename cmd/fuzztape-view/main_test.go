package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

const (
	execution = `{"v":1,"kind":"execution","test":"TestA","hex":"01","ops":[{"name":"add","outcome":"applied"}],"splits":[0]}`
	health    = `{"v":1,"kind":"health","test":"TestA","summary":"</script><b>","failed":false,"extra":9007199254740993}`
)

func TestHTML(t *testing.T) {
	var out bytes.Buffer
	if err := run([]string{"-o", "-", "-"}, strings.NewReader(health+"\r\n\n"+execution), &out, io.Discard); err != nil {
		t.Fatal(err)
	}
	_, rest, ok := strings.Cut(out.String(), `<script id="report" type="application/json">`)
	if !ok {
		t.Fatal("missing report")
	}
	body, _, ok := strings.Cut(rest, "</script>")
	var data input
	if !ok || json.Unmarshal([]byte(body), &data) != nil || len(data.Records) != 2 {
		t.Fatalf("invalid embedded JSON: %.160s", body)
	}
	if strings.Contains(body, "<") || !strings.Contains(body, "9007199254740993") || string(data.Records[1]) != execution {
		t.Errorf("unsafe or lossy embedding: %.320s", body)
	}
}

func TestOutput(t *testing.T) {
	name := filepath.Join(t.TempDir(), "gallery.html")
	args := []string{"-o", name}
	if err := run(args, nil, io.Discard, io.Discard); err != nil {
		t.Fatal(err)
	}
	info, err := os.Stat(name)
	if err != nil {
		t.Fatal(err)
	}
	if info.Size() == 0 || info.Mode().Perm()&0077 != 0 {
		t.Errorf("unexpected output file: %v", info)
	}
	if err := run(args, nil, io.Discard, io.Discard); !errors.Is(err, os.ErrExist) {
		t.Fatalf("overwriting output: %v", err)
	}
}

func TestLoad(t *testing.T) {
	name := filepath.Join(t.TempDir(), "small.jsonl")
	const small = `{"v":1,"kind":"execution","test":"TestA","hex":"","ops":[],"splits":[]}`
	if err := os.WriteFile(name, []byte(small), 0600); err != nil {
		t.Fatal(err)
	}
	in, err := load([]string{"-"}, name, strings.NewReader(execution))
	if err != nil || len(in.Records) != 1 || string(in.Reduced) != small {
		t.Fatalf("pair: %s, %v", in.Reduced, err)
	}
	in, err = load([]string{name, "-"}, "", strings.NewReader(health))
	if err != nil || len(in.Records) != 2 || string(in.Records[0]) != small {
		t.Fatalf("two inputs: %v, %v", in, err)
	}
	for _, tt := range []struct{ input, shrunk, want string }{
		{"\n\t", "", "empty report"},
		{"\n" + health + "\n{", "", "-:3:"},
		{"\xff", "", "UTF-8"},
		{`{"v":2,"test":"T"}`, "", "v1"},
		{`{"v":1,"kind":"pass","test":"T"}`, "", "invalid replay"},
		{strings.Replace(execution, "[0]", "[1]", 1), "", "invalid split"},
		{strings.Replace(execution, "01", "ax", 1), "", "invalid tape"},
		{strings.Replace(execution, "applied", "unknown", 1), "", "invalid operation"},
		{strings.Replace(execution, `"hex"`, `"op":0,"hex"`, 1), "", "missing failure details"},
		{strings.Replace(execution, "TestA", "TestB", 1), name, "different tests"},
		{health, name, "expected one execution"},
		{execution + "\n" + execution, name, "expected one execution"},
	} {
		_, err := load([]string{"-"}, tt.shrunk, strings.NewReader(tt.input))
		if err == nil || !strings.Contains(err.Error(), tt.want) {
			t.Errorf("load(%.80q) = %v, want %q", tt.input, err, tt.want)
		}
	}
	if _, err := load([]string{"-", "-"}, "", strings.NewReader(health)); err == nil {
		t.Error("accepted repeated stdin")
	}
	if _, err := load([]string{name, "-"}, "", strings.NewReader(strings.Repeat(" ", maxInput))); err == nil || !strings.Contains(err.Error(), "8 MiB") {
		t.Errorf("combined limit: %v", err)
	}
}

func TestServer(t *testing.T) {
	for _, addr := range []string{":0", "0.0.0.0:0", "[::]:0"} {
		if l, err := listen(addr); err == nil {
			l.Close()
			t.Errorf("accepted %s", addr)
		}
	}
	h := handler([]byte("viewer"))
	for _, tt := range []struct {
		method, path string
		status       int
	}{
		{"GET", "/", 200}, {"GET", "/input.jsonl", 404}, {"POST", "/", 405},
	} {
		w := httptest.NewRecorder()
		h.ServeHTTP(w, httptest.NewRequest(tt.method, tt.path, nil))
		if w.Code != tt.status {
			t.Errorf("%s %s = %d, want %d", tt.method, tt.path, w.Code, tt.status)
		}
		if w.Code == 200 && (w.Body.String() != "viewer" || w.Header().Get("Cache-Control") != "no-store") {
			t.Error("unexpected viewer response")
		}
	}
}
