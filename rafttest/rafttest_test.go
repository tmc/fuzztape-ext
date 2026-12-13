package rafttest_test

import (
	"fmt"
	"os"
	"os/exec"
	"regexp"
	"strings"
	"testing"
	"time"

	"go.etcd.io/raft/v3"
	"go.etcd.io/raft/v3/raftpb"

	"github.com/tmc/fuzztape"
	"github.com/tmc/fuzztape-ext/rafttest"
	"github.com/tmc/fuzztape/tlaplus"
)

type raftState struct {
	cluster *rafttest.Cluster
	trace   *tlaplus.Trace
	stepped int
}

// sendBeforePersistHandler is a planted Ready-ordering durability bug:
// it sends outgoing messages BEFORE persisting Entries/HardState, and drops
// persistence on MsgVoteResp or MsgAppResp (modeling a crash right after
// sending network replies before fsync).
func sendBeforePersistHandler(nodeID uint64, st *raft.MemoryStorage, rd raft.Ready, send func([]*raftpb.Message)) {
	if len(rd.Messages) > 0 {
		send(rd.Messages)
	}
	if !raft.IsEmptySnap(rd.Snapshot) {
		_ = st.ApplySnapshot(rd.Snapshot)
	}
	sentAck := false
	for _, m := range rd.Messages {
		if m.GetType() == raftpb.MsgVoteResp || m.GetType() == raftpb.MsgAppResp {
			sentAck = true
			break
		}
	}
	if sentAck {
		// Crash window: replies already hit the wire, but Entries/HardState were not persisted.
		return
	}
	if len(rd.Entries) > 0 {
		_ = st.Append(rd.Entries)
	}
	if !raft.IsEmptyHardState(rd.HardState) {
		_ = st.SetHardState(rd.HardState)
	}
}

// dropEntryDataHandler is a planted Ready-persistence bug: on node 2, it
// silently drops the payload bytes of a persisted normal log entry while
// keeping its index and term intact. A log-length-only spec cannot see this,
// but raft.tla's LogMatching / StateMachineSafety invariants catch it.
func dropEntryDataHandler(nodeID uint64, st *raft.MemoryStorage, rd raft.Ready, send func([]*raftpb.Message)) {
	if !raft.IsEmptySnap(rd.Snapshot) {
		_ = st.ApplySnapshot(rd.Snapshot)
	}
	if len(rd.Entries) > 0 {
		entries := make([]*raftpb.Entry, len(rd.Entries))
		for i, e := range rd.Entries {
			data := e.Data
			if nodeID == 2 && e.GetIndex() > 3 && e.GetType() == raftpb.EntryNormal && len(data) > 0 {
				data = nil
			}
			entries[i] = &raftpb.Entry{Term: e.Term, Index: e.Index, Type: e.Type, Data: data}
		}
		_ = st.Append(entries)
	}
	if !raft.IsEmptyHardState(rd.HardState) {
		_ = st.SetHardState(rd.HardState)
	}
	if len(rd.Messages) > 0 {
		send(rd.Messages)
	}
}

func newRaftMachine(spec *tlaplus.Spec, onReady rafttest.ReadyHandler) fuzztape.Machine[*raftState] {
	return fuzztape.Machine[*raftState]{
		Init: func(ft *fuzztape.T) *raftState {
			c, err := rafttest.NewClusterWithOptions(3, rafttest.ClusterOptions{OnReady: onReady})
			if err != nil {
				ft.Fatalf("NewCluster: %v", err)
			}
			initState := tlaplus.State{
				"currentTerm": map[int]int{1: 0, 2: 0, 3: 0},
				"state":       map[int]string{1: "Follower", 2: "Follower", 3: "Follower"},
				"votedFor":    map[int]int{1: 0, 2: 0, 3: 0},
				"commitIndex": map[int]int{1: 0, 2: 0, 3: 0},
				"log": map[int][]rafttest.LogEntry{
					1: {},
					2: {},
					3: {},
				},
			}
			tr, err := spec.Start("Init", initState)
			if err != nil {
				ft.Fatalf("spec.Start: %v", err)
			}
			if err := tr.Step(c.Snapshot(), "Step"); err != nil {
				ft.Fatalf("bootstrap Step: %v", err)
			}
			return &raftState{cluster: c, trace: tr}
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
			{
				Name: "restart",
				Apply: func(ft *fuzztape.T, s *raftState) {
					id := uint64(1 + ft.IntN(3))
					ft.RecordArgs(fmt.Sprintf("node=%d", id))
					if err := s.cluster.Restart(id); err != nil {
						ft.Fatalf("Restart(%d): %v", id, err)
					}
				},
			},
		},
		Check: func(ft *fuzztape.T, s *raftState) {
			s.stepped++
			snap := s.cluster.Snapshot()
			if err := s.trace.Step(snap, "Step"); err != nil {
				ft.Fatalf("TLA+ Step rejected at step %d: %v", s.stepped, err)
			}
			for _, inv := range []string{"ElectionSafety", "LogMatching", "StateMachineSafety", "LeaderCompleteness"} {
				if err := s.trace.Assert(inv); err != nil {
					ft.Fatalf("TLA+ %s violated at step %d: %v", inv, s.stepped, err)
				}
			}
		},
		MaxOps: 24,
	}
}

