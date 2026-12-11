package rafttest_test

import (
	"fmt"
	"os"
	"os/exec"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/tmc/fuzztape"
	"github.com/tmc/fuzztape/tlaplus"
	"github.com/tmc/fuzztape-exp/rafttest"
)

type raftState struct {
	cluster *rafttest.Cluster
	trace   *tlaplus.Trace
	plant   bool
	stepped int
}

func newRaftMachine(spec *tlaplus.Spec, plantDoubleVote bool) fuzztape.Machine[*raftState] {
	return fuzztape.Machine[*raftState]{
		Init: func(ft *fuzztape.T) *raftState {
			c, err := rafttest.NewCluster(3)
			if err != nil {
				ft.Fatalf("NewCluster: %v", err)
			}
			// Start trace at RaftTrace.Init; Bootstrap writes initial conf entries
			// (logLen=3, commitIndex=3, term=0), so step once to align the trace
			// with the bootstrapped cluster state.
			initState := tlaplus.State{
				"currentTerm": map[int]int{1: 0, 2: 0, 3: 0},
				"state":       map[int]string{1: "Follower", 2: "Follower", 3: "Follower"},
				"votedFor":    map[int]int{1: 0, 2: 0, 3: 0},
				"commitIndex": map[int]int{1: 0, 2: 0, 3: 0},
				"logLen":      map[int]int{1: 0, 2: 0, 3: 0},
			}
			tr, err := spec.Start("Init", initState)
			if err != nil {
				ft.Fatalf("spec.Start: %v", err)
			}
			if err := tr.Step(c.Snapshot(), "Step"); err != nil {
				ft.Fatalf("bootstrap Step: %v", err)
			}
			return &raftState{cluster: c, trace: tr, plant: plantDoubleVote}
		},
		Ops: []fuzztape.Op[*raftState]{
			{
				Name: "campaign",
				Apply: func(ft *fuzztape.T, s *raftState) {
					id := uint64(1 + ft.IntN(3))
					ft.RecordArgs(fmt.Sprintf("node=%d", id))
					if err := s.cluster.Campaign(id); err != nil {
						ft.Fatalf("Campaign(%d): %v", id, err)
					}
				},
			},
			{
				Name: "tick",
				Apply: func(ft *fuzztape.T, s *raftState) {
					id := uint64(1 + ft.IntN(3))
					ft.RecordArgs(fmt.Sprintf("node=%d", id))
					if err := s.cluster.Tick(id); err != nil {
						ft.Fatalf("Tick(%d): %v", id, err)
					}
				},
			},
			{
				Name: "deliver",
				When: func(s *raftState) bool { return s.cluster.PendingMessages() > 0 },
				Apply: func(ft *fuzztape.T, s *raftState) {
					idx := ft.IntN(s.cluster.PendingMessages())
					ft.RecordArgs(fmt.Sprintf("msg=%d", idx))
					if err := s.cluster.Deliver(idx); err != nil {
						ft.Fatalf("Deliver(%d): %v", idx, err)
					}
				},
			},
			{
				Name: "drop",
				When: func(s *raftState) bool { return s.cluster.PendingMessages() > 0 },
				Apply: func(ft *fuzztape.T, s *raftState) {
					idx := ft.IntN(s.cluster.PendingMessages())
					ft.RecordArgs(fmt.Sprintf("msg=%d", idx))
					if err := s.cluster.Drop(idx); err != nil {
						ft.Fatalf("Drop(%d): %v", idx, err)
					}
				},
			},
			{
				Name: "propose",
				Apply: func(ft *fuzztape.T, s *raftState) {
					id := uint64(1 + ft.IntN(3))
					val := fmt.Sprintf("v%d", ft.IntN(4))
					ft.RecordArgs(fmt.Sprintf("node=%d val=%s", id, val))
					if err := s.cluster.Propose(id, []byte(val)); err != nil {
						ft.Fatalf("Propose(%d): %v", id, err)
					}
				},
			},
		},
		Check: func(ft *fuzztape.T, s *raftState) {
			s.stepped++
			snap := s.cluster.Snapshot()
			// Planted bug: once any node has voted in a non-zero term, corrupt
			// its vote to a different candidate in the same term (violates
			// Raft's single-vote-per-term rule in RaftTrace.Step).
			if s.plant {
				votes := snap["votedFor"].(map[int]int)
				terms := snap["currentTerm"].(map[int]int)
				for id, v := range votes {
					if terms[id] > 0 && v != 0 && s.stepped >= 3 {
						votes[id] = (v % 3) + 1
						break
					}
				}
			}
			if err := s.trace.Step(snap, "Step"); err != nil {
				ft.Fatalf("TLA+ trace rejected at step %d: %v", s.stepped, err)
			}
			if err := s.trace.Assert("ElectionSafety"); err != nil {
				ft.Fatalf("TLA+ ElectionSafety violated: %v", err)
			}
			if err := s.trace.Assert("CommitBound"); err != nil {
				ft.Fatalf("TLA+ CommitBound violated: %v", err)
			}
		},
		MaxOps: 24,
	}
}

