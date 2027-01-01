---- MODULE BrowseLinks ----
\* One browser, stable catalog, three photos fit on one page. Photos 1
\* and 2 have different colours and lenses. Photo 3 has a different year.
\* Repeated values represent distinct selections. Order and duplicates,
\* URL escaping and unrelated fields are covered in Go (FuzzFilterRemoval).
EXTENDS Naturals, FiniteSets
CONSTANTS KeepHistoricYear, KeepSiblingChips
VARIABLES phase, otherYear, year, selected, advertised, wantedYear, wanted
vars == <<phase, otherYear, year, selected, advertised, wantedYear, wanted>>

NoYear == 10000  \* Represents nil, never sent as a numeric URL value
Cases == {0, 1, 1899, 2101, 9999}
Years == {2024, otherYear}
Colours == {"red","blue"}
Lenses == {"Zoom","Prime"}
Filters == Colours \cup Lenses

\* internal/query/engine.go, buildWhereClause: OR within each dimension,
\* AND between dimensions. The third photo matches neither pair of values.
Results(y, fs) ==
  { p \in 1..3 :
    /\ (y = NoYear \/ y = (IF p = 3 THEN otherYear ELSE 2024))
    /\ (fs \cap Colours = {} \/ (p = 1 /\ "red" \in fs) \/ (p = 2 /\ "blue" \in fs))
    /\ (fs \cap Lenses = {} \/ (p = 1 /\ "Zoom" \in fs) \/ (p = 2 /\ "Prime" \in fs)) }

Init ==
  /\ phase = "start" /\ otherYear \in Cases
  /\ year = NoYear /\ selected = {} /\ advertised = 0
  /\ wantedYear = NoYear /\ wanted = {}

\* internal/query/url_mapper.go:183,236. Repeated values are allowed in
\* incoming URLs even though the ordinary UI selects one value at a time.
Open(fs) ==
  /\ phase = "start" /\ phase' = "browse" /\ selected' = fs
  /\ UNCHANGED <<otherYear, year, advertised, wantedYear, wanted>>

\* internal/query/facets.go:226-297, facet_url_builder.go:70-88.
\* A positive unselected year count offers a link to that exact result set.
ClickYear(y) ==
  /\ phase = "browse" /\ y # year /\ Results(y,selected) # {}
  /\ advertised' = Cardinality(Results(y,selected))
  /\ year' = y /\ phase' = "yearURL"
  /\ wantedYear' = y /\ wanted' = selected
  /\ UNCHANGED <<otherYear, selected>>

\* internal/explorer/server.go:488-497,555-564,638 (removeStringFromSlice)
\* and internal/query/facet_url_builder.go:56-66,130-140 (removeFromSlice).
\* A selected facet and its chip both remove only the requested value.
\* FALSE restores the original whole-dimension clear.
RemoveChip(c) ==
  /\ phase = "browse" /\ c \in selected
  /\ phase' = "chipURL"
  /\ wanted' = selected \ {c} /\ wantedYear' = year
  /\ selected' = IF KeepSiblingChips THEN {v \in selected : v # c}
                 ELSE selected \ (IF c \in Colours THEN Colours ELSE Lenses)
  /\ UNCHANGED <<otherYear, year, advertised>>

\* internal/query/url_mapper.go:126-143,275-281. A generated numeric year
\* passes parseYear if it falls inside SQLite/EXIF's four-digit domain.
\* FALSE reproduces the former 1900..2100 restriction.
Follow ==
  /\ phase \in {"yearURL","chipURL"}
  /\ year' = IF year \in (IF KeepHistoricYear THEN 0..9999 ELSE 1900..2100)
             THEN year ELSE NoYear
  /\ phase' = IF phase = "yearURL" THEN "yearPage" ELSE "chipPage"
  /\ UNCHANGED <<otherYear, selected, advertised, wantedYear, wanted>>

\* internal/explorer/server.go:472. The rendered page permits another click.
BrowseAgain ==
  /\ phase \in {"yearPage","chipPage"} /\ phase' = "browse"
  /\ wanted' = {} /\ wantedYear' = NoYear /\ advertised' = 0
  /\ UNCHANGED <<otherYear, year, selected>>

Next ==
  \/ \E fs \in {{}, Colours, Lenses, Filters} : Open(fs)
  \/ \E y \in Years : ClickYear(y)
  \/ \E c \in Filters : RemoveChip(c)
  \/ Follow \/ BrowseAgain

\* Only an initiated navigation must finish. The user can stop clicking.
Spec == Init /\ [][Next]_vars /\ WF_vars(Follow)
TypeOK ==
  /\ phase \in {"start","browse","yearURL","chipURL","yearPage","chipPage"}
  /\ otherYear \in Cases /\ year \in (Years \cup {NoYear})
  /\ wantedYear \in (Years \cup {NoYear}) /\ advertised \in 0..3
  /\ selected \subseteq Filters /\ wanted \subseteq Filters
ClickCount == phase = "yearPage" => Cardinality(Results(year,selected)) = advertised
RemoveOnlyNamedChip == phase = "chipPage" => selected = wanted
FilterPreservation == phase \in {"yearPage","chipPage"} =>
  (year = wantedYear /\ selected = wanted)
LinksResolve == (phase \in {"yearURL","chipURL"}) ~> (phase \in {"yearPage","chipPage"})
====
