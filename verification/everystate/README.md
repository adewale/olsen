# Olsen state models

Run `make test-models` from the repository root. This uses npm's `npx` with EveryState 0.4.14 pinned. For an installed binary use `make test-models EVERYSTATE=/path/to/everystate`. To inspect a single model, run `everystate -json verification/everystate/CatalogWrite.tla`. The checker reads the matching `.cfg`.

These checks cover the fixes to the audit of `ea7dda0`. Each module describes the relevant transitions in Olsen. The Go tests exercise the actual implementation with temporary catalogs, input fixtures and controlled scheduling. Keep the model and regression test in sync when changing a workflow.

| Model | Bounds and promise | Go regression tests |
|---|---|---|
| CatalogWrite | Two workers, one existing path, one atomic file replacement and up to three attempts each. The stored hash must match the decoded version. A stale writer cannot replace a newer commit. | `TestIndexFileReplacement`, `TestIndexedPhotoRejectsStaleWrites` |
| WorkerTimeout | One worker, one photo, one deadline and possible parent cancellation. A commit that wins must be counted. All effects finish before the run returns. | `TestIndexWaitsForCommit`, `TestIndexWaitsForFallbackEncoder` |
| OpenCatalog | One opener, optional intervening upgrade, older, supported and newer versions. Refusal or rollback leaves the schema and journal mode unchanged. | `TestOpenRejectsNewerCatalogWithoutWrites`, `TestMigratePreservesPhotosAndAssociations`, `TestFailedMigrationRollsBack` |
| CatalogBurst | Two analysts, one three-photo group, one camera edit. Obsolete membership cannot persist or overwrite fresh analysis. | `TestBurstInvalidationAndStalePublication`, `TestAnalyzeRetriesConcurrentEdit` |
| Interleaved | All eight within-second orderings for two cameras shooting once each at three timestamps. Both groups must be found. | `TestBurstInterleavingProperty`, `FuzzBurstInterleaving` |
| Preview | One unchanged DNG with no embedded preview. RAW decoding eventually becomes available and retries continue. A capable retry must fill the missing thumbnail. | `TestPreviewRetryAfterRawUpgrade`, `TestPreviewMissingOrSkipped`, `TestVerifyPreviewPolicy` |
| BrowseSnapshot | One HTTP request, one concurrent insert, first page only. Materialized results and facets agree, and the connection is released even on failure. | `TestHTTPGridSnapshot` |
| JobResult | One job, four outcomes, optional performance export. Interrupted and wholly failed runs exit nonzero even when export succeeds. | `TestIndexInterruptedExitStatus`, `TestIndexBatchExitStatus` |
| BrowseLinks | One client, three photos, five boundary years plus 2024, two colors and two lenses. Links preserve the requested filters. | `TestHTTPFilterLinks`, `TestFacetClickInvariant`, `FuzzFilterRemoval`, `FuzzParsePath` |
| WorkerProgress | Two sequential calls with zero to two files, unordered callbacks and cancellation. Per-run counts stay bounded and early returns finalize statistics. | `TestIndexRunAccounting` |
| SampleQA | One sampled image, exact and lossy output, optional artifacts and writable storage. Metrics serialize and enabled artifacts are emitted. | `TestSampledQAOutput`, `TestSampledJPEGDiagnostics` |

## Limits

The models enumerate bounded behaviors. They do not prove the implementation correct for every input. The checks assume SQLite transactions are atomic and operations eventually return. Terminating workflows disable deadlock checking. Progress properties use weak fairness where indicated. The file model assumes an atomic replacement, with no operating-system transaction connecting the filesystem to SQLite. An external edit after the final check can still require a later scan.

Run `make test-ci` for the full Go suite followed by short tests under the race detector. `make test-fuzz FUZZTIME=10s` explores new inputs for each target. Normal Go tests replay seeds and run the deterministic property checks.
