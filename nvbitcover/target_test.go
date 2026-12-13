package nvbitcover

import (
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
)

const targetTileSize = 32

type targetInput struct {
	Name   string
	Mode   int
	Bias   int32
	Limit  int32
	Values []int32
}

// referenceRaggedTile is the exact pure-Go CPU reference oracle matching
// tool/ragged_scale.cu with -DTARGET_FIXED=1.
func referenceRaggedTile(in targetInput) []int32 {
	n := len(in.Values)
	out := make([]int32, n)
	for i, v := range in.Values {
		switch in.Mode {
		case 0:
			out[i] = v + in.Bias
		case 1:
			switch {
			case v < 0:
				out[i] = 0
			case v > in.Limit:
				out[i] = in.Limit
			default:
				out[i] = v*2 + in.Bias
			}
		default:
			blockStart := (i / targetTileSize) * targetTileSize
			tileLen := min(targetTileSize, n-blockStart)
			tx := i - blockStart
			if tx+1 < tileLen {
				out[i] = v + in.Values[i+1] + in.Bias
			} else {
				out[i] = v*2 + in.Bias
			}
		}
	}
	return out
}

func encodeTargetInput(in targetInput) string {
	var sb strings.Builder
	fmt.Fprintf(&sb, "%d %d %d %d\n", in.Mode, in.Bias, in.Limit, len(in.Values))
	for i, v := range in.Values {
		if i > 0 {
			sb.WriteByte(' ')
		}
		sb.WriteString(strconv.FormatInt(int64(v), 10))
	}
	sb.WriteByte('\n')
	return sb.String()
}

func decodeTargetOutput(raw string) ([]int32, error) {
	lines := strings.Split(strings.TrimSpace(raw), "\n")
	if len(lines) < 2 {
		return nil, fmt.Errorf("nvbitcover: decode target output: expected 2 lines, got %d", len(lines))
	}
	hdr := strings.Fields(lines[0])
	if len(hdr) != 2 || hdr[0] != "OK" {
		return nil, fmt.Errorf("nvbitcover: decode target output: bad header %q", lines[0])
	}
	n, err := strconv.Atoi(hdr[1])
	if err != nil || n <= 0 {
		return nil, fmt.Errorf("nvbitcover: decode target output: invalid length %q", hdr[1])
	}
	fields := strings.Fields(lines[1])
	if len(fields) != n {
		return nil, fmt.Errorf("nvbitcover: decode target output: got %d values, want %d", len(fields), n)
	}
	out := make([]int32, n)
	for i, f := range fields {
		v, err := strconv.ParseInt(f, 10, 32)
		if err != nil {
			return nil, fmt.Errorf("nvbitcover: decode target output[%d]: %w", i, err)
		}
		out[i] = int32(v)
	}
	return out, nil
}

func seqValues(n int, start, step int32) []int32 {
	vals := make([]int32, n)
	for i := range n {
		vals[i] = start + int32(i)*step
	}
	return vals
}

func targetCorpus() []targetInput {
	return []targetInput{
		{Name: "mode0_full32", Mode: 0, Bias: 3, Limit: 50, Values: seqValues(32, 1, 1)},
		{Name: "mode0_ragged37", Mode: 0, Bias: -2, Limit: 50, Values: seqValues(37, -5, 2)},
		{Name: "mode1_clamp_full64", Mode: 1, Bias: 5, Limit: 20, Values: seqValues(64, -10, 1)},
		{Name: "mode1_clamp_ragged45", Mode: 1, Bias: 1, Limit: 15, Values: seqValues(45, -4, 1)},
		{Name: "mode2_full32", Mode: 2, Bias: 7, Limit: 50, Values: seqValues(32, 1, 1)},
		{Name: "mode2_full64", Mode: 2, Bias: -3, Limit: 50, Values: seqValues(64, 2, 1)},
		{Name: "mode2_ragged1", Mode: 2, Bias: 4, Limit: 50, Values: []int32{9}},
		{Name: "mode2_ragged37", Mode: 2, Bias: 4, Limit: 50, Values: seqValues(37, 1, 2)},
		{Name: "mode2_ragged50", Mode: 2, Bias: -1, Limit: 50, Values: seqValues(50, 3, 1)},
	}
}

