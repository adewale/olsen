package explorer

import (
	"html"
	"net/http"
	"net/http/httptest"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/adewale/olsen/internal/database"
	"github.com/adewale/olsen/internal/testsupport"
)

// HTTP-level tests for the explorer. These assert both the positive signal
// (the right content is present) and the negative one (errors, leaks, and
// wrong-status responses are absent), per the "not-empty assertions are weak
// oracles" rule.

func newTestServer(t *testing.T) *Server {
	t.Helper()

	db, err := database.Open(":memory:")
	if err != nil {
		t.Fatalf("Failed to open database: %v", err)
	}
	t.Cleanup(func() { _ = db.Close() })

	testsupport.InsertPhotos(t, db,
		testsupport.NewPhoto().
			WithCamera("Canon", "EOS R5").
			WithDateTaken(time.Date(2024, 6, 1, 12, 0, 0, 0, time.UTC)).
			WithColourName("blue").
			WithThumbnail("64").WithThumbnail("256").
			Build(),
		testsupport.NewPhoto().
			WithCamera("Leica Camera AG", "LEICA M11 Monochrom").
			WithDateTaken(time.Date(2023, 11, 5, 9, 0, 0, 0, time.UTC)).
			WithColourName("gray").
			WithThumbnail("64").
			Build(),
	)

	return NewServer(db, "localhost:0")
}

func get(t *testing.T, s *Server, path string) *httptest.ResponseRecorder {
	t.Helper()
	req := httptest.NewRequest(http.MethodGet, path, nil)
	rec := httptest.NewRecorder()
	s.router.ServeHTTP(rec, req)
	return rec
}

func TestHTTPPhotosPage(t *testing.T) {
	s := newTestServer(t)

	rec := get(t, s, "/photos")
	if rec.Code != http.StatusOK {
		t.Fatalf("GET /photos = %d, want 200; body: %s", rec.Code, rec.Body.String())
	}
	body := rec.Body.String()
	if !strings.Contains(body, "Canon") || !strings.Contains(body, "Leica Camera AG") {
		t.Error("photo grid missing expected camera facet content")
	}
	if strings.Contains(body, "Internal server error") {
		t.Error("page contains an error message despite 200 status")
	}
}

// TestHTTPLimitZeroDoesNotPanic is the HTTP-level regression for the
// division-by-zero panic: the full handler path, not just the URL parser,
// must survive hostile pagination values.
func TestHTTPLimitZeroDoesNotPanic(t *testing.T) {
	s := newTestServer(t)

	for _, q := range []string{"?limit=0", "?limit=-5", "?limit=0&page=3", "?offset=-1"} {
		rec := get(t, s, "/photos"+q)
		if rec.Code != http.StatusOK {
			t.Errorf("GET /photos%s = %d, want 200; body: %s", q, rec.Code, rec.Body.String())
		}
	}
}

// TestHTTPUnknownPathIs404 covers the regression where every unknown URL
// returned a blank 200 page.
func TestHTTPUnknownPathIs404(t *testing.T) {
	s := newTestServer(t)

	for _, path := range []string{"/nonexistent", "/photos/extra", "/api/unknown"} {
		rec := get(t, s, path)
		if rec.Code != http.StatusNotFound {
			t.Errorf("GET %s = %d, want 404", path, rec.Code)
		}
		if rec.Code == http.StatusOK && rec.Body.Len() == 0 {
			t.Errorf("GET %s returned a blank 200 page", path)
		}
	}
}

// TestHTTPMissingPhotoDoesNotLeakInternals asserts the 404 carries a generic
// message: SQL errors and file paths must stay in the server log.
func TestHTTPMissingPhotoDoesNotLeakInternals(t *testing.T) {
	s := newTestServer(t)

	rec := get(t, s, "/photo/99999")
	if rec.Code != http.StatusNotFound {
		t.Fatalf("GET /photo/99999 = %d, want 404", rec.Code)
	}
	body := rec.Body.String()
	if !strings.Contains(body, "Photo not found") {
		t.Errorf("404 body missing generic message, got: %q", body)
	}
	for _, leak := range []string{"sql:", "no rows", "sqlite", "/test/"} {
		if strings.Contains(body, leak) {
			t.Errorf("404 body leaks internal detail %q: %q", leak, body)
		}
	}
}

