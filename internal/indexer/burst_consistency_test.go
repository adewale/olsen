package indexer

import (
	"math/rand"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"github.com/mattn/go-sqlite3"

	"github.com/adewale/olsen/internal/database"
	"github.com/adewale/olsen/internal/testsupport"
	"github.com/adewale/olsen/pkg/models"
)

func TestBurstInvalidationAndStalePublication(t *testing.T) {
	path := filepath.Join(t.TempDir(), "catalog.db")
	open := func() *database.DB {
		db, err := database.Open(path)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { db.Close() })
		return db
	}
	a, b := open(), open()
	first, second := NewBurstDetector(a), NewBurstDetector(b)
	var photos [3]*models.PhotoMetadata
	for i := range photos {
		photos[i] = testsupport.NewPhoto().WithDateTaken(time.Unix(1700000000+int64(i), 0).UTC()).Build()
		if err := a.InsertPhoto(photos[i]); err != nil {
			t.Fatal(err)
		}
	}
	stale, err := first.DetectBursts()
	if err != nil || len(stale) != 1 {
		t.Fatal(stale, err)
	}
	if err = first.SaveBursts(stale); err != nil {
		t.Fatal(err)
	}

	check := func(groups, members int) {
		t.Helper()
		n, m, err := first.GetBurstStats()
		if err != nil || n != groups || m != members {
			t.Fatalf("groups=%d, members=%d, err=%v", n, m, err)
		}
		var leftover int
		err = a.QueryRow(`SELECT COUNT(*) FROM photos WHERE burst_group_id IS NULL AND
			(burst_sequence IS NOT NULL OR burst_count IS NOT NULL OR is_burst_representative)`).Scan(&leftover)
		if err != nil || leftover != 0 {
			t.Fatalf("stray membership fields: %d, %v", leftover, err)
		}
	}
	middle := photos[1]
	middle.ISO++
	if err = b.SavePhoto(t.Context(), middle, true); err != nil {
		t.Fatal(err)
	}
	check(1, 3)
	model := middle.CameraModel
	middle.CameraModel = "Different"
	if err = b.SavePhoto(t.Context(), middle, true); err != nil {
		t.Fatal(err)
	}
	check(0, 0)
	if count, err := second.Analyze(); err != nil || count != 0 {
		t.Fatal(count, err)
	}
	if err = first.SaveBursts(stale); err == nil {
		t.Fatal("restored an obsolete group")
	}
	check(0, 0)
	middle.CameraModel = model
	if err = b.SavePhoto(t.Context(), middle, true); err != nil {
		t.Fatal(err)
	}
	if count, err := second.Analyze(); err != nil || count != 1 {
		t.Fatal(count, err)
	}
	if err = first.SaveBursts(nil); err == nil {
		t.Fatal("stale empty batch replaced a newer analysis")
	}
	check(1, 3)
	if err = b.DeletePhoto(photos[0].FilePath); err != nil {
		t.Fatal(err)
	}
	check(0, 0)
}

// Commit a camera edit after detection but before Analyze's first write.
// A stale WAL reader must restart detection, including the now-empty result.
func TestAnalyzeRetriesConcurrentEdit(t *testing.T) {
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
	for i := range 3 {
		p := testsupport.NewPhoto().WithDateTaken(time.Unix(1700000000+int64(i), 0).UTC()).Build()
		if err := writer.InsertPhoto(p); err != nil {
			t.Fatal(err)
		}
	}
	conn, err := reader.Conn(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	var edited bool
	var writeErr error
	err = conn.Raw(func(c any) error {
		c.(*sqlite3.SQLiteConn).RegisterAuthorizer(func(op int, table, col, _ string) int {
			if !edited && op == sqlite3.SQLITE_UPDATE && table == "photos" && col == "burst_group_id" {
				edited = true
				_, writeErr = writer.Exec("UPDATE photos SET camera_model='Changed' WHERE id=2")
			}
			return sqlite3.SQLITE_OK
		})
		return nil
	})
	conn.Close()
	if err != nil {
		t.Fatal(err)
	}
	bd := NewBurstDetector(reader)
	count, err := bd.Analyze()
	if !edited || writeErr != nil || err != nil || count != 0 {
		t.Fatalf("edited=%v write=%v analyze=%v groups=%d", edited, writeErr, err, count)
	}
	if n, m, err := bd.GetBurstStats(); err != nil || n != 0 || m != 0 {
		t.Fatalf("stale groups=%d, members=%d, err=%v", n, m, err)
	}
}

// With a constant focal length the answer is the union of independent runs
// for each camera. Build that oracle in one pass, splitting only on time gaps.
func checkBurstInterleaving(t *testing.T, steps []byte) {
	t.Helper()
	if len(steps) > 128 {
		steps = steps[:128]
	}
	var runs [4][]int
	var last [4]time.Time
	var want [][]int
	flush := func(camera int) {
		if len(runs[camera]) >= 3 {
			want = append(want, runs[camera])
		}
		runs[camera] = nil
	}
	now := time.Unix(1700000000, 0)
	var photos []Photo
	for i, step := range steps {
		camera := int(step % 4)
		now = now.Add(time.Duration(step>>2%4) * time.Second)
		photos = append(photos, Photo{ID: i + 1, DateTaken: now, CameraMake: []string{"A", "B"}[camera/2], CameraModel: []string{"X", "Y"}[camera%2], FocalLength: 50})
		if now.Sub(last[camera]) > 2*time.Second {
			flush(camera)
		}
		runs[camera] = append(runs[camera], i+1)
		last[camera] = now
	}
	for camera := range runs {
		flush(camera)
	}
	slices.SortFunc(want, func(a, b []int) int { return a[0] - b[0] })
	got := NewBurstDetector(nil).findBurstSequences(photos)
	if !slices.EqualFunc(got, want, slices.Equal[[]int]) {
		t.Fatalf("steps=%v, got %v, want %v", steps, got, want)
	}
}

func TestBurstInterleavingProperty(t *testing.T) {
	// All tied timestamp orderings from the Interleaved model.
	for bits := range 8 {
		var steps []byte
		for i := range 3 {
			first := byte(bits >> i & 1)
			steps = append(steps, 4+first, 1-first)
		}
		checkBurstInterleaving(t, steps)
	}
	r := rand.New(rand.NewSource(41))
	for range 512 {
		steps := make([]byte, 1+r.Intn(128))
		for i := range steps {
			steps[i] = byte(r.Intn(16))
		}
		checkBurstInterleaving(t, steps)
	}
}

func FuzzBurstInterleaving(f *testing.F) {
	f.Add([]byte{4, 5, 4, 5, 4, 5})
	f.Add([]byte{0, 2, 0, 2, 0, 2, 12, 0, 0})
	f.Fuzz(checkBurstInterleaving)
}
