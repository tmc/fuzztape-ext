package rafttest

import (
	_ "embed"
	"fmt"

	"go.etcd.io/raft/v3"
	"go.etcd.io/raft/v3/raftpb"

	"github.com/tmc/fuzztape/tlaplus"
)

//go:embed raft.tla
var raftTLASource []byte

// Spec parses and binds the embedded RaftTrace TLA+ specification for a
// cluster of n servers (IDs 1..n).
func Spec(n int) (*tlaplus.Spec, error) {
	spec, err := tlaplus.Parse("raft.tla", raftTLASource)
	if err != nil {
		return nil, fmt.Errorf("rafttest: parse raft.tla: %w", err)
	}
	servers := make(map[int]struct{}, n)
	for i := 1; i <= n; i++ {
		servers[i] = struct{}{}
	}
	return spec.With(map[string]any{"Server": servers})
}

type node struct {
	id      uint64
	rn      *raft.RawNode
	storage *raft.MemoryStorage
}

// Cluster is an in-process cluster of etcd raft RawNode instances with an
// explicit in-flight message queue for deterministic schedule-driven testing.
type Cluster struct {
	nodes    map[uint64]*node
	ids      []uint64
	inFlight []*raftpb.Message
}

// NewCluster creates an in-process cluster of n etcd raft RawNode instances
// (IDs 1..n), each backed by raft.MemoryStorage.
func NewCluster(n int) (*Cluster, error) {
	if n <= 0 {
		return nil, fmt.Errorf("rafttest: cluster size must be > 0, got %d", n)
	}
	peers := make([]raft.Peer, n)
	ids := make([]uint64, n)
	for i := range n {
		id := uint64(i + 1)
		peers[i] = raft.Peer{ID: id}
		ids[i] = id
	}

	c := &Cluster{
		nodes: make(map[uint64]*node, n),
		ids:   ids,
	}
	for _, id := range ids {
		st := raft.NewMemoryStorage()
		rn, err := raft.NewRawNode(&raft.Config{
			ID:              id,
			ElectionTick:    5,
			HeartbeatTick:   1,
			Storage:         st,
			MaxSizePerMsg:   1 << 20,
			MaxInflightMsgs: 256,
			Logger:          discardLogger{},
		})
		if err != nil {
			return nil, fmt.Errorf("rafttest: node %d: %w", id, err)
		}
		if err := rn.Bootstrap(peers); err != nil {
			return nil, fmt.Errorf("rafttest: bootstrap node %d: %w", id, err)
		}
		nd := &node{id: id, rn: rn, storage: st}
		c.nodes[id] = nd
		c.drainReady(nd)
	}
	return c, nil
}

// PendingMessages returns the number of undelivered raft messages in flight.
func (c *Cluster) PendingMessages() int { return len(c.inFlight) }

// Tick advances the logical clock on nodeID by one tick and collects any
// outgoing messages.
func (c *Cluster) Tick(nodeID uint64) error {
	nd, ok := c.nodes[nodeID]
	if !ok {
		return fmt.Errorf("rafttest: unknown node %d", nodeID)
	}
	nd.rn.Tick()
	c.drainReady(nd)
	return nil
}

// Deliver removes in-flight message idx, delivers it to its destination node,
// and collects any resulting outgoing messages.
func (c *Cluster) Deliver(idx int) error {
	if idx < 0 || idx >= len(c.inFlight) {
		return fmt.Errorf("rafttest: message index %d out of range [0,%d)", idx, len(c.inFlight))
	}
	msg := c.inFlight[idx]
	c.inFlight = append(c.inFlight[:idx], c.inFlight[idx+1:]...)
	nd, ok := c.nodes[msg.GetTo()]
	if !ok {
		return nil
	}
	_ = nd.rn.Step(msg)
	c.drainReady(nd)
	return nil
}

// Drop discards in-flight message idx to simulate packet loss.
func (c *Cluster) Drop(idx int) error {
	if idx < 0 || idx >= len(c.inFlight) {
		return fmt.Errorf("rafttest: message index %d out of range [0,%d)", idx, len(c.inFlight))
	}
	c.inFlight = append(c.inFlight[:idx], c.inFlight[idx+1:]...)
	return nil
}

// Propose submits data to nodeID (ignored if nodeID is not currently leader).
func (c *Cluster) Propose(nodeID uint64, data []byte) error {
	nd, ok := c.nodes[nodeID]
	if !ok {
		return fmt.Errorf("rafttest: unknown node %d", nodeID)
	}
	_ = nd.rn.Propose(data)
	c.drainReady(nd)
	return nil
}

// Campaign transitions nodeID to Candidate and queues its RequestVote messages
// deterministically, without waiting for etcd raft's randomized election timer.
func (c *Cluster) Campaign(nodeID uint64) error {
	nd, ok := c.nodes[nodeID]
	if !ok {
		return fmt.Errorf("rafttest: unknown node %d", nodeID)
	}
	_ = nd.rn.Campaign()
	c.drainReady(nd)
	return nil
}

// Snapshot returns the observable TLA+ state across all nodes in c.
func (c *Cluster) Snapshot() tlaplus.State {
	terms := make(map[int]int, len(c.ids))
	states := make(map[int]string, len(c.ids))
	votes := make(map[int]int, len(c.ids))
	commits := make(map[int]int, len(c.ids))
	logLens := make(map[int]int, len(c.ids))

	for _, id := range c.ids {
		nd := c.nodes[id]
		st := nd.rn.Status()
		hs, _, _ := nd.storage.InitialState()
		lastIdx, _ := nd.storage.LastIndex()

		k := int(id)
		terms[k] = int(hs.GetTerm())
		votes[k] = int(hs.GetVote())
		commits[k] = int(hs.GetCommit())
		logLens[k] = int(lastIdx)
		switch st.RaftState {
		case raft.StateLeader:
			states[k] = "Leader"
		case raft.StateCandidate, raft.StatePreCandidate:
			states[k] = "Candidate"
		default:
			states[k] = "Follower"
		}
	}
	return tlaplus.State{
		"currentTerm": terms,
		"state":       states,
		"votedFor":    votes,
		"commitIndex": commits,
		"logLen":      logLens,
	}
}

func (c *Cluster) drainReady(nd *node) {
	if !nd.rn.HasReady() {
		return
	}
	rd := nd.rn.Ready()
	if !raft.IsEmptySnap(rd.Snapshot) {
		_ = nd.storage.ApplySnapshot(rd.Snapshot)
	}
	if len(rd.Entries) > 0 {
		_ = nd.storage.Append(rd.Entries)
	}
	if !raft.IsEmptyHardState(rd.HardState) {
		_ = nd.storage.SetHardState(rd.HardState)
	}
	if len(rd.Messages) > 0 {
		c.inFlight = append(c.inFlight, rd.Messages...)
	}
	nd.rn.Advance(rd)
}

type discardLogger struct{}

func (discardLogger) Debug(...any)          {}
func (discardLogger) Debugf(string, ...any) {}
func (discardLogger) Error(...any)          {}
func (discardLogger) Errorf(string, ...any) {}
func (discardLogger) Info(...any)           {}
func (discardLogger) Infof(string, ...any)  {}
func (discardLogger) Warning(...any)        {}
func (discardLogger) Warningf(string, ...any) {}
func (discardLogger) Fatal(...any)          {}
func (discardLogger) Fatalf(string, ...any) {}
func (discardLogger) Panic(...any)          {}
func (discardLogger) Panicf(string, ...any) {}
