---- MODULE Interleaved ----
EXTENDS Naturals, FiniteSets
\* internal/indexer/burst.go: findBurstSequences. Two camera models at the same focal
\* length, one exposure each per second for 3 seconds. Either ID ordering
\* per pair. All times are within 2s, all consecutive matches within 1s.
VARIABLES firstA, cursor, used
vars == <<firstA,cursor,used>>
Init == /\ firstA \in SUBSET (1..3)
        /\ cursor = 1 /\ used = {}
Camera(i) == IF ((i % 2 = 1) = (((i+1) \div 2) \in firstA)) THEN "A" ELSE "B"
\* One iteration of the deterministic outer loop on the in-memory slice.
\* canExtendBurst reduces to camera equality on this input.
Matches == {j \in cursor..6 : j \notin used /\ Camera(j) = Camera(cursor)}
Record == /\ cursor <= 6 /\ cursor \notin used /\ Cardinality(Matches) >= 3
          /\ used' = used \cup Matches
          /\ cursor' = cursor + 1
          /\ UNCHANGED firstA
Advance == /\ cursor <= 6 /\ (cursor \in used \/ Cardinality(Matches) < 3)
           /\ cursor' = cursor + 1 /\ UNCHANGED <<firstA, used>>
Next == Record \/ Advance
Spec == Init /\ [][Next]_vars /\ WF_vars(Next)
TypeOK == firstA \subseteq 1..3 /\ cursor \in 1..7 /\ used \subseteq 1..6
BothFound == cursor = 7 => used = 1..6
Terminates == <>(cursor = 7)
====
