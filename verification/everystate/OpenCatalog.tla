---- MODULE OpenCatalog ----
EXTENDS Naturals
\* database.Open and migrate, internal/database/database.go. One opener,
\* an optional concurrent upgrade before the migration lock, and one
\* successful or failed migration. Track only this opener's durable writes.
VARIABLES phase, version, schema, journal
vars == <<phase,version,schema,journal>>
Init == /\ phase = "open" /\ version \in {0,1,2,3}
        /\ schema = FALSE /\ journal = FALSE
Check == /\ phase = "open"
         /\ phase' = CASE version > 2 -> "reject" [] version = 2 -> "accepted" [] OTHER -> "pending"
         /\ UNCHANGED <<version,schema,journal>>
Upgrade == /\ phase = "pending" /\ version < 2 /\ version' \in {2,3}
           /\ UNCHANGED <<phase,schema,journal>>
\* BEGIN IMMEDIATE then recheck user_version. Observe a concurrent upgrade.
Lock == /\ phase = "pending"
        /\ phase' = CASE version > 2 -> "reject" [] version = 2 -> "accepted" [] OTHER -> "migrating"
        /\ UNCHANGED <<version,schema,journal>>
\* DDL, seeds and user_version commit together. Failure rolls them back.
Commit == /\ phase = "migrating" /\ version' = 2 /\ phase' = "accepted"
          /\ schema' = TRUE /\ UNCHANGED journal
Rollback == /\ phase = "migrating" /\ phase' = "reject"
            /\ UNCHANGED <<version,schema,journal>>
EnableWAL == /\ phase = "accepted" /\ journal' = TRUE /\ phase' = "ready"
             /\ UNCHANGED <<version,schema>>
Next == Check \/ Upgrade \/ Lock \/ Commit \/ Rollback \/ EnableWAL
Spec == Init /\ [][Next]_vars /\ WF_vars(Next)
TypeOK == phase \in {"open","pending","migrating","accepted","ready","reject"}
          /\ version \in {0,1,2,3} /\ schema \in BOOLEAN /\ journal \in BOOLEAN
RejectUnmodified == phase = "reject" => ~(schema \/ journal)
Compatible == (schema \/ journal) => version = 2
Finished == <>(phase \in {"ready","reject"})
====
