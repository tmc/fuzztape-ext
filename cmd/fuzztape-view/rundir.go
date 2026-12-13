package main

import (
	"encoding/json"
	"fmt"
	"io"
	"io/fs"
	"os"
	"strings"
)

// Export only what the reader uses. In particular, discovery arguments,
// local build paths and unrelated replay tokens stay in the manifest.
type runInfo struct {
	Exit       *int         `json:"exit"`
	Cumulative []coverage   `json:"cumulative"`
	Replays    [][]coverage `json:"replays"`
}

type coverage struct {
	Collector string `json:"collector"`
	Build     string `json:"build"`
	Unit      string `json:"unit"`
	Available bool   `json:"available"`
}

type manifest struct {
	V         int `json:"v"`
	Discovery struct {
		Exit *int `json:"exit_status"`
	} `json:"discovery"`
	Captures []capture `json:"captures"`
	Records  []link    `json:"records"`
}

type capture struct {
	Path, Collector, Build, Unit, Scope, Package, Test, Status string
	Line                                                       int `json:"report_line"`
	Input                                                      struct{ ID, Token string }
}

type link struct {
	Line              int
	Kind, Test, Token string
	Captures          []string
}

func loadRun(dir string) (input, error) {
	var data input
	root, err := os.OpenRoot(dir)
	if err != nil {
		return data, err
	}
	defer root.Close()
	b, err := readRunFile(root, "manifest.json", maxInput)
	if err != nil {
		return data, fmt.Errorf("%s: %w", dir, err)
	}
	var m manifest
	if err := json.Unmarshal(b, &m); err != nil {
		return data, fmt.Errorf("%s/manifest.json: %w", dir, err)
	}
	if m.V != 2 {
		return data, fmt.Errorf("%s: expected a v2 run manifest", dir)
	}
	b, err = readRunFile(root, "report.jsonl", maxInput-len(b))
	if err != nil {
		return data, fmt.Errorf("%s: %w", dir, err)
	}
	entries, err := parseReport(dir+"/report.jsonl", b)
	if err != nil {
		return data, err
	}

	info := &runInfo{Exit: m.Discovery.Exit}
	data.Run = info
	byPath := make(map[string]capture)
	for _, c := range m.Captures {
		if _, ok := byPath[c.Path]; ok {
			return input{}, fmt.Errorf("duplicate capture %q", c.Path)
		}
		byPath[c.Path] = c
		if c.Scope == "run" {
			info.Cumulative = append(info.Cumulative, c.coverage(root))
		}
	}
	byLine := make(map[int]link)
	for _, l := range m.Records {
		if _, ok := byLine[l.Line]; ok {
			return input{}, fmt.Errorf("duplicate manifest record for line %d", l.Line)
		}
		byLine[l.Line] = l
	}
	for _, e := range entries {
		data.Records = append(data.Records, e.raw)
		var replays []coverage
		l := byLine[e.line]
		// A line number alone is not an identity. A rewritten report may
		// name a different input at the same line.
		if e.token != "" && l.Token == e.token && l.Kind == e.kind && l.Test == e.test {
			for _, path := range l.Captures {
				c := byPath[path]
				if c.Scope != "replay" || c.Test != e.test || c.Input.Token != e.token ||
					c.Line != 0 && c.Line != e.line || e.pkg != "" && c.Package != e.pkg {
					continue
				}
				replays = append(replays, c.coverage(root))
			}
		}
		info.Replays = append(info.Replays, replays)
	}
	return data, nil
}

func readRunFile(root *os.Root, name string, limit int) ([]byte, error) {
	f, err := root.Open(name)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	b, err := io.ReadAll(io.LimitReader(f, int64(limit)+1))
	if err != nil {
		return nil, err
	}
	if len(b) > limit {
		return nil, fmt.Errorf("input exceeds 8 MiB")
	}
	return b, nil
}

// A matching metadata and counter pair establishes file presence only.
// No hit count can be inferred from the manifest or the file names.
func (c capture) coverage(root *os.Root) coverage {
	row := coverage{Collector: c.Collector, Build: c.Build, Unit: c.Unit}
	base := "cover/" + c.Collector + "/" + c.Build + "/"
	path := base + "run"
	if c.Scope == "replay" {
		path = base + "seeds/" + c.Input.ID
	}
	if c.Status != "complete" || c.Path != path || !fs.ValidPath(path) {
		return row
	}
	files, err := fs.ReadDir(root.FS(), path)
	if err != nil {
		return row
	}
	for _, f := range files {
		if !f.Type().IsRegular() {
			continue
		}
		s, ok := strings.CutPrefix(f.Name(), "covcounters.")
		if !ok {
			continue
		}
		hash, _, ok := strings.Cut(s, ".")
		if !ok || hash == "" {
			continue
		}
		meta, err := root.Lstat(path + "/covmeta." + hash)
		if err == nil && meta.Mode().IsRegular() {
			row.Available = true
			break
		}
	}
	return row
}
