---- MODULE SampleQA ----
\* A medium JPEG chosen for sampling, with logging enabled. Storage works,
\* the JPEG decodes, and the catalog accepts this snapshot. Artifact capture
\* may be enabled or disabled. Codec fidelity is tested separately by
\* TestSampledJPEGDiagnostics. TestSampledQAOutput covers file dispatch.
VARIABLES stage, equal, psnr, exact, logged, enabled, files
vars == <<stage, equal, psnr, exact, logged, enabled, files>>

\* internal/quality/pipeline.go, GenerateThumbnailsWithDiag after JPEG encode.
Init ==
  /\ stage = "encoded" /\ equal = FALSE /\ psnr = "unset"
  /\ exact = FALSE /\ logged = FALSE /\ enabled \in BOOLEAN /\ files = {}

\* Compare the decoded JPEG against a pre-encode Lanczos reference.
\* metrics.go: ComputePSNR returns +Inf exactly when the MSE is zero.
Measure ==
  /\ stage = "encoded" /\ stage' = "measured" /\ equal' \in BOOLEAN
  /\ psnr' = IF equal' THEN "infinite" ELSE "finite"
  /\ UNCHANGED <<exact, logged, enabled, files>>

\* pipeline.go: MetricsDiag.ExactMatch records a perfect result explicitly.
\* A nil PSNRVsRefDB pointer serializes as JSON null.
EncodeMetrics ==
  /\ stage = "measured" /\ stage' = "sampled"
  /\ exact' = equal /\ psnr' = IF equal THEN "null" ELSE psnr
  /\ UNCHANGED <<equal, logged, enabled, files>>

\* internal/indexer/indexer.go: processFileAttempt publishes only after save.
Commit ==
  /\ stage = "sampled" /\ stage' = "committed"
  /\ UNCHANGED <<equal, psnr, exact, logged, enabled, files>>

\* internal/quality/logging.go: Logger.Log marshals diagnostics and appends
\* one line. A serialization failure warns and lets indexing continue.
Serializable == psnr \in {"finite", "null"}
Log ==
  /\ stage = "committed" /\ stage' = "attempted" /\ logged' = Serializable
  /\ UNCHANGED <<equal, psnr, exact, enabled, files>>

\* ArtifactManager.SaveArtifacts skips if disabled or if JSON marshal failed.
SaveDiagnostic ==
  /\ stage = "attempted"
  /\ stage' = IF enabled /\ Serializable THEN "resizing" ELSE "processed"
  /\ files' = IF enabled /\ Serializable THEN {"diag.json"} ELSE files
  /\ UNCHANGED <<equal, psnr, exact, logged, enabled>>

\* SaveArtifacts writes the resized PNG and the delivered JPEG separately.
SaveResize ==
  /\ stage = "resizing" /\ stage' = "savingJPEG"
  /\ files' = files \cup {"resized.png"}
  /\ UNCHANGED <<equal, psnr, exact, logged, enabled>>
SaveJPEG ==
  /\ stage = "savingJPEG" /\ stage' = "processed"
  /\ files' = files \cup {"final.jpg"}
  /\ UNCHANGED <<equal, psnr, exact, logged, enabled>>

Next == Measure \/ EncodeMetrics \/ Commit \/ Log \/ SaveDiagnostic \/ SaveResize \/ SaveJPEG
Spec == Init /\ [][Next]_vars /\ WF_vars(Next)
AllFiles == {"diag.json","resized.png","final.jpg"}
TypeOK ==
  /\ stage \in {"encoded","measured","sampled","committed","attempted","resizing","savingJPEG","processed"}
  /\ psnr \in {"unset","finite","infinite","null"}
  /\ equal \in BOOLEAN /\ exact \in BOOLEAN /\ logged \in BOOLEAN /\ enabled \in BOOLEAN
  /\ files \subseteq AllFiles
SampleLogged == stage = "processed" => logged
SampleSaved == (stage = "processed" /\ enabled) => files = AllFiles
DisabledRespected == ~enabled => files = {}
AccurateMetrics == stage = "processed" =>
  (exact = equal /\ psnr = (IF equal THEN "null" ELSE "finite"))
Finished == <>(stage = "processed")
====
