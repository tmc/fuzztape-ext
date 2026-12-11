// Package rafttest drives an in-process cluster of etcd raft RawNode instances
// under fuzztape and validates recorded execution traces against a Raft TLA+
// specification using github.com/tmc/fuzztape/tlaplus.
//
// Each op (tick, deliver message, drop message, propose) steps the real etcd
// raft state machine and checks that the resulting cluster state satisfies the
// Raft TLA+ transition relation and safety invariants (ElectionSafety,
// SingleVotePerTerm, TermMonotonicity, CommitBound).
package rafttest
