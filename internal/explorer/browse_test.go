package explorer

import (
	"context"
	"fmt"
	"html"
	"net/http"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/adewale/olsen/internal/database"
	"github.com/adewale/olsen/internal/testsupport"
	"github.com/mattn/go-sqlite3"
)

func getHTML(t *testing.T, s *Server, path string) string {
	t.Helper()
	rec := get(t, s, path)
	if rec.Code != http.StatusOK {
		t.Fatalf("GET %s returned %d", path, rec.Code)
	}
	return rec.Body.String()
}

func captureHTML(t *testing.T, body, pattern string) string {
	t.Helper()
	found := regexp.MustCompile(pattern).FindStringSubmatch(body)
	if found == nil {
		t.Fatalf("missing HTML matching %q", pattern)
	}
	return html.UnescapeString(found[1])
}

func TestHTTPGridSnapshot(t *testing.T) {
	// Cover writes between COUNT and the grid, between grid and facets,
	// and between the camera and year facets.
	for _, beforeSelect := range []int{2, 3, 5} {
		t.Run(fmt.Sprintf("commit_before_select_%d", beforeSelect), func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "catalog.db")
			reader, err := database.Open(path)
			if err != nil {
				t.Fatal(err)
			}
			defer reader.Close()
			reader.SetMaxOpenConns(1)
			writer, err := database.Open(path)
			if err != nil {
				t.Fatal(err)
			}
			defer writer.Close()
			testsupport.InsertPhotos(t, writer, testsupport.NewPhoto().Build())
			second := testsupport.NewPhoto().Build()
			// SQL SELECTs in the unfiltered GET: COUNT, grid, camera, lens, year.
			// Use the driver's statement-prepare callback as a scheduling point only.
			// Every statement proceeds normally, on real SQLite WAL connections.
			conn, err := reader.Conn(context.Background())
			if err != nil {
				t.Fatal(err)
			}
			selects := 0
			var insertErr error
			err = conn.Raw(func(c any) error {
				c.(*sqlite3.SQLiteConn).RegisterAuthorizer(func(op int, _, _, _ string) int {
					if op == sqlite3.SQLITE_SELECT {
						selects++
						if selects == beforeSelect {
							insertErr = writer.InsertPhoto(second)
						}
					}
					return sqlite3.SQLITE_OK
				})
				return nil
			})
			if err != nil {
				t.Fatal(err)
			}
			if err = conn.Close(); err != nil {
				t.Fatal(err)
			}
			s := NewServer(reader, "localhost:0")
			body := getHTML(t, s, "/photos")
			if insertErr != nil || selects < beforeSelect {
				t.Fatalf("selects=%d insertErr=%v", selects, insertErr)
			}
			total := captureHTML(t, body, `class="photo-count"[^>]*>([0-9]+) photos`)
			grid := strings.Count(body, `class="photo-card"`)
			camera := captureHTML(t, body, `(?s)<span>Canon EOS R5</span>\s*</span>\s*<span class="facet-count">([0-9]+)</span>`)
			year := captureHTML(t, body, `(?s)<span>2024</span>\s*</span>\s*<span class="facet-count">([0-9]+)</span>`)
			if total != "1" || grid != 1 || camera != "1" || year != "1" {
				t.Fatalf("page crossed snapshots: total=%s grid=%d camera=%s year=%s, want all 1", total, grid, camera, year)
			}
			if inUse := reader.Stats().InUse; inUse != 0 {
				t.Fatalf("request left %d connections checked out", inUse)
			}
			if next := getHTML(t, s, "/photos"); strings.Count(next, `class="photo-card"`) != 2 {
				t.Fatal("next request did not observe committed photo")
			}
		})
	}
}

func TestHTTPFilterLinks(t *testing.T) {
	db, err := database.Open(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	testsupport.InsertPhotos(t, db,
		testsupport.NewPhoto().WithColourName("red").WithLens("Zoom").Build(),
		testsupport.NewPhoto().WithColourName("blue").WithLens("Prime").Build(),
		testsupport.NewPhoto().WithColourName("green").WithDateTaken(time.Date(1899, 6, 15, 12, 0, 0, 0, time.UTC)).Build())
	s := NewServer(db, "localhost:0")
	all := getHTML(t, s, "/photos")
	historic := captureHTML(t, all, `href="([^"]+)"[>\s]+<span class="facet-label">\s*<span>1899</span>\s*</span>\s*<span class="facet-count">1</span>`)
	if historic != "/photos?year=1899" {
		t.Fatalf("historic year link = %q", historic)
	}
	assertOnlyPhoto(t, s, historic, 3)

	for _, tc := range []struct{ path, remove, want string }{
		{"/photos?color=red&color=blue", "Red", "/photos?color=blue"},
		{"/photos?lens=Zoom&lens=Prime", "Zoom", "/photos?lens=Prime"},
	} {
		page := getHTML(t, s, tc.path)
		chip := captureHTML(t, page, `href="([^"]+)" class="filter-chip" title="Remove `+tc.remove+` filter"`)
		if chip != tc.want {
			t.Errorf("removing %s linked to %q, want %q", tc.remove, chip, tc.want)
		}
		// The selected value in the facet rail must have the same toggle as its chip.
		if got := strings.Count(page, `href="`+tc.want+`"`); got != 2 {
			t.Errorf("expected chip and facet links for %q, got %d", tc.want, got)
		}
		assertOnlyPhoto(t, s, chip, 2)
	}
}

func assertOnlyPhoto(t *testing.T, s *Server, path string, id int) {
	t.Helper()
	body := getHTML(t, s, path)
	if strings.Count(body, `class="photo-card"`) != 1 || !strings.Contains(body, fmt.Sprintf(`href="/photo/%d"`, id)) {
		t.Errorf("%s should show only photo %d", path, id)
	}
}

// Exercise the one-connection pool and follow links with punctuation through
// the actual router, so a directory cannot advertise a dead legacy route.
func TestHTTPBrowseDirectories(t *testing.T) {
	s := newTestServer(t)
	testsupport.InsertPhotos(t, s.db, testsupport.NewPhoto().WithCamera("A & B", "M+1").WithLens("A/B #2").Build())
	for _, tc := range []struct {
		path, param string
		id          int
	}{
		{"/cameras", "camera_make=A", 3},
		{"/dates", "year=2023", 2},
		{"/lenses", "lens=A", 3},
	} {
		page := getHTML(t, s, tc.path)
		link := captureHTML(t, page, `href="(/photos\?`+tc.param+`[^"]*)"`)
		assertOnlyPhoto(t, s, link, tc.id)
	}
}
