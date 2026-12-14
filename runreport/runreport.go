// Package runreport reads the report file that fuzztape's Machine.Run
// writes when -fuzztape.report or FUZZTAPE_REPORT is set: one JSON
// record per line for each failure, each replay token run, and each
// health check.
//
// [Read] returns the records with their kinds and fields typed.
// [Record.Counts] parses a health record's summary into case and op
// counts, so tools need not match the test log's text themselves.
//
// The report format is version 1. Read rejects records of any other
// version.
package runreport

import (
	"bufio"
	"encoding/json"
	"fmt"
	"io"
)

// Version is the report version Read accepts.
const Version = 1

// Record kinds.
const (
	KindFailure  = "failure"  // a failing input, after shrinking
	KindPass     = "pass"     // a replay token that ran without failing
	KindRejected = "rejected" // a replay token that gave no verdict
	KindHealth   = "health"   // the census of a run's random cases
)

// A Record is one line of a report. Which fields are set depends on
// Kind.
type Record struct {
	V       int    `json:"v"`
	Kind    string `json:"kind"`
	Package string `json:"package,omitempty"`
	Test    string `json:"test"`

	// Source is where the input came from: "search", "seed" or
	// "replay". Set for failure, pass and rejected records.
	Source string `json:"source,omitempty"`

	// Failure records.
	Phase      string `json:"phase,omitempty"`
	Op         int    `json:"op,omitempty"`
	Message    string `json:"message,omitempty"`
	Format     string `json:"format,omitempty"`
	Site       string `json:"site,omitempty"`
	Panic      string `json:"panic,omitempty"`
	Ops        []Op   `json:"ops,omitempty"`
	ShrunkFrom int    `json:"shrunk_from,omitempty"`
	Replay     string `json:"replay,omitempty"`
	Corpus     string `json:"corpus,omitempty"`

	// Token is the replay token: set for failure, pass and rejected
	// records.
	Token string `json:"token,omitempty"`

	// Reason says why a rejected record gave no verdict.
	Reason string `json:"reason,omitempty"`

	// Health records.
	Summary  string   `json:"summary,omitempty"`
	Notes    []string `json:"notes,omitempty"`
	Failures []string `json:"failures,omitempty"`
	Failed   bool     `json:"failed,omitempty"`
}

// An Op is one op of a failure record.
type Op struct {
	Name    string `json:"name"`
	Args    string `json:"args,omitempty"`
	Outcome string `json:"outcome"`
	Reason  string `json:"reason,omitempty"`
	State   string `json:"state,omitempty"`
}

// Counts is the census in a health record.
type Counts struct {
	Cases       int // random cases counted
	Valid       int // cases that applied at least one op
	Rejected    int // cases that applied none
	NoOpEnabled int // rejected cases in which no op's When held
	Overrun     int // cases whose input ran out before an op decoded
	OpsSelected int // op selections over all cases
	OpsRejected int // selections that called T.Rejectf
}

// Read reads a report. It returns an error for a malformed line or a
// record whose version is not [Version].
func Read(r io.Reader) ([]Record, error) {
	var recs []Record
	sc := bufio.NewScanner(r)
	sc.Buffer(nil, 64<<20)
	for n := 1; sc.Scan(); n++ {
		line := sc.Bytes()
		if len(line) == 0 {
			continue
		}
		var rec Record
		if err := json.Unmarshal(line, &rec); err != nil {
			return nil, fmt.Errorf("runreport: line %d: %w", n, err)
		}
		if rec.V != Version {
			return nil, fmt.Errorf("runreport: line %d: version %d, want %d", n, rec.V, Version)
		}
		recs = append(recs, rec)
	}
	if err := sc.Err(); err != nil {
		return nil, fmt.Errorf("runreport: %w", err)
	}
	return recs, nil
}

// summaryFormat is the format of a v1 health summary.
const summaryFormat = "%d cases: %d valid, %d rejected (%d with no op enabled), %d overrun; ops: %d selected, %d rejected"

// Counts parses the census from a health record's summary. It returns
// an error for a record of another kind or a summary it cannot parse.
func (r Record) Counts() (Counts, error) {
	if r.Kind != KindHealth {
		return Counts{}, fmt.Errorf("runreport: %s record has no counts", r.Kind)
	}
	var c Counts
	n, err := fmt.Sscanf(r.Summary, summaryFormat,
		&c.Cases, &c.Valid, &c.Rejected, &c.NoOpEnabled, &c.Overrun, &c.OpsSelected, &c.OpsRejected)
	if err != nil || n != 7 {
		return Counts{}, fmt.Errorf("runreport: parse health summary %q: %v", r.Summary, err)
	}
	return c, nil
}
