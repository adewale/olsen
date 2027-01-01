---- MODULE JobResult ----
\* cmd/olsen/commands.go indexCommand. One batch and an optional perf
\* export, including a report failure. No startup or argument errors.
VARIABLES outcome, engine, report, exit
vars == <<outcome,engine,report,exit>>
Init == outcome = "running" /\ engine = "pending" /\ report = "pending" /\ exit = "pending"
\* internal/indexer/indexer.go worker records per-file dispositions.
Process == /\ outcome = "running"
           /\ outcome' \in {"complete","partial","failedAll","interrupted"}
           /\ UNCHANGED <<engine,report,exit>>
\* IndexDirectoryContext waits for workers before finalizing run status.
Finish == /\ outcome # "running" /\ engine = "pending"
          /\ engine' = IF outcome = "interrupted" THEN "canceled" ELSE "nil"
          /\ UNCHANGED <<outcome,report,exit>>
\* The optional report runs even for interrupted and failed batches.
Export == /\ engine # "pending" /\ report = "pending"
          /\ report' \in {"skipped","written","error"} /\ UNCHANGED <<outcome,engine,exit>>
\* indexCommand preserves the indexing error when joining export errors.
Return == /\ report # "pending" /\ exit = "pending"
          /\ exit' = IF engine = "canceled" \/ outcome = "failedAll" \/ report = "error"
                     THEN "nonzero" ELSE "zero"
          /\ UNCHANGED <<outcome,engine,report>>
Next == Process \/ Finish \/ Export \/ Return
Spec == Init /\ [][Next]_vars /\ WF_vars(Next)
TypeOK == outcome \in {"running","complete","partial","failedAll","interrupted"}
          /\ engine \in {"pending","nil","canceled"} /\ exit \in {"pending","zero","nonzero"}
          /\ report \in {"pending","skipped","written","error"}
SignalVisible == outcome = "interrupted" => exit # "zero"
FailureVisible == (outcome = "failedAll" \/ report = "error") => exit # "zero"
SuccessPreserved == (outcome \in {"complete","partial"} /\ report # "error") => exit # "nonzero"
Finished == <>(exit # "pending")
====
