---- MODULE WorkerProgress ----
\* internal/indexer/indexer.go, sequential calls on one engine. At most two
\* files, two workers, a callback that always returns, perf tracking enabled.
\* "done" is the sum of processed, skipped and failed. No concurrent caller
\* can start a run while e.running is true. See TestIndexRunAccounting.
EXTENDS Naturals
CONSTANTS Runs, MaxFiles
VARIABLES pass, phase, found, done, canceled, pending, reported, records, ended
vars == <<pass, phase, found, done, canceled, pending, reported, records, ended>>

\* NewEngine.
Init ==
  /\ pass = 0 /\ phase = "idle" /\ found = 0 /\ done = 0
  /\ canceled = FALSE /\ pending = {} /\ reported = 0 /\ records = 0 /\ ended = FALSE

\* IndexDirectoryContext sets running and resets stats and perf under e.mu.
Start ==
  /\ pass < Runs /\ phase \in {"idle", "ok", "interrupted"}
  /\ pass' = pass + 1 /\ phase' = "scanning" /\ found' = 0 /\ done' = 0
  /\ canceled' \in BOOLEAN /\ pending' = {} /\ reported' = 0
  /\ records' = 0 /\ ended' = FALSE

\* A signal before or during work, prior to checking the final context.
Cancel ==
  /\ phase \in {"scanning","active"} /\ ~canceled /\ canceled' = TRUE
  /\ UNCHANGED <<pass, phase, found, done, pending, reported, records, ended>>

\* A successful walk publishes FilesFound. Zero also covers an empty tree.
Scan ==
  /\ phase = "scanning" /\ ~canceled /\ phase' = "active"
  /\ found' \in 0..MaxFiles
  /\ UNCHANGED <<pass, done, canceled, pending, reported, records, ended>>

\* worker records a disposition and snapshots the callback arguments under
\* one lock. In-flight commits can still finish after cancellation.
RecordDisposition ==
  /\ phase = "active" /\ done < found
  /\ done' = done + 1 /\ records' = records + 1 /\ pending' = pending \cup {done + 1}
  /\ UNCHANGED <<pass, phase, found, canceled, reported, ended>>

\* Callback runs outside the lock. Both delivery orders are permitted.
Notify ==
  /\ reported' \in pending /\ pending' = pending \ {reported'}
  /\ UNCHANGED <<pass, phase, found, done, canceled, records, ended>>

\* No callback survives wg.Wait. Pre-canceled and empty runs exit through
\* the same deferred timestamp/running finalizer. A canceled run may leave
\* files without any disposition.
Finish ==
  /\ (phase = "active" /\ (done = found \/ canceled)) \/ (phase = "scanning" /\ canceled)
  /\ pending = {} /\ phase' = IF canceled THEN "interrupted" ELSE "ok"
  /\ ended' = TRUE
  /\ UNCHANGED <<pass, found, done, canceled, pending, reported, records>>

Next == Start \/ Cancel \/ Scan \/ RecordDisposition \/ Notify \/ Finish
Spec == Init /\ [][Next]_vars /\ WF_vars(Next)
TypeOK ==
  /\ pass \in 0..Runs /\ done \in 0..(Runs * MaxFiles) /\ found \in 0..MaxFiles
  /\ phase \in {"idle","scanning","active","ok","interrupted"}
  /\ canceled \in BOOLEAN /\ ended \in BOOLEAN
  /\ reported \in 0..(Runs * MaxFiles) /\ records \in 0..(Runs * MaxFiles)
  /\ pending \subseteq 1..(Runs * MaxFiles)
BoundedProgress == reported <= found
HonorCancellation == canceled => phase # "ok"
PerRunCounts == done = records /\ done <= found /\ (phase = "ok" => done = found)
Finalized == phase \in {"ok","interrupted"} => ended /\ pending = {}
Finished == <>(pass = Runs /\ phase \in {"ok","interrupted"})
====
