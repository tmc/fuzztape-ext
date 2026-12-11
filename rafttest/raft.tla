---- MODULE RaftTrace ----
EXTENDS Naturals, FiniteSets

CONSTANT Server

VARIABLES currentTerm, state, votedFor, commitIndex, logLen

Init ==
    /\ currentTerm = [s \in Server |-> 0]
    /\ state       = [s \in Server |-> "Follower"]
    /\ votedFor    = [s \in Server |-> 0]
    /\ commitIndex = [s \in Server |-> 0]
    /\ logLen      = [s \in Server |-> 0]

\* Every observable step of a Raft cluster must preserve:
\*  - non-decreasing terms on every server;
\*  - at most one vote per server per term (cannot change vote in same term);
\*  - non-decreasing commitIndex on every server;
\*  - commitIndex never exceeds logLen.
Step ==
    /\ \A s \in Server : currentTerm'[s] >= currentTerm[s]
    /\ \A s \in Server :
         (currentTerm'[s] = currentTerm[s] /\ votedFor[s] # 0)
         => votedFor'[s] = votedFor[s]
    /\ \A s \in Server : commitIndex'[s] >= commitIndex[s]
    /\ \A s \in Server : commitIndex'[s] <= logLen'[s]
    /\ \A s \in Server : state'[s] \in {"Follower", "Candidate", "Leader"}

\* Safety invariant: at most one leader per term.
ElectionSafety ==
    \A s1 \in Server : \A s2 \in Server :
        (state[s1] = "Leader" /\ state[s2] = "Leader" /\ currentTerm[s1] = currentTerm[s2])
        => s1 = s2

\* Safety invariant: committed index never exceeds a node's log length.
CommitBound ==
    \A s \in Server : commitIndex[s] <= logLen[s]
====