func TestReferenceRaggedTileOracle(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name string
		in   targetInput
		want []int32
	}{
		{
			name: "mode0_linear",
			in:   targetInput{Mode: 0, Bias: 5, Limit: 10, Values: []int32{-2, 0, 7}},
			want: []int32{3, 5, 12},
		},
		{
			name: "mode1_clamp",
			in:   targetInput{Mode: 1, Bias: 3, Limit: 10, Values: []int32{-5, 0, 4, 10, 11}},
			want: []int32{0, 3, 11, 23, 10},
		},
		{
			name: "mode2_single_element_ragged",
			in:   targetInput{Mode: 2, Bias: 4, Values: []int32{9}},
			want: []int32{22}, // 9*2 + 4
		},
		{
			name: "mode2_three_element_ragged",
			in:   targetInput{Mode: 2, Bias: 1, Values: []int32{2, 5, 8}},
			want: []int32{8, 14, 17}, // 2+5+1, 5+8+1, 8*2+1
		},
		{
			name: "mode2_full_tile_boundary",
			in:   targetInput{Mode: 2, Bias: 0, Values: seqValues(32, 1, 1)},
			want: func() []int32 {
				want := make([]int32, 32)
				for i := range 31 {
					want[i] = int32(i+1) + int32(i+2)
				}
				want[31] = 64
				return want
			}(),
		},
		{
			name: "mode2_second_tile_ragged33",
			in:   targetInput{Mode: 2, Bias: 2, Values: seqValues(33, 1, 1)},
			want: func() []int32 {
				want := make([]int32, 33)
				for i := range 31 {
					want[i] = int32(i+1) + int32(i+2) + 2
				}
				want[31] = 32*2 + 2
				want[32] = 33*2 + 2
				return want
			}(),
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			got := referenceRaggedTile(tc.in)
			if !slices.Equal(got, tc.want) {
				t.Fatalf("referenceRaggedTile = %v, want %v", got, tc.want)
			}
		})
	}
}

func TestTargetCodecRoundTripAndRejectMalformed(t *testing.T) {
	t.Parallel()

	in := targetInput{Mode: 2, Bias: -3, Limit: 25, Values: []int32{1, -4, 9}}
	encoded := encodeTargetInput(in)
	wantEnc := "2 -3 25 3\n1 -4 9\n"
	if encoded != wantEnc {
		t.Fatalf("encodeTargetInput = %q, want %q", encoded, wantEnc)
	}

	got, err := decodeTargetOutput("OK 3\n10 -2 42\n")
	if err != nil {
		t.Fatalf("decodeTargetOutput unexpected err: %v", err)
	}
	if !slices.Equal(got, []int32{10, -2, 42}) {
		t.Fatalf("decodeTargetOutput = %v, want [10 -2 42]", got)
	}

	bad := []struct {
		name string
		raw  string
	}{
		{name: "empty", raw: ""},
		{name: "single_line", raw: "OK 1\n"},
		{name: "bad_header", raw: "ERR 1\n0\n"},
		{name: "zero_len", raw: "OK 0\n\n"},
		{name: "count_mismatch", raw: "OK 3\n1 2\n"},
		{name: "non_int", raw: "OK 2\n1 abc\n"},
	}
	for _, tc := range bad {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			if _, err := decodeTargetOutput(tc.raw); err == nil {
				t.Fatalf("decodeTargetOutput(%q) succeeded unexpectedly", tc.raw)
			}
		})
	}
}

func TestTargetSourceAndCorpus(t *testing.T) {
	t.Parallel()

	pkgDir, err := PackageDir()
	if err != nil {
		t.Fatal(err)
	}
	srcPath := filepath.Join(pkgDir, "tool", "ragged_scale.cu")
	src, err := os.ReadFile(srcPath)
	if err != nil {
		t.Fatalf("read %s: %v", srcPath, err)
	}
	if !strings.Contains(string(src), "TARGET_FIXED") {
		t.Fatalf("%s missing TARGET_FIXED macro", srcPath)
	}

	corpus := targetCorpus()
	var sawModes [3]bool
	var sawRaggedMode2 bool
	for _, c := range corpus {
		if c.Mode >= 0 && c.Mode < len(sawModes) {
			sawModes[c.Mode] = true
		}
		if c.Mode == 2 && len(c.Values)%targetTileSize != 0 && c.Values[len(c.Values)-1] != 0 {
			sawRaggedMode2 = true
		}
		if got := referenceRaggedTile(c); len(got) != len(c.Values) {
			t.Fatalf("corpus %s: len(oracle) = %d, want %d", c.Name, len(got), len(c.Values))
		}
	}
	for mode, ok := range sawModes {
		if !ok {
			t.Fatalf("targetCorpus missing mode %d", mode)
		}
	}
	if !sawRaggedMode2 {
		t.Fatal("targetCorpus missing ragged mode 2 trigger case")
	}
}

func TestTargetNativeSkipWhenUnconfigured(t *testing.T) {
	t.Setenv(EnvNativeGate, "")
	t.Setenv(EnvNVBitPath, "")
	if os.Getenv(EnvNativeGate) == "1" {
		t.Fatal("EnvNativeGate unexpectedly set")
	}
	if _, err := LocateNVBit(""); err == nil {
		t.Fatal("LocateNVBit succeeded with empty NVBIT_PATH")
	}
}