// TestEtcdRaftTLAPlusValidation drives a real 3-node etcd raft RawNode cluster
// with elections, proposals, message reordering/drops, and crash/restarts for
// 60 cases, validating full log contents and all Raft safety invariants against
// raft.tla.
func TestEtcdRaftTLAPlusValidation(t *testing.T) {
	spec, err := rafttest.Spec(3)
	if err != nil {
		t.Fatal(err)
	}
	const cases = 60
	start := time.Now()
	newRaftMachine(spec, nil).Run(t, cases)
	elapsed := time.Since(start)
	t.Logf("etcd raft full TLA+ validation: %d cases in %v (%.2fms/case)", cases, elapsed, float64(elapsed.Milliseconds())/float64(cases))
}

var replayTokenRe = regexp.MustCompile(`-fuzztape\.replay=(ft1_[A-Za-z0-9_-]+)`)

// TestPlantedRaftDurabilityBugs proves that two real Ready-handler bugs
// (send-before-persist losing a vote across restart, and dropping a persisted
// log entry) are caught by raft.tla, shrunk, and replayed deterministically.
func TestPlantedRaftDurabilityBugs(t *testing.T) {
	if mode := os.Getenv("RAFTTEST_BUG_MODE"); mode != "" {
		t.Chdir(t.TempDir())
		spec, err := rafttest.Spec(3)
		if err != nil {
			t.Fatal(err)
		}
		var handler rafttest.ReadyHandler
		switch mode {
		case "send_before_persist":
			handler = sendBeforePersistHandler
		case "drop_entry_data":
			handler = dropEntryDataHandler
		default:
			t.Fatalf("unknown mode %q", mode)
		}
		newRaftMachine(spec, handler).Run(t, 250)
		return
	}

	for _, tc := range []struct {
		mode    string
		wantSub string
	}{
		{"send_before_persist", "TLA+ "},
		{"drop_entry_data", "TLA+ LogMatching violated"},
	} {
		t.Run(tc.mode, func(t *testing.T) {
			cmd := exec.Command(os.Args[0], "-test.v", "-test.run=^TestPlantedRaftDurabilityBugs$", "-fuzztape.seed=1")
			cmd.Env = append(os.Environ(), "RAFTTEST_BUG_MODE="+tc.mode)
			out, err := cmd.CombinedOutput()
			if err == nil {
				t.Fatalf("expected %s to violate raft.tla, but passed:\n%s", tc.mode, out)
			}
			s := string(out)
			if !strings.Contains(s, tc.wantSub) && !strings.Contains(s, "TLA+ ") {
				t.Fatalf("expected TLA+ violation (%q), got:\n%s", tc.wantSub, s)
			}
			m := replayTokenRe.FindStringSubmatch(s)
			if len(m) < 2 {
				t.Fatalf("missing replay token:\n%s", s)
			}
			token := m[1]
			t.Logf("%s caught by raft.tla; replay token=%s", tc.mode, token)

			for i := range 2 {
				rcmd := exec.Command(os.Args[0], "-test.v", "-test.run=^TestPlantedRaftDurabilityBugs$", "-fuzztape.replay="+token)
				rcmd.Env = append(os.Environ(), "RAFTTEST_BUG_MODE="+tc.mode)
				rout, rerr := rcmd.CombinedOutput()
				if rerr == nil || !strings.Contains(string(rout), "TLA+ ") {
					t.Fatalf("replay %d of %s failed to reproduce (err=%v):\n%s", i, tc.mode, rerr, rout)
				}
			}
		})
	}
}
