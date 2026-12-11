package flaky_test

import (
	"encoding/base64"
	"encoding/binary"
	"hash/crc32"
	"sync/atomic"
	"testing"

	"github.com/tmc/fuzztape"
	"github.com/tmc/fuzztape-exp/flaky"
)

func makeTestToken(seed uint64, data []byte) string {
	tbl := crc32.MakeTable(crc32.Castagnoli)
	buf := make([]byte, 0, 1+1+8+binary.MaxVarintLen64+len(data)+4)
	buf = append(buf, 1, 0)
	buf = binary.BigEndian.AppendUint64(buf, seed)
	buf = binary.AppendUvarint(buf, uint64(len(data)))
	buf = append(buf, data...)
	sum := crc32.Checksum(buf, tbl)
	buf = binary.BigEndian.AppendUint32(buf, sum)
	return "ft1_" + base64.RawURLEncoding.EncodeToString(buf)
}

func TestReplayTokenRoundTrip(t *testing.T) {
	input := []byte{0, 99}
	tok := makeTestToken(42, input)
	seed, got, err := flaky.DecodeToken(tok)
	if err != nil {
		t.Fatalf("DecodeToken: %v", err)
	}
	if seed != 42 || string(got) != string(input) {
		t.Fatalf("DecodeToken = (%d, %x), want (42, %x)", seed, got, input)
	}

	m := fuzztape.Machine[int]{
		MaxOps: 2,
		Init:   func(*fuzztape.T) int { return 0 },
		Ops: []fuzztape.Op[int]{
			{Name: "step", Apply: func(ft *fuzztape.T, _ int) {
				if ft.Byte() == 99 {
					ft.Fatalf("hit 99")
				}
			}},
		},
	}
	rate, err := flaky.ReplayToken(m, tok, 5)
	if err != nil {
		t.Fatalf("ReplayToken: %v", err)
	}
	if rate.Hits != 5 || rate.Trials != 5 {
		t.Fatalf("rate = %s, want 5/5", rate)
	}
}

// TestShrinkFlakyReproducer verifies that repeated-trial shrinking (3-of-5)
// shrinks a 75%-reproducible flaky failure cleanly to a minimal input while
// preserving high reproduction rate.
func TestShrinkFlakyReproducer(t *testing.T) {
	var calls atomic.Int64
	m := fuzztape.Machine[int]{
		MaxOps: 16,
		Init:   func(*fuzztape.T) int { return 0 },
		Ops: []fuzztape.Op[int]{
			{Name: "draw", Apply: func(ft *fuzztape.T, _ int) {
				if ft.Byte() == 77 {
					// Fails 3 out of 4 executions (75% flaky).
					if calls.Add(1)%4 != 0 {
						ft.Fatalf("flaky hit 77")
					}
				}
			}},
		},
	}

	// Input with lots of padding around the triggering byte 77.
	input := []byte{0, 1, 0, 2, 0, 3, 0, 4, 0, 77, 0, 5, 0, 6, 0, 7}
	res := flaky.Shrink(m, input, flaky.ShrinkOptions{Trials: 5, MinHits: 3})
	t.Logf("flaky shrink: %d -> %d bytes, orig=%s shrunk=%s evaluated=%d",
		len(res.Original), len(res.Shrunk), res.OriginalRate, res.ShrunkRate, res.Evaluated)
	if len(res.Shrunk) >= len(res.Original) {
		t.Fatalf("expected shrunk input smaller than %d bytes, got %d (%x)", len(res.Original), len(res.Shrunk), res.Shrunk)
	}
	if len(res.Shrunk) > 3 {
		t.Fatalf("expected minimal shrunk input (<=3 bytes), got %d (%x)", len(res.Shrunk), res.Shrunk)
	}
	if res.ShrunkRate.Hits < 3 {
		t.Fatalf("shrunk reproduction rate degraded below 3/5: %s", res.ShrunkRate)
	}
}

// TestShrinkRejectsLowRateFlake verifies that a candidate reproducing below
// MinHits (e.g. 1/5) is not falsely accepted as a shrunk reproducer.
func TestShrinkRejectsLowRateFlake(t *testing.T) {
	var calls atomic.Int64
	m := fuzztape.Machine[int]{
		MaxOps: 4,
		Init:   func(*fuzztape.T) int { return 0 },
		Ops: []fuzztape.Op[int]{
			{Name: "rare", Apply: func(ft *fuzztape.T, _ int) {
				_ = ft.Byte()
				// Fails only 1 in 10 executions (10%).
				if calls.Add(1)%10 == 1 {
					ft.Fatalf("rare flake")
				}
			}},
		},
	}
	input := []byte{0, 1, 0, 2}
	res := flaky.Shrink(m, input, flaky.ShrinkOptions{Trials: 5, MinHits: 3})
	if res.Evaluated != 0 {
		t.Fatalf("expected 0 shrink candidates evaluated when original rate (%s) < 3/5, got %d", res.OriginalRate, res.Evaluated)
	}
}