// TestEtcdRaftTLAPlusValidation drives a real 3-node etcd raft RawNode cluster
// for 60 fuzztape cases and validates every transition and safety invariant
// against the embedded RaftTrace TLA+ specification.
func TestEtcdRaftTLAPlusValidation(t *testing.T) {
	spec, err := rafttest.Spec(3)
	if err != nil {
		t.Fatal(err)
	}
	const cases = 60
	start := time.Now()
	newRaftMachine(spec, false).Run(t, cases)
	elapsed := time.Since(start)
	t.Logf("etcd raft TLA+ validation: %d cases in %v (%.2fms/case)", cases, elapsed, float64(elapsed.Milliseconds())/float64(cases))
}

var replayTokenRe = regexp.MustCompile(`-fuzztape\.replay=(ft1_[A-Za-z0-9_-]+)`)

// TestPlantedRaftBugRejectedBySpec proves that a planted double-vote bug in
// the same term is rejected by RaftTrace.tla, shrunk by fuzztape, and replayed
// deterministically from the replay token.
func TestPlantedRaftBugRejectedBySpec(t *testing.T) {
	if os.Getenv("RAFTTEST_BUG_CHILD") == "1" {
		t.Chdir(t.TempDir())
		spec, err := rafttest.Spec(3)
		if err != nil {
			t.Fatal(err)
		}
		newRaftMachine(spec, true).Run(t, 60)
		return
	}

	cmd := exec.Command(os.Args[0], "-test.v", "-test.run=^TestPlantedRaftBugRejectedBySpec$", "-fuzztape.seed=1")
	cmd.Env = append(os.Environ(), "RAFTTEST_BUG_CHILD=1")
	out, err := cmd.CombinedOutput()
	if err == nil {
		t.Fatalf("expected planted double-vote bug to be rejected by TLA+ spec, but passed:\n%s", out)
	}
	s := string(out)
	if !strings.Contains(s, "TLA+ trace rejected") {
		t.Fatalf("expected TLA+ trace rejection, got:\n%s", s)
	}
	m := replayTokenRe.FindStringSubmatch(s)
	if len(m) < 2 {
		t.Fatalf("missing replay token:\n%s", s)
	}
	token := m[1]
	t.Logf("planted raft bug rejected by TLA+ spec; replay token=%s", token)

	for i := range 2 {
		rcmd := exec.Command(os.Args[0], "-test.v", "-test.run=^TestPlantedRaftBugRejectedBySpec$", "-fuzztape.replay="+token)
		rcmd.Env = append(os.Environ(), "RAFTTEST_BUG_CHILD=1")
		rout, rerr := rcmd.CombinedOutput()
		if rerr == nil || !strings.Contains(string(rout), "TLA+ trace rejected") {
			t.Fatalf("replay %d failed to reproduce TLA+ rejection (err=%v):\n%s", i, rerr, rout)
		}
	}
}
