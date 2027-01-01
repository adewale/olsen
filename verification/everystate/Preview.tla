---- MODULE Preview ----
\* One immutable DNG (testdata/raw/ramp.dng), one catalog, successive calls.
\* Each action is the visible outcome of one whole call. No concurrent calls.
VARIABLES row, raw, tick
vars == <<row, raw, tick>>
Init == row = "absent" /\ raw = FALSE /\ tick = FALSE

\* processFile: format unsupported by image.Decode, save metadata + hash.
SaveMetadata == /\ row = "absent" /\ ~raw
                /\ row' = "metadata" /\ UNCHANGED <<raw, tick>>
\* Operator starts using a RAW-enabled binary, without changing the file.
EnableRaw == /\ ~raw /\ raw' = TRUE /\ UNCHANGED <<row, tick>>
\* canSkipPreview: raw_unavailable is skipped only without RAW support.
Hit == row /= "absent" /\ ~(raw /\ row = "metadata")
\* Toggle a bit to distinguish an actual retry from doing nothing.
SkipUnchanged == /\ Hit /\ tick' = ~tick /\ UNCHANGED <<row, raw>>
\* DecodeRaw succeeds on this input and SaveIndexedPhoto commits previews.
SavePreview == /\ raw /\ ~Hit /\ row' = "ready" /\ tick' = ~tick /\ UNCHANGED raw
Retry == SkipUnchanged \/ SavePreview
Next == SaveMetadata \/ EnableRaw \/ Retry
Spec == Init /\ [][Next]_vars /\ WF_vars(EnableRaw) /\ WF_vars(Retry)
TypeOK == row \in {"absent", "metadata", "ready"} /\ raw \in BOOLEAN /\ tick \in BOOLEAN
\* A capable retry on this decodable file should not skip a missing preview.
NoFalseHit == ~(raw /\ row = "metadata" /\ Hit)
EventuallyReady == <>(row = "ready")
====
