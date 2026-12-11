package flaky

import (
	"encoding/base64"
	"encoding/binary"
	"fmt"
	"hash/crc32"
	"strings"

	"github.com/tmc/fuzztape"
)

const (
	tokenPrefix  = "ft1_"
	tokenVersion = 1
)

var tokenCRC = crc32.MakeTable(crc32.Castagnoli)

// Rate is the observed reproduction rate of a failing input over Trials runs.
type Rate struct {
	Hits    int
	Trials  int
	Failure *fuzztape.Failure // first observed failure, if any
}

// Fraction returns Hits / Trials in [0, 1], or 0 when Trials <= 0.
func (r Rate) Fraction() float64 {
	if r.Trials <= 0 {
		return 0
	}
	return float64(r.Hits) / float64(r.Trials)
}

// String formats r as "N/M (P%)".
func (r Rate) String() string {
	return fmt.Sprintf("%d/%d (%.0f%%)", r.Hits, r.Trials, 100*r.Fraction())
}

// DecodeToken decodes and validates a fuzztape ft1_ replay token, returning
// its seed and raw tape bytes.
func DecodeToken(token string) (seed uint64, data []byte, err error) {
	rest, ok := strings.CutPrefix(token, tokenPrefix)
	if !ok {
		return 0, nil, fmt.Errorf("flaky: token missing %q prefix", tokenPrefix)
	}
	raw, err := base64.RawURLEncoding.DecodeString(rest)
	if err != nil {
		return 0, nil, fmt.Errorf("flaky: invalid base64 token: %w", err)
	}
	const minLen = 1 + 1 + 8 + 1 + 4
	if len(raw) < minLen {
		return 0, nil, fmt.Errorf("flaky: truncated token (%d bytes)", len(raw))
	}
	payload := raw[:len(raw)-4]
	wantCRC := binary.BigEndian.Uint32(raw[len(raw)-4:])
	if gotCRC := crc32.Checksum(payload, tokenCRC); gotCRC != wantCRC {
		return 0, nil, fmt.Errorf("flaky: token checksum mismatch (got %08x, want %08x)", gotCRC, wantCRC)
	}
	if payload[0] != tokenVersion {
		return 0, nil, fmt.Errorf("flaky: unsupported token version %d", payload[0])
	}
	if payload[1] != 0 {
		return 0, nil, fmt.Errorf("flaky: unsupported token flags 0x%x", payload[1])
	}
	seed = binary.BigEndian.Uint64(payload[2:10])
	dataLen, n := binary.Uvarint(payload[10:])
	if n <= 0 {
		return 0, nil, fmt.Errorf("flaky: invalid token length varint")
	}
	body := payload[10+n:]
	if uint64(len(body)) != dataLen {
		return 0, nil, fmt.Errorf("flaky: token length mismatch (header %d, body %d)", dataLen, len(body))
	}
	return seed, append([]byte(nil), body...), nil
}

// Replay runs data on m for trials executions and returns the reproduction
// [Rate]. Trials defaults to 5 when <= 0.
func Replay[S any](m fuzztape.Machine[S], data []byte, trials int) Rate {
	if trials <= 0 {
		trials = 5
	}
	r := Rate{Trials: trials}
	for range trials {
		res := m.Exec(data)
		if res.Failure != nil {
			r.Hits++
			if r.Failure == nil {
				r.Failure = res.Failure
			}
		}
	}
	return r
}

// ReplayToken decodes an ft1_ replay token and runs [Replay] for trials
// executions.
func ReplayToken[S any](m fuzztape.Machine[S], token string, trials int) (Rate, error) {
	_, data, err := DecodeToken(token)
	if err != nil {
		return Rate{}, err
	}
	return Replay(m, data, trials), nil
}

// ShrinkOptions configures [Shrink].
type ShrinkOptions struct {
	// Trials is the number of repeated executions per candidate (default 5).
	Trials int
	// MinHits is the minimum number of failures in Trials required to accept
	// a smaller candidate. Defaults to (Trials+1)/2 (3 of 5, i.e. >= 60%).
	MinHits int
	// MaxCandidates caps the number of candidate inputs evaluated (default 200).
	MaxCandidates int
}

// ShrinkResult is returned by [Shrink].
type ShrinkResult struct {
	Original     []byte
	Shrunk       []byte
	OriginalRate Rate
	ShrunkRate   Rate
	Evaluated    int
}

// Shrink reduces a flaky failing input using repeated trials. A smaller
// candidate is accepted only when it reproduces a failure in the same phase
// at least opts.MinHits times out of opts.Trials (default 3/5), using early
// stopping once the outcome is decided.
func Shrink[S any](m fuzztape.Machine[S], data []byte, opts ShrinkOptions) ShrinkResult {
	trials := opts.Trials
	if trials <= 0 {
		trials = 5
	}
	minHits := opts.MinHits
	if minHits <= 0 {
		minHits = (trials + 1) / 2
	}
	if minHits > trials {
		minHits = trials
	}
	maxCand := opts.MaxCandidates
	if maxCand <= 0 {
		maxCand = 200
	}

	orig := append([]byte(nil), data...)
	origRate := Replay(m, orig, trials)
	res := ShrinkResult{
		Original:     orig,
		Shrunk:       append([]byte(nil), orig...),
		OriginalRate: origRate,
		ShrunkRate:   origRate,
	}
	if origRate.Hits < minHits || origRate.Failure == nil {
		return res
	}
	wantPhase := origRate.Failure.Phase

	accepts := func(cand []byte) bool {
		if res.Evaluated >= maxCand {
			return false
		}
		res.Evaluated++
		hits := 0
		for i := range trials {
			r := m.Exec(cand)
			if r.Failure != nil && r.Failure.Phase == wantPhase {
				hits++
				if hits >= minHits {
					return true
				}
			}
			remaining := trials - i - 1
			if hits+remaining < minHits {
				return false
			}
		}
		return hits >= minHits
	}

	cur := res.Shrunk
	// Pass 1: binary-search prefix truncation.
	if len(cur) > 1 {
		lo, hi := 0, len(cur)
		for lo < hi && res.Evaluated < maxCand {
			mid := (lo + hi) / 2
			if accepts(cur[:mid]) {
				hi = mid
			} else {
				lo = mid + 1
			}
		}
		if hi < len(cur) {
			cur = append([]byte(nil), cur[:hi]...)
		}
	}

	// Pass 2: chunk deletion (delta debugging), halving chunk size down to 1.
	for chunk := max(len(cur)/2, 1); chunk >= 1 && len(cur) > 0 && res.Evaluated < maxCand; chunk /= 2 {
		i := 0
		for i < len(cur) && res.Evaluated < maxCand {
			end := min(i+chunk, len(cur))
			cand := make([]byte, 0, len(cur)-(end-i))
			cand = append(cand, cur[:i]...)
			cand = append(cand, cur[end:]...)
			if accepts(cand) {
				cur = cand
				continue
			}
			i += chunk
		}
		if chunk == 1 {
			break
		}
	}

	// Pass 3: byte-value zeroing/reduction toward 0.
	for i := range cur {
		if cur[i] == 0 || res.Evaluated >= maxCand {
			continue
		}
		cand := append([]byte(nil), cur...)
		cand[i] = 0
		if accepts(cand) {
			cur = cand
		}
	}

	res.Shrunk = cur
	res.ShrunkRate = Replay(m, cur, trials)
	return res
}
