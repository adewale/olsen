---- MODULE CatalogWrite ----
EXTENDS Naturals
\* Two jobs, one existing file, one atomic replacement. Values 0/1/2
\* identify distinct byte versions. Successful I/O. No delete/reinsert.
\* MAX attempts follows internal/indexer/indexer.go processFile.
Workers == {"A","B"}
VARIABLES disk, stored, payload, highest, rev, seen, prior, image, decoded, pc, attempts
vars == <<disk,stored,payload,highest,rev,seen,prior,image,decoded,pc,attempts>>
Zero == [w \in Workers |-> 0]
Init == /\ disk = 1 /\ stored = 0 /\ payload = 0 /\ highest = 0 /\ rev = 0
        /\ seen = Zero /\ prior = Zero /\ image = Zero /\ decoded = Zero
        /\ pc = [w \in Workers |-> "start"] /\ attempts = Zero

Replace == /\ disk = 1 /\ disk' = 2
           /\ UNCHANGED <<stored,payload,highest,rev,seen,prior,image,decoded,pc,attempts>>

\* database.GetPhotoState observes revision and stored hash in one SELECT.
Observe(w) == /\ pc[w] = "start"
              /\ attempts' = [attempts EXCEPT ![w] = @ + 1]
              /\ seen' = [seen EXCEPT ![w] = rev]
              /\ prior' = [prior EXCEPT ![w] = stored]
              /\ pc' = [pc EXCEPT ![w] = "read"]
              /\ UNCHANGED <<disk,stored,payload,highest,rev,image,decoded>>

\* readPhotoSource in source.go. The same open handle supplies the
\* content hash and bytes. In this model existing previews are complete.
Read(w) == /\ pc[w] = "read"
           /\ image' = [image EXCEPT ![w] = disk]
           /\ pc' = [pc EXCEPT ![w] = IF disk = prior[w] THEN "done" ELSE "decode"]
           /\ UNCHANGED <<disk,stored,payload,highest,rev,seen,prior,decoded,attempts>>

\* processFileAttempt: extractMetadata, JPEG or RAW decode use captured data.
Decode(w) == /\ pc[w] = "decode"
             /\ decoded' = [decoded EXCEPT ![w] = image[w]]
             /\ pc' = [pc EXCEPT ![w] = "check"]
             /\ UNCHANGED <<disk,stored,payload,highest,rev,seen,prior,image,attempts>>

Retry(w) == IF attempts[w] < 3 THEN "start" ELSE "failed"
\* photoSource.validate and SaveIndexedPhoto are separate. A replacement
\* can still occur after validation and before the guarded transaction.
Validate(w) == /\ pc[w] = "check"
               /\ pc' = [pc EXCEPT ![w] = IF image[w] = disk THEN "save" ELSE Retry(w)]
               /\ UNCHANGED <<disk,stored,payload,highest,rev,seen,prior,image,decoded,attempts>>

\* database.savePhoto: revision comparison and update in one transaction.
Save(w) == /\ pc[w] = "save"
           /\ IF seen[w] = rev
              THEN /\ stored' = image[w] /\ payload' = decoded[w] /\ rev' = rev + 1
                   /\ highest' = IF image[w] > highest THEN image[w] ELSE highest
                   /\ pc' = [pc EXCEPT ![w] = "done"]
              ELSE /\ UNCHANGED <<stored,payload,highest,rev>>
                   /\ pc' = [pc EXCEPT ![w] = Retry(w)]
           /\ UNCHANGED <<disk,seen,prior,image,decoded,attempts>>

Next == Replace \/ \E w \in Workers : Observe(w) \/ Read(w) \/ Decode(w) \/ Validate(w) \/ Save(w)
Spec == Init /\ [][Next]_vars /\ WF_vars(Next)
TypeOK == /\ disk \in 1..2 /\ stored \in 0..2 /\ highest \in 0..2 /\ payload \in 0..2
          /\ rev \in 0..2 /\ seen \in [Workers -> 0..2] /\ prior \in [Workers -> 0..2]
          /\ image \in [Workers -> 0..2] /\ decoded \in [Workers -> 0..2]
          /\ attempts \in [Workers -> 0..3]
          /\ pc \in [Workers -> {"start","read","decode","check","save","done","failed"}]
NoLostWrite == stored = highest
Coherent == stored = payload
Finished == <>(\A w \in Workers : pc[w] = "done")
====
