package rafttest

import (
	_ "embed"
	"fmt"
	"math"

	"go.etcd.io/raft/v3"
	"go.etcd.io/raft/v3/raftpb"

	"github.com/tmc/fuzztape/tlaplus"
)

//go:embed raft.tla
var raftTLASource []byte

// LogEntry is one entry in a server's Raft log exposed to the TLA+ spec.
type LogEntry struct {
	Term int
	Data string
}

// ReadyHandler persists a node's Ready batch to st and queues outgoing
// messages via send. The default handler persists Snapshot, Entries, and
// HardState to st before calling send(rd.Messages).
type ReadyHandler func(nodeID uint64, st *raft.MemoryStorage, rd raft.Ready, send func([]*raftpb.Message))

// ClusterOptions configures [NewClusterWithOptions].
type ClusterOptions struct {
	// OnReady overrides how each node persists Ready batches and sends messages.
	// Nil uses the standard durable order (persist HardState & Entries, then send).
	OnReady ReadyHandler
}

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
// explicit in-flight message queue and crash/restart support.
type Cluster struct {
	nodes    map[uint64]*node
	ids      []uint64
	inFlight []*raftpb.Message
	onReady  ReadyHandler
}

// NewCluster creates an in-process cluster of n etcd raft RawNode instances
// (IDs 1..n) with durable Ready persistence.
func NewCluster(n int) (*Cluster, error) {
	return NewClusterWithOptions(n, ClusterOptions{})
}

// NewClusterWithOptions creates a cluster configured by opts.
func NewClusterWithOptions(n int, opts ClusterOptions) (*Cluster, error) {
	if n <= 0 {
		return nil, fmt.Errorf("rafttest: cluster size must be > 0, got %d", n)
	}
	onReady := opts.OnReady
	if onReady == nil {
		onReady = DefaultReadyHandler
	}
	peers := make([]raft.Peer, n)
	ids := make([]uint64, n)
	for i := range n {
		id := uint64(i + 1)
		peers[i] = raft.Peer{ID: id}
		ids[i] = id
	}

	c := &Cluster{
		nodes:   make(map[uint64]*node, n),
		ids:     ids,
		onReady: onReady,
	}
	for _, id := range ids {
		st := raft.NewMemoryStorage()
		rn, err := newRawNode(id, st)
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

func newRawNode(id uint64, st *raft.MemoryStorage) (*raft.RawNode, error) {
	return raft.NewRawNode(&raft.Config{
		ID:              id,
		ElectionTick:    5,
		HeartbeatTick:   1,
		Storage:         st,
		MaxSizePerMsg:   1 << 20,
		MaxInflightMsgs: 256,
		Logger:          discardLogger{},
	})
}

// DefaultReadyHandler persists Snapshot, Entries, and HardState to st before
// sending outgoing messages (the required Raft durability order).
func DefaultReadyHandler(_ uint64, st *raft.MemoryStorage, rd raft.Ready, send func([]*raftpb.Message)) {
	if !raft.IsEmptySnap(rd.Snapshot) {
		_ = st.ApplySnapshot(rd.Snapshot)
	}
	if len(rd.Entries) > 0 {
		_ = st.Append(rd.Entries)
	}
	if !raft.IsEmptyHardState(rd.HardState) {
		_ = st.SetHardState(rd.HardState)
	}
	if len(rd.Messages) > 0 {
		send(rd.Messages)
	}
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

// Restart crashes nodeID (discarding all volatile RawNode state) and restarts
// a fresh RawNode from its persisted MemoryStorage (HardState + entries only).
func (c *Cluster) Restart(nodeID uint64) error {
	nd, ok := c.nodes[nodeID]
	if !ok {
		return fmt.Errorf("rafttest: unknown node %d", nodeID)
	}
	rn, err := newRawNode(nodeID, nd.storage)
	if err != nil {
		return fmt.Errorf("rafttest: restart node %d: %w", nodeID, err)
	}
	nd.rn = rn
	c.drainReady(nd)
	return nil
}

// Snapshot returns the observable TLA+ state across all nodes in c, including
// each node's full persisted log of [LogEntry] values.
func (c *Cluster) Snapshot() tlaplus.State {
	terms := make(map[int]int, len(c.ids))
	states := make(map[int]string, len(c.ids))
	votes := make(map[int]int, len(c.ids))
	commits := make(map[int]int, len(c.ids))
	logs := make(map[int][]LogEntry, len(c.ids))

	for _, id := range c.ids {
		nd := c.nodes[id]
		st := nd.rn.Status()
		hs, _, _ := nd.storage.InitialState()
		firstIdx, _ := nd.storage.FirstIndex()
		lastIdx, _ := nd.storage.LastIndex()

		var entries []LogEntry
		if lastIdx >= firstIdx {
			raw, err := nd.storage.Entries(firstIdx, lastIdx+1, math.MaxUint64)
			if err == nil {
				entries = make([]LogEntry, len(raw))
				for i, e := range raw {
					entries[i] = LogEntry{
						Term: int(e.GetTerm()),
						Data: fmt.Sprintf("%d:%s", e.GetType(), string(e.GetData())),
					}
				}
			}
		}

		k := int(id)
		terms[k] = int(hs.GetTerm())
		votes[k] = int(hs.GetVote())
		commits[k] = int(hs.GetCommit())
		logs[k] = entries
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
		"log":         logs,
	}
}

func (c *Cluster) drainReady(nd *node) {
	if !nd.rn.HasReady() {
		return
	}
	rd := nd.rn.Ready()
	c.onReady(nd.id, nd.storage, rd, func(msgs []*raftpb.Message) {
		c.inFlight = append(c.inFlight, msgs...)
	})
	nd.rn.Advance(rd)
}

type discardLogger struct{}

func (discardLogger) Debug(...any)            {}
func (discardLogger) Debugf(string, ...any)   {}
func (discardLogger) Error(...any)            {}
func (discardLogger) Errorf(string, ...any)   {}
func (discardLogger) Info(...any)             {}
func (discardLogger) Infof(string, ...any)    {}
func (discardLogger) Warning(...any)          {}
func (discardLogger) Warningf(string, ...any) {}
func (discardLogger) Fatal(...any)            {}
func (discardLogger) Fatalf(string, ...any)   {}
func (discardLogger) Panic(...any)            {}
func (discardLogger) Panicf(string, ...any)   {}