func TestHTTPThumbnail(t *testing.T) {
	s := newTestServer(t)

	rec := get(t, s, "/api/thumbnail/1/256")
	if rec.Code != http.StatusOK {
		t.Fatalf("GET /api/thumbnail/1/256 = %d, want 200; body: %s", rec.Code, rec.Body.String())
	}
	if ct := rec.Header().Get("Content-Type"); ct != "image/jpeg" {
		t.Errorf("Content-Type = %q, want image/jpeg", ct)
	}
	if etag := rec.Header().Get("ETag"); etag == "" {
		t.Error("thumbnail response missing ETag header")
	}
	if rec.Body.Len() == 0 {
		t.Error("thumbnail response has empty body")
	}

	// Conditional request with the returned ETag must yield 304 and no body.
	req := httptest.NewRequest(http.MethodGet, "/api/thumbnail/1/256", nil)
	req.Header.Set("If-None-Match", rec.Header().Get("ETag"))
	rec304 := httptest.NewRecorder()
	s.router.ServeHTTP(rec304, req)
	if rec304.Code != http.StatusNotModified {
		t.Errorf("conditional GET = %d, want 304", rec304.Code)
	}
	if rec304.Body.Len() != 0 {
		t.Errorf("304 response carries a body of %d bytes", rec304.Body.Len())
	}

	// Sad paths: bad size and missing photo are 4xx, never 200 or 500.
	if rec := get(t, s, "/api/thumbnail/1/333"); rec.Code != http.StatusBadRequest {
		t.Errorf("invalid size = %d, want 400", rec.Code)
	}
	if rec := get(t, s, "/api/thumbnail/99999/256"); rec.Code != http.StatusNotFound {
		t.Errorf("missing photo thumbnail = %d, want 404", rec.Code)
	}
}

func TestThumbnailCacheAfterReindex(t *testing.T) {
	s := newTestServer(t)
	const path = "/api/thumbnail/1/256"
	// Two versions of one photo within a single second must have distinct
	// grid URLs as well as distinct conditional request validators.
	stamp := time.Date(2025, 1, 1, 0, 0, 0, 100, time.UTC)
	setVersion := func(at time.Time) {
		t.Helper()
		if _, err := s.db.Exec("UPDATE photos SET indexed_at = ? WHERE id = 1", at); err != nil {
			t.Fatal(err)
		}
	}
	setVersion(stamp)
	first := get(t, s, path).Header().Get("ETag")
	url := regexp.MustCompile(path + `[?]v=[0-9]+`)
	gridURL := func() string {
		return url.FindString(get(t, s, "/photos").Body.String())
	}
	before := gridURL()
	setVersion(stamp.Add(time.Millisecond))
	if after := gridURL(); before == "" || after == "" || after == before {
		t.Errorf("thumbnail URL before = %q, after = %q", before, after)
	}
	req := httptest.NewRequest(http.MethodGet, path, nil)
	req.Header.Set("If-None-Match", first)
	rec := httptest.NewRecorder()
	s.router.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK || rec.Header().Get("ETag") == first {
		t.Errorf("expected a fresh thumbnail, got status %d and ETag %q", rec.Code, rec.Header().Get("ETag"))
	}
}

// TestHTTPGrayFacetClickReturnsFilteredResults is the HTTP-level pin for the
// gray/grey classification bug: clicking the gray colour facet must filter,
// not silently return every photo.
func TestHTTPGrayFacetClickReturnsFilteredResults(t *testing.T) {
	s := newTestServer(t)

	all := get(t, s, "/photos")
	gray := get(t, s, "/photos?color=gray")
	if gray.Code != http.StatusOK {
		t.Fatalf("GET /photos?color=gray = %d, want 200", gray.Code)
	}

	// The gray-filtered page must show the Leica photo's camera but not the
	// Canon one (whose only colour is blue).
	body := gray.Body.String()
	if !strings.Contains(body, "Leica Camera AG") {
		t.Error("gray filter dropped the gray photo")
	}
	if strings.Count(body, "/api/thumbnail/") >= strings.Count(all.Body.String(), "/api/thumbnail/") {
		t.Error("gray filter returned at least as many photos as the unfiltered page — filter not applied")
	}
}

