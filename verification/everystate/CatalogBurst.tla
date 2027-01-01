---- MODULE CatalogBurst ----
EXTENDS Naturals
\* Exactly three photos one second apart at one focal length. Revision 0:
\* one camera, one eligible burst. Revision 1: different middle camera,
\* so fewer than three match. IDs and endpoint dates never change.
Analysts == {"A", "B"}
VARIABLES rev, grouped, pc, seen, fresh
vars == <<rev, grouped, pc, seen, fresh>>
Init == /\ rev = 0 /\ grouped = FALSE /\ fresh = FALSE
        /\ pc = [a \in Analysts |-> "ready"]
        /\ seen = [a \in Analysts |-> 0]

\* internal/indexer/burst.go: detectBursts and findBurstSequences. The snapshot fully determines
\* the batch. The snapshot and publication are separate operations.
Detect(a) == /\ pc[a] = "ready"
             /\ seen' = [seen EXCEPT ![a] = rev]
             /\ pc' = [pc EXCEPT ![a] = "detected"]
             /\ UNCHANGED <<rev, grouped, fresh>>

\* SaveBursts compares to fresh groups inside the publishing transaction.
\* Analyze uses one SQLite snapshot. A failed snapshot upgrade cannot publish.
Publish(a) == /\ pc[a] = "detected"
              /\ pc' = [pc EXCEPT ![a] = "done"]
              /\ IF seen[a] # rev
                    THEN UNCHANGED <<grouped, fresh>>
                    ELSE /\ grouped' = (seen[a] = 0)
                         /\ fresh' = (fresh \/ seen[a] = 1)
              /\ UNCHANGED <<rev, seen>>

\* internal/database/schema.go: invalidate_burst_on_edit clears the group
\* in the same transaction that changes the camera.
ReindexMiddle == /\ rev = 0 /\ rev' = 1
                 /\ grouped' = FALSE
                 /\ UNCHANGED <<pc, seen, fresh>>
Next == (\E a \in Analysts : Detect(a) \/ Publish(a)) \/ ReindexMiddle
Spec == Init /\ [][Next]_vars
TypeOK == /\ rev \in 0..1 /\ grouped \in BOOLEAN /\ fresh \in BOOLEAN
          /\ pc \in [Analysts -> {"ready","detected","done"}]
          /\ seen \in [Analysts -> 0..1]
ValidMembership == grouped => rev = 0
NoLostAnalysis == fresh => ~grouped
====
