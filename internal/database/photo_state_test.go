package database

import (
	"errors"
	"testing"

	"github.com/adewale/olsen/internal/testsupport"
	"github.com/adewale/olsen/pkg/models"
)

func TestIndexedPhotoRejectsStaleWrites(t *testing.T) {
	db, err := Open(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	path := "photo.jpg"
	ctx := t.Context()
	winner := testsupport.NewPhoto().WithPath(path).WithHash("current").WithThumbnail(models.ThumbnailTiny).Build()
	stale := testsupport.NewPhoto().WithPath(path).WithHash("stale").Build()
	read := func() PhotoState {
		t.Helper()
		s, err := db.GetPhotoState(ctx, path)
		if err != nil {
			t.Fatal(err)
		}
		return s
	}
	reject := func(seen PhotoState) {
		t.Helper()
		before := read()
		if err := db.SaveIndexedPhoto(ctx, stale, seen, PreviewFileSize); !errors.Is(err, ErrPhotoChanged) {
			t.Fatalf("stale write returned %v", err)
		}
		if after := read(); after != before || !after.HasThumbnail || after.PreviewStatus != PreviewReady {
			t.Fatalf("stale write changed catalog: before %+v, after %+v", before, after)
		}
	}

	absent := read()
	if err := db.SaveIndexedPhoto(ctx, winner, absent, ""); err != nil {
		t.Fatal(err)
	}
	reject(absent) // A concurrent insertion.

	initial := read()
	if err := db.DeletePhoto(path); err != nil {
		t.Fatal(err)
	}
	if err := db.InsertPhoto(winner); err != nil {
		t.Fatal(err)
	}
	reject(initial) // Same path, revision and hash but a different ID.

	for _, legacy := range []bool{false, true} {
		seen := read()
		// Even a same-hash update (e.g. a decoder upgrade) supersedes an old attempt.
		if legacy {
			err = db.SavePhoto(ctx, winner, true)
		} else {
			err = db.SaveIndexedPhoto(ctx, winner, seen, "")
		}
		if err != nil {
			t.Fatal(err)
		}
		if current := read(); current.Revision != seen.Revision+1 || current.ID != seen.ID {
			t.Fatalf("expected in-place update, before %+v, after %+v", seen, current)
		}
		reject(seen)
	}
}