// TestHTTPZeroResultQueryRendersEmptyState covers a valid query that matches
// no photos: an unknown colour, and two values that each exist but never
// together (the fixture has no gray photo from 2024). The page is the normal
// 200 browse page with the empty state and the facet rail, so the user can
// navigate out; it is not a 404 or an error.
func TestHTTPZeroResultQueryRendersEmptyState(t *testing.T) {
	s := newTestServer(t)

	for _, q := range []string{"?color=purple", "?year=2024&color=gray"} {
		t.Run(q, func(t *testing.T) {
			rec := get(t, s, "/photos"+q)
			if rec.Code != http.StatusOK {
				t.Fatalf("GET /photos%s = %d, want 200; body: %s", q, rec.Code, rec.Body.String())
			}
			body := rec.Body.String()
			if !strings.Contains(body, "No photos found") {
				t.Error("zero-result page is missing the empty state")
			}
			if n := strings.Count(body, "/api/thumbnail/"); n != 0 {
				t.Errorf("zero-result page shows %d thumbnails, want 0", n)
			}
			if !strings.Contains(body, `class="inspector-panel"`) {
				t.Error("zero-result page dropped the facet rail")
			}
			if strings.Contains(body, "Internal server error") {
				t.Error("zero-result page contains an error message")
			}
		})
	}

	// From year=2024&color=gray the way out that keeps the colour is the gray
	// photo's year, 2023: a link to color=gray + year=2023 must be offered.
	body := get(t, s, "/photos?year=2024&color=gray").Body.String()
	offered := false
	for _, href := range regexp.MustCompile(`href="([^"]*)"`).FindAllStringSubmatch(body, -1) {
		if strings.Contains(href[1], "year=2023") && strings.Contains(href[1], "color=gray") {
			offered = true
		}
	}
	if !offered {
		t.Error("zero-result page does not link to color=gray&year=2023, the transition that has a photo")
	}
}

func TestHTTPAscendingDatePagination(t *testing.T) {
	s := newTestServer(t)
	first := get(t, s, "/photos?sort=date_taken&order=asc&limit=1").Body.String()
	if !strings.Contains(first, `href="/photo/2"`) {
		t.Fatal("expected the older photo on page one")
	}
	next := regexp.MustCompile(`href="([^"]+)" aria-label="Go to next page"`).FindStringSubmatch(first)
	if next == nil {
		t.Fatal("missing next page link")
	}
	second := get(t, s, html.UnescapeString(next[1])).Body.String()
	if !strings.Contains(second, `href="/photo/1"`) || !strings.Contains(second, `value="date_taken_asc" selected`) {
		t.Errorf("next page lost ascending date order: %s", next[1])
	}
}

func TestHTTPUnknownYear(t *testing.T) {
	s := newTestServer(t)
	testsupport.InsertPhotos(t, s.db, testsupport.NewPhoto().WithoutDate().Build())

	page := get(t, s, "/photos?camera_make=Canon&limit=1&offset=1").Body.String()
	if !strings.Contains(page, `href="/photos?limit=1" class="filter-chip"`) {
		t.Error("removing the camera filter should return to page one")
	}
	if !strings.Contains(page, `href="/photos?camera_make=Canon&amp;limit=1&amp;year=unknown"`) {
		t.Error("unknown year link should keep the camera and start at page one")
	}
	unknown := get(t, s, "/photos?camera_make=Canon&limit=1&year=unknown").Body.String()
	for _, want := range []string{`href="/photo/3"`, `class="inspector-panel"`, "Unknown date", "Remove Unknown filter"} {
		if !strings.Contains(unknown, want) {
			t.Errorf("undated photo page missing %q", want)
		}
	}
	if strings.Contains(unknown, "Jan 1, 0001") || strings.Contains(unknown, "Photos from -1") {
		t.Error("undated photo page shows a placeholder date")
	}
	detail := get(t, s, "/photo/3").Body.String()
	if !strings.Contains(detail, `href="/photos?year=unknown"`) || strings.Contains(detail, "January 1, 0001") {
		t.Error("undated photo detail should link to the unknown year filter")
	}
}
