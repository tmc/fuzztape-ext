package main

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"strings"
	"unicode/utf8"
)

const maxInput = 8 << 20

type input struct {
	Run     *runInfo          `json:"run,omitempty"`
	Records []json.RawMessage `json:"records,omitempty"`
	Reduced json.RawMessage   `json:"reduced,omitempty"`
}

// Preserve unknown fields and numeric precision when embedding the file.
// Read enough of the envelope to reject an unusable input at the command line.
type record struct {
	V    int     `json:"v"`
	Kind string  `json:"kind"`
	Test *string `json:"test"`
	Ops  []struct {
		Name    *string `json:"name"`
		Outcome string  `json:"outcome"`
		Args    string  `json:"args"`
		State   string  `json:"state"`
		Reason  string  `json:"reason"`
	} `json:"ops"`
	Package    string   `json:"package"`
	Site       string   `json:"site"`
	Notes      []string `json:"notes"`
	Failures   []string `json:"failures"`
	ShrunkFrom *int     `json:"shrunk_from"`
	Hex        *string  `json:"hex"`
	Splits     []int    `json:"splits"`
	Phase      string   `json:"phase"`
	Op         *int     `json:"op"`
	Message    *string  `json:"message"`
	Source     string   `json:"source"`
	Token      *string  `json:"token"`
	Replay     *string  `json:"replay"`
	Reason     *string  `json:"reason"`
	Summary    *string  `json:"summary"`
	Failed     *bool    `json:"failed"`
}

func load(names []string, shrunk string, stdin io.Reader) (input, error) {
	var data input
	for _, name := range names {
		if name == "-" {
			continue
		}
		if info, err := os.Stat(name); err == nil && info.IsDir() {
			if len(names) != 1 || shrunk != "" {
				return data, fmt.Errorf("supply a run directory by itself")
			}
			return loadRun(name)
		}
	}
	if shrunk != "" {
		if len(names) != 1 {
			return data, fmt.Errorf("-shrunk requires one original execution")
		}
		names = []string{names[0], shrunk}
	}
	remaining := int64(maxInput)
	var original string
	for i, name := range names {
		var b []byte
		var err error
		if name == "-" {
			if stdin == nil {
				return data, fmt.Errorf("standard input specified twice")
			}
			b, err = io.ReadAll(io.LimitReader(stdin, remaining+1))
			stdin = nil
		} else {
			f, e := os.Open(name)
			if e != nil {
				return data, e
			}
			b, err = io.ReadAll(io.LimitReader(f, remaining+1))
			f.Close()
		}
		if err != nil {
			return data, fmt.Errorf("read %s: %w", name, err)
		}
		remaining -= int64(len(b))
		if remaining < 0 {
			return data, fmt.Errorf("input exceeds 8 MiB")
		}
		entries, err := parseReport(name, b)
		if err != nil {
			return data, err
		}
		if len(entries) == 0 {
			return data, fmt.Errorf("%s: empty report", name)
		}
		if shrunk != "" {
			if len(entries) != 1 || entries[0].kind != "execution" {
				return data, fmt.Errorf("%s: expected one execution", name)
			}
			if i == 1 {
				if entries[0].test != original {
					return data, fmt.Errorf("recordings are for different tests")
				}
				data.Reduced = entries[0].raw
				continue
			}
			original = entries[0].test
		}
		for _, e := range entries {
			data.Records = append(data.Records, e.raw)
		}
	}
	return data, nil
}

// A manifest refers to physical lines, including any intervening blanks.
type entry struct {
	line                   int
	kind, test, pkg, token string
	raw                    json.RawMessage
}

func parseReport(name string, b []byte) ([]entry, error) {
	var entries []entry
	line := 0
	for raw := range bytes.Lines(b) {
		line++
		raw = bytes.TrimSpace(raw)
		if len(raw) == 0 {
			continue
		}
		var r record
		if err := r.parse(raw); err != nil {
			return nil, fmt.Errorf("%s:%d: %w", name, line, err)
		}
		e := entry{line: line, kind: r.Kind, test: *r.Test, pkg: r.Package, raw: raw}
		if r.Token != nil {
			e.token = *r.Token
		}
		entries = append(entries, e)
	}
	return entries, nil
}

func (r *record) parse(raw []byte) error {
	if !utf8.Valid(raw) {
		return fmt.Errorf("invalid UTF-8")
	}
	if err := json.Unmarshal(raw, r); err != nil {
		return err
	}
	if r.V != 1 || r.Test == nil {
		return fmt.Errorf("expected a Fuzztape v1 record with a test name")
	}
	switch r.Kind {
	case "health":
		if r.Summary == nil || r.Failed == nil {
			return fmt.Errorf("invalid health record")
		}
		return nil
	case "pass", "rejected":
		if r.Token == nil || r.Source != "replay" || r.Kind == "rejected" && r.Reason == nil {
			return fmt.Errorf("invalid replay record")
		}
		return nil
	case "failure":
		if r.Source != "replay" && r.Source != "seed" && r.Source != "search" || r.Token == nil || r.Replay == nil {
			return fmt.Errorf("invalid failure record")
		}
	case "execution":
	default:
		return fmt.Errorf("unknown record kind %q", r.Kind)
	}
	if r.Kind == "execution" && r.Ops == nil {
		return fmt.Errorf("missing operation list")
	}
	for i, op := range r.Ops {
		if op.Name == nil || op.Outcome != "applied" && op.Outcome != "rejected" && op.Outcome != "failed" {
			return fmt.Errorf("invalid operation %d", i)
		}
	}
	n := len(r.Ops)
	if r.ShrunkFrom != nil && *r.ShrunkFrom <= n {
		return fmt.Errorf("invalid original operation count")
	}
	if r.Kind == "failure" || r.Phase != "" || r.Op != nil || r.Message != nil {
		if r.Op == nil || r.Message == nil {
			return fmt.Errorf("missing failure details")
		}
		switch r.Phase {
		case "init":
			if *r.Op != -1 {
				return fmt.Errorf("invalid init failure index")
			}
		case "apply", "check", "cleanup":
			first := 0
			if r.Phase == "cleanup" {
				first = -1
			}
			// A timed-out replay can lose its entire operation trace.
			missing := r.Kind == "failure" && n == 0
			if *r.Op < first || !missing && *r.Op >= n {
				return fmt.Errorf("invalid failure index")
			}
		default:
			return fmt.Errorf("invalid failure phase")
		}
	}
	if r.Kind == "execution" {
		if r.Hex == nil || len(*r.Hex)%2 != 0 || strings.Trim(*r.Hex, "0123456789abcdefABCDEF") != "" {
			return fmt.Errorf("invalid tape bytes")
		}
		if r.Splits == nil || len(r.Splits) < n || len(r.Splits) > n+1 {
			return fmt.Errorf("invalid split count")
		}
		last := -1
		for i, v := range r.Splits {
			if v <= last || v > len(*r.Hex)/2 || i < n && v == len(*r.Hex)/2 {
				return fmt.Errorf("invalid split %d", i)
			}
			last = v
		}
	}
	return nil
}
