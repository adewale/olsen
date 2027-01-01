---- MODULE WorkerTimeout ----
\* One worker, one changed file, enabled diagnostic log. Model the last
\* attempt only. Private image work and SQL writes before COMMIT are hidden.
\* Calls eventually finish, including uninterruptible encoders and SQLite.
\* See internal/indexer/lifecycle_test.go for both critical schedules.
VARIABLES stage, ctx, canceled, committed, outcome, run, lateStats, lateLog
vars == <<stage, ctx, canceled, committed, outcome, run, lateStats, lateLog>>

Init ==
  /\ stage = "processing" /\ ctx = "live" /\ canceled = FALSE
  /\ committed = FALSE /\ outcome = "waiting" /\ run = "active"
  /\ lateStats = FALSE /\ lateLog = FALSE

\* internal/indexer/indexer.go, processFileWithTimeout. No detached child.
\* The per-file timer signals cancellation without settling the outcome.
Deadline ==
  /\ outcome = "waiting" /\ ctx = "live" /\ ctx' = "deadline"
  /\ UNCHANGED <<stage, canceled, committed, outcome, run, lateStats, lateLog>>

\* Parent cancellation can follow the file deadline or even the worker result.
Cancel ==
  /\ run = "active" /\ ~canceled /\ canceled' = TRUE
  /\ ctx' = IF ctx = "live" THEN "cancel" ELSE ctx
  /\ UNCHANGED <<stage, committed, outcome, run, lateStats, lateLog>>

\* internal/database/database.go: SaveIndexedPhoto's transaction reaches
\* the context check in database/sql.Tx.Commit (Go 1.26.12, sql.go:2291).
CheckContext ==
  /\ stage = "processing" /\ ctx = "live" /\ stage' = "checked"
  /\ UNCHANGED <<ctx, canceled, committed, outcome, run, lateStats, lateLog>>

\* sql.go:2299. tx.done wins the CAS against the rollback goroutine.
ClaimCommit ==
  /\ stage = "checked" /\ stage' = "committing"
  /\ UNCHANGED <<ctx, canceled, committed, outcome, run, lateStats, lateLog>>

\* go-sqlite3 v1.14.55 sqlite3.go:793. COMMIT uses context.Background().
Commit ==
  /\ stage = "committing" /\ stage' = "written" /\ committed' = TRUE
  /\ UNCHANGED <<ctx, canceled, outcome, run, lateStats, lateLog>>

\* A failed stage, observed cancellation, rollback or failed COMMIT.
Abort ==
  /\ stage \in {"processing", "checked", "committing"} /\ stage' = "aborted"
  /\ UNCHANGED <<ctx, canceled, committed, outcome, run, lateStats, lateLog>>

\* processFileAttempt.save updates thumbnail/hash counts under e.mu.
CountThumbnails ==
  /\ stage = "written" /\ stage' = "counted" /\ lateStats' = (run # "active")
  /\ UNCHANGED <<ctx, canceled, committed, outcome, run, lateLog>>

\* processFileAttempt calls quality.Logger.Log on the committed snapshot.
\* This tracks the attempt. SampleQA separately checks JSON and artifacts.
LogDiagnostic ==
  /\ stage = "counted" /\ stage' = "logged" /\ lateLog' = (run = "closed")
  /\ UNCHANGED <<ctx, canceled, committed, outcome, run, lateStats>>

\* worker reads the synchronous result. A successful commit wins even when
\* the context has expired. A failed file interrupted by its parent is ignored.
ReceiveResult ==
  /\ stage \in {"logged", "aborted"} /\ stage' = "done"
  /\ outcome' = IF stage = "logged" THEN "processed"
                 ELSE IF canceled THEN "interrupted" ELSE "failed"
  /\ UNCHANGED <<ctx, canceled, committed, run, lateStats, lateLog>>

\* IndexDirectoryContext waits for every worker before returning.
ReturnRun ==
  /\ outcome # "waiting" /\ run = "active"
  /\ run' = IF canceled THEN "interrupted" ELSE "returned"
  /\ UNCHANGED <<stage, ctx, canceled, committed, outcome, lateStats, lateLog>>

\* cmd/olsen/commands.go, indexCommand defers Engine.Close.
CloseLog ==
  /\ run \in {"returned", "interrupted"} /\ run' = "closed"
  /\ UNCHANGED <<stage, ctx, canceled, committed, outcome, lateStats, lateLog>>

Next == Deadline \/ Cancel \/ CheckContext \/ ClaimCommit \/ Commit \/ Abort
        \/ CountThumbnails \/ LogDiagnostic \/ ReceiveResult \/ ReturnRun \/ CloseLog
Spec == Init /\ [][Next]_vars /\ WF_vars(Next)
TypeOK ==
  /\ stage \in {"processing","checked","committing","written","counted","logged","aborted","done"}
  /\ ctx \in {"live","deadline","cancel"} /\ canceled \in BOOLEAN
  /\ outcome \in {"waiting","processed","failed","interrupted"}
  /\ run \in {"active","returned","interrupted","closed"}
  /\ committed \in BOOLEAN /\ lateStats \in BOOLEAN /\ lateLog \in BOOLEAN

NoFailedCommit == ~(outcome = "failed" /\ committed)
AccurateOutcome == outcome # "waiting" => (committed <=> outcome = "processed")
FinalStats == ~lateStats
NoLogAfterClose == ~lateLog
Drained == run # "active" => stage = "done"
EventuallyFinished == <>(run = "closed" /\ stage = "done")
====
