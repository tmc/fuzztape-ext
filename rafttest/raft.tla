---- MODULE RaftTrace ----
EXTENDS Naturals, Sequences, FiniteSets

CONSTANT Server

VARIABLES currentTerm, state, votedFor, commitIndex, log

Init ==
    /\ currentTerm = [s \in Server |-> 0]
    /\ state       = [s \in Server |-> "Follower"]
    /\ votedFor    = [s \in Server |-> 0]
    /\ commitIndex = [s \in Server |-> 0]
    /\ log         = [s \in Server |-> <<>>]

\* Transition relation checked on every observable cluster step:
\*  - non-decreasing terms on every server;
\*  - at most one vote per server per term (cannot change vote in same term);
\*  - non-decreasing commitIndex bounded by Len(log[s]);
\*  - committed entries never change or disappear on a node;
\*  - valid Raft roles.
Step ==
    /\ \A s \in Server : currentTerm'[s] >= currentTerm[s]
    /\ \A s \in Server :
         (currentTerm'[s] = currentTerm[s] /\ votedFor[s] # 0)
         => votedFor'[s] = votedFor[s]
    /\ \A s \in Server : commitIndex'[s] >= commitIndex[s]
    /\ \A s \in Server : commitIndex'[s] <= Len(log'[s])
    /\ \A s \in Server :
         \A i \in 1..commitIndex[s] :
             i <= Len(log'[s]) /\ log'[s][i] = log[s][i]
    /\ \A s \in Server : state'[s] \in {"Follower", "Candidate", "Leader"}

\* Safety invariant 1: at most one leader per term.
ElectionSafety ==
    \A s1 \in Server : \A s2 \in Server :
        (state[s1] = "Leader" /\ state[s2] = "Leader" /\ currentTerm[s1] = currentTerm[s2])
        => s1 = s2

\* Safety invariant 2: if two logs contain an entry with the same index and
\* term, then the logs are identical in all entries up through that index.
LogMatching ==
    \A s1 \in Server : \A s2 \in Server :
        \A i \in 1..Len(log[s1]) :
            (i <= Len(log[s2]) /\ log[s1][i].Term = log[s2][i].Term)
            => (\A j \in 1..i : log[s1][j] = log[s2][j])

\* Safety invariant 3: no two servers have different committed entries at the
\* same log index.
StateMachineSafety ==
    \A s1 \in Server : \A s2 \in Server :
        \A i \in 1..commitIndex[s1] :
            i <= commitIndex[s2] => log[s1][i] = log[s2][i]

\* Safety invariant 4: a leader in term T holds every entry committed in
\* earlier terms (< T).
LeaderCompleteness ==
    \A l \in Server : state[l] = "Leader" =>
        \A s \in Server : \A i \in 1..commitIndex[s] :
            log[s][i].Term < currentTerm[l] =>
                (i <= Len(log[l]) /\ log[l][i] = log[s][i])
====
