// Package rafttest drives an in-process cluster of etcd raft RawNode instances
// under fuzztape and validates recorded execution traces against a Raft TLA+
// specification using github.com/tmc/fuzztape/tlaplus.
//
// Each op (campaign, tick, deliver, drop, propose, restart) steps the real
// etcd raft state machine and checks that the resulting cluster state (terms,
// roles, votes, commit indices, and full per-node logs of (Term, Data) entries)
// satisfies the Raft TLA+ transition relation and safety invariants:
//   - ElectionSafety: at most one leader per term;
//   - LogMatching: matching (index, term) implies identical log prefix;
//   - StateMachineSafety: no two nodes commit different entries at the same index;
//   - LeaderCompleteness: any leader holds every entry committed in earlier terms;
//   - CommittedStability: committed entries never change or disappear on a node.
//
// # Election timeouts and determinism
//
// go.etcd.io/raft/v3 draws randomizedElectionTimeout from an unexported
// package-level globalRand (raft.go:104,2054) with no Config hook to seed it.
// For deterministic cross-process replay tokens, [Cluster.Campaign] triggers
// elections directly instead of waiting for randomized election timeouts. This
// keeps heartbeats and message/crash interleavings deterministic, at the cost
// of not exercising etcd raft's internal electionElapsed >= randomizedElectionTimeout
// tie-breaking or PreVote timer transitions.
package rafttest
