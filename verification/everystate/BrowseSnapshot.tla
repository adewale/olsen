---- MODULE BrowseSnapshot ----
\* One unfiltered GET /photos in WAL mode, initially one row, at most one
\* more insert. Same camera + year, all rows fit on page 1. Row count thus
\* identifies the visible database version. No cross-request consistency.
\* TestHTTPGridSnapshot covers commits at three of the same boundaries.
EXTENDS Naturals

CONSTANT SharedSnapshot  \* FALSE reproduces the old per-statement reads
VARIABLES catalog, stage, open, snapshot, total, grid, camera, year
vars == <<catalog, stage, open, snapshot, total, grid, camera, year>>
reading == {"count","grid","camera","year","release"}

Init ==
  /\ catalog = 1 /\ stage = "begin" /\ open = FALSE /\ snapshot = 0
  /\ total = 0 /\ grid = 0 /\ camera = 0 /\ year = 0

\* internal/database/database.go, savePhoto:238. Only a successful commit
\* changes visibility. A rolled-back writer has no effect on these reads.
CommitInsert ==
  /\ catalog = 1 /\ catalog' = 2
  /\ UNCHANGED <<stage, open, snapshot, total, grid, camera, year>>

\* internal/explorer/server.go:167-176,377-386. BeginTx is deferred in
\* SQLite. An insert between BEGIN and the first SELECT must be visible.
BeginRead ==
  /\ stage = "begin" /\ open' = TRUE /\ stage' = "count"
  /\ UNCHANGED <<catalog, snapshot, total, grid, camera, year>>

\* internal/query/engine.go:54. The first SELECT acquires the snapshot.
ReadCount ==
  /\ stage = "count" /\ stage' = "grid"
  /\ snapshot' = catalog /\ total' = catalog
  /\ UNCHANGED <<catalog, open, grid, camera, year>>

\* The reader supplied to NewEngine is the same *sql.Tx for every SELECT.
Visible == IF SharedSnapshot THEN snapshot ELSE catalog

\* internal/query/engine.go:60-78. One statement observes a single version
\* even if the writer commits while its rows are being scanned.
ReadGrid ==
  /\ stage = "grid" /\ stage' = "camera" /\ grid' = Visible
  /\ UNCHANGED <<catalog, open, snapshot, total, camera, year>>

\* internal/query/facets.go:29,116. computeCameraFacet.
ReadCamera ==
  /\ stage = "camera" /\ stage' = "year" /\ camera' = Visible
  /\ UNCHANGED <<catalog, open, snapshot, total, grid, year>>

\* internal/query/facets.go:39,258. computeYearFacet. Other facet reads
\* have no modeled output. The writer can commit on either side of them.
ReadYear ==
  /\ stage = "year" /\ stage' = "release" /\ year' = Visible
  /\ UNCHANGED <<catalog, open, snapshot, total, grid, camera>>

\* internal/explorer/server.go:180-187. pageFacets discards the entire rail
\* on any facet failure. Zero is unambiguous in this nonempty fixture.
FacetFailure ==
  /\ (stage = "camera" \/ (stage \in {"year","release"} /\ camera # 0))
  /\ stage' = "release" /\ camera' = 0 /\ year' = 0
  /\ UNCHANGED <<catalog, open, snapshot, total, grid>>

\* internal/explorer/server.go:176. Successful commit releases the connection.
Release ==
  /\ stage = "release" /\ open' = FALSE /\ stage' = "render"
  /\ UNCHANGED <<catalog, snapshot, total, grid, camera, year>>

\* internal/explorer/server.go:168-176. Begin error, query error, rollback
\* on cancellation or failure to commit. There is no successful grid.
Abort ==
  /\ (stage = "begin" \/ stage \in reading)
  /\ stage' = "error" /\ open' = FALSE
  /\ UNCHANGED <<catalog, snapshot, total, grid, camera, year>>

\* internal/explorer/server.go:472. Render only the materialized result.
Render ==
  /\ stage = "render" /\ stage' = "done"
  /\ UNCHANGED <<catalog, open, snapshot, total, grid, camera, year>>

Read == BeginRead \/ ReadCount \/ ReadGrid \/ ReadCamera \/ ReadYear \/ Release \/ Render
Next == Read \/ CommitInsert \/ FacetFailure \/ Abort
\* Assume each database call returns and the request continues to run.
Spec == Init /\ [][Next]_vars /\ WF_vars(Read)
TypeOK ==
  /\ catalog \in 1..2 /\ open \in BOOLEAN /\ snapshot \in 0..2
  /\ stage \in (reading \cup {"begin","render","done","error"})
  /\ total \in 0..2 /\ grid \in 0..2 /\ camera \in 0..2 /\ year \in 0..2
ConnectionScope == open = (stage \in reading)
GridAgrees == stage = "done" => total = grid
FacetsAgree == stage = "done" => camera = year
OneSnapshot == stage = "done" =>
  (snapshot = total /\ total = grid /\ (camera = 0 \/ camera = total) /\ year = camera)
EventuallyReleased == <>(stage \in {"done","error"} /\ ~open)
====
