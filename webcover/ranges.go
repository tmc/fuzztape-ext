package webcover

import (
	"cmp"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"path"
	"slices"
	"strings"
	"unicode/utf16"
)

// Both V8 and CSS use UTF-16 code units. Line numbers are one-based.
type sourceText struct {
	text   []uint16
	starts []int
}

func indexSource(source string) sourceText {
	t := sourceText{utf16.Encode([]rune(source)), []int{0}}
	for i, ch := range t.text {
		switch ch {
		case '\r':
			if i+1 < len(t.text) && t.text[i+1] == '\n' {
				continue
			}
		case '\n', '\u2028', '\u2029':
		default:
			continue
		}
		t.starts = append(t.starts, i+1)
	}
	return t
}

func (t sourceText) position(offset int) (int, int) {
	i, _ := slices.BinarySearch(t.starts, offset+1)
	return i, offset - t.starts[i-1]
}

// A source map gives original points only, not the ends of original spans.
// An empty file explicitly switches back to generated positions.
type mapping struct {
	column                       int
	file, name                   string
	originalLine, originalColumn int
}
type sourceMap map[int][]mapping

// Decode a single signed source map VLQ, rejecting values outside 32 bits.
func vlq(s string) (int, string, error) {
	const digits = "ABCDEFGHIJKLMNOPQRSTUVWXYZabcdefghijklmnopqrstuvwxyz0123456789+/"
	var value uint64
	for i := 0; i < len(s) && i < 7; i++ {
		n := strings.IndexByte(digits, s[i])
		if n < 0 {
			break
		}
		value |= uint64(n&31) << (5 * i)
		if n < 32 {
			if value>>32 != 0 {
				break
			}
			v := int(value >> 1)
			if value&1 != 0 {
				v = -v
			}
			return v, s[i+1:], nil
		}
	}
	return 0, "", errors.New("invalid source map VLQ")
}

func parseMap(data []byte) (sourceMap, error) {
	var m struct {
		Version        int
		SourceRoot     string
		Sources, Names []string
		Mappings       *string
	}
	if err := json.Unmarshal(data, &m); err != nil {
		return nil, err
	}
	if m.Version != 3 || m.Mappings == nil {
		return nil, errors.New("expected flat v3 source map")
	}
	for i, file := range m.Sources {
		if m.SourceRoot == "" || strings.HasPrefix(file, "/") {
			continue
		}
		if u, err := url.Parse(file); err == nil && u.IsAbs() {
			continue
		}
		if scheme, tail, ok := strings.Cut(m.SourceRoot, "://"); ok {
			m.Sources[i] = scheme + "://" + path.Join(tail, file)
		} else {
			m.Sources[i] = path.Join(m.SourceRoot, file)
		}
	}
	sm := sourceMap{}
	// V3 encodes deltas for generated column, source index, original
	// line, original column and name index. Only the first resets per line.
	var fields [5]int
	for i, line := range strings.Split(*m.Mappings, ";") {
		if line == "" {
			continue
		}
		fields[0] = 0
		for token := range strings.SplitSeq(line, ",") {
			n := 0
			for token != "" {
				if n == len(fields) {
					return nil, errors.New("too many mapping fields")
				}
				v, rest, err := vlq(token)
				if err != nil {
					return nil, err
				}
				if n == 0 && v < 0 {
					return nil, errors.New("unsorted source map")
				}
				fields[n] += v
				if fields[n] < 0 || fields[n] > 1<<31-1 {
					return nil, errors.New("source map field out of bounds")
				}
				n++
				token = rest
			}
			point := mapping{column: fields[0]}
			switch n {
			case 5:
				if fields[4] >= len(m.Names) {
					return nil, errors.New("invalid source map name index")
				}
				point.name = m.Names[fields[4]]
				fallthrough
			case 4:
				if fields[1] >= len(m.Sources) {
					return nil, fmt.Errorf("invalid source index %d", fields[1])
				}
				point.file = m.Sources[fields[1]]
				point.originalLine = fields[2] + 1
				point.originalColumn = fields[3]
			case 1: // Generated code without an original position.
			default:
				return nil, errors.New("invalid source map segment")
			}
			sm[i+1] = append(sm[i+1], point)
		}
	}
	return sm, nil
}

// Split at each source-map boundary, even on a single minified line.
func (sm sourceMap) span(line, col, end int) (mapping, int) {
	points := sm[line]
	i, _ := slices.BinarySearchFunc(points, col+1, func(p mapping, c int) int { return cmp.Compare(p.column, c) })
	if i < len(points) {
		end = min(end, points[i].column)
	}
	if i == 0 {
		return mapping{}, end
	}
	return points[i-1], end
}

// The innermost range wins, including when a cold branch is nested
// inside a hot function. Never credit the exclusive end of a range.
func (t sourceText) segments(ranges []Range, sm sourceMap, lineOffset, columnOffset int) []Block {
	ranges = slices.Clone(ranges)
	slices.SortStableFunc(ranges, func(a, b Range) int {
		if a.Start != b.Start {
			return cmp.Compare(a.Start, b.Start)
		}
		return cmp.Compare(b.End, a.End)
	})
	var blocks []Block
	emit := func(r Range, lo, hi int) {
		for lo < hi {
			line, col := t.position(lo)
			start := t.starts[line-1]
			end := hi
			if line < len(t.starts) {
				end = min(end, t.starts[line])
			}
			m, limit := sm.span(line, col, end-start)
			end = start + limit
			if strings.TrimSpace(string(utf16.Decode(t.text[lo:end]))) != "" {
				b := Block{
					Layer: "js", File: r.Asset, Function: r.Function, Hit: r.Count > 0,
					Line: line + lineOffset, Column: col,
					EndLine: line + lineOffset, EndColumn: limit,
				}
				if m.file != "" {
					b.File = m.file
					b.Line, b.EndLine = m.originalLine, m.originalLine
					b.Column, b.EndColumn = m.originalColumn, m.originalColumn+1
					if m.name != "" {
						b.Function = m.name
					}
				} else if line == 1 {
					b.Column += columnOffset
					b.EndColumn += columnOffset
				}
				blocks = append(blocks, b)
			}
			lo = end
		}
	}
	var stack []Range
	pos := 0
	flush := func(stop int) {
		for len(stack) > 0 {
			r := stack[len(stack)-1]
			end := min(stop, r.End)
			emit(r, pos, end)
			pos = end
			if end < r.End {
				return
			}
			stack = stack[:len(stack)-1]
		}
	}
	for _, r := range ranges {
		if r.Start < 0 || r.Start >= r.End || r.End > len(t.text) {
			continue
		}
		flush(r.Start)
		stack = append(stack, r)
		pos = r.Start
	}
	flush(len(t.text))
	return blocks
}
