//go:build integration

package repository

import (
	"errors"
	"testing"
	"time"

	"zyad.cloud/internal/modules/social/domain"
)

func (f *postFixture) savedIDs(viewer string, after *domain.Cursor, limit int) []string {
	f.t.Helper()
	views, err := NewSaveRepository(f.db).ListSaved(f.ctx, viewer, after, limit)
	if err != nil {
		f.t.Fatal(err)
	}
	ids := make([]string, 0, len(views))
	for _, v := range views {
		ids = append(ids, v.ID)
	}
	return ids
}

func TestSaveIsIdempotentAndReportsInsert(t *testing.T) {
	f := newPostFixture(t)
	author, viewer := f.user("active"), f.user("active")
	post := f.seed(author, time.Now().UTC())
	r := NewSaveRepository(f.db)
	now := time.Now().UTC()
	for i, want := range []bool{true, false} {
		inserted, err := r.Save(f.ctx, viewer, post, now)
		if err != nil || inserted != want {
			t.Fatalf("save #%d = %v %v, want inserted=%v", i, inserted, err, want)
		}
	}
	if n := f.countRows(`SELECT count(*) FROM social_saves WHERE user_id = $1::uuid AND post_id = $2::uuid`, viewer, post); n != 1 {
		t.Fatalf("rows = %d, want 1", n)
	}
	got, err := f.repo.Get(f.ctx, post, viewer)
	if err != nil || !got.SavedByMe {
		t.Fatalf("saved_by_me = %v %v", got.SavedByMe, err)
	}
	for i := 0; i < 2; i++ {
		if err := r.Unsave(f.ctx, viewer, post); err != nil {
			t.Fatalf("unsave #%d: %v", i, err)
		}
	}
	if n := f.countRows(`SELECT count(*) FROM social_saves WHERE post_id = $1::uuid`, post); n != 0 {
		t.Fatalf("rows after unsave = %d", n)
	}
}

func TestSaveRejectsInvisiblePosts(t *testing.T) {
	f := newPostFixture(t)
	author, viewer, blockedAuthor, suspended := f.user("active"), f.user("active"), f.user("active"), f.user("suspended")
	r := NewSaveRepository(f.db)
	now := time.Now().UTC()
	byBlocked := f.seed(blockedAuthor, now)
	f.block(viewer, blockedAuthor)
	byBlocker := f.seed(author, now)
	f.block(author, viewer)
	deleted := f.seed(author, now)
	if _, err := f.db.Exec(f.ctx, `UPDATE social_posts SET deleted_at = now() WHERE id = $1::uuid`, deleted); err != nil {
		t.Fatal(err)
	}
	bySuspended := f.seed(suspended, now)
	for name, id := range map[string]string{"viewer blocked author": byBlocked, "author blocked viewer": byBlocker,
		"deleted": deleted, "suspended author": bySuspended, "unknown": "99999999-9999-4999-8999-999999999999"} {
		if _, err := r.Save(f.ctx, viewer, id, now); !errors.Is(err, domain.ErrPostNotFound) {
			t.Fatalf("save %s = %v, want ErrPostNotFound", name, err)
		}
		if err := r.Unsave(f.ctx, viewer, id); !errors.Is(err, domain.ErrPostNotFound) {
			t.Fatalf("unsave %s = %v, want ErrPostNotFound", name, err)
		}
	}
}

func TestSavedListHidesDeletedBlockedButNotMuted(t *testing.T) {
	f := newPostFixture(t)
	a, b, c, viewer := f.user("active"), f.user("active"), f.user("active"), f.user("active")
	r := NewSaveRepository(f.db)
	now := time.Now().UTC()
	pa, pb, pc := f.seed(a, now), f.seed(b, now), f.seed(c, now)
	for _, id := range []string{pa, pb, pc} {
		if _, err := r.Save(f.ctx, viewer, id, now); err != nil {
			t.Fatal(err)
		}
	}
	if got := f.savedIDs(viewer, nil, 10); len(got) != 3 {
		t.Fatalf("saved = %v, want 3", got)
	}
	// Author deletes -> gone.
	if err := f.repo.SoftDelete(f.ctx, pa, a, now); err != nil {
		t.Fatal(err)
	}
	// Author blocks the saver -> gone.
	f.block(b, viewer)
	// Mute does not filter saved.
	if _, err := f.db.Exec(f.ctx, `INSERT INTO social_mutes (muter_user_id, muted_user_id) VALUES ($1::uuid, $2::uuid)`, viewer, c); err != nil {
		t.Fatal(err)
	}
	got := f.savedIDs(viewer, nil, 10)
	if len(got) != 1 || got[0] != pc {
		t.Fatalf("saved = %v, want only %s", got, pc)
	}
}

func TestSavedListKeysetOnSaveTime(t *testing.T) {
	f := newPostFixture(t)
	author, viewer := f.user("active"), f.user("active")
	r := NewSaveRepository(f.db)
	base := time.Now().UTC().Truncate(time.Microsecond)
	var want []string // newest save first
	for i := 0; i < 10; i++ {
		// Post order is the reverse of save order, so the list cannot be sorting by post time.
		p := f.seed(author, base.Add(-time.Duration(i)*time.Hour))
		if _, err := r.Save(f.ctx, viewer, p, base.Add(time.Duration(i)*time.Second)); err != nil {
			t.Fatal(err)
		}
		want = append([]string{p}, want...)
	}
	// Two saves at the exact same instant must still page without gaps/duplicates.
	var after *domain.Cursor
	var all []string
	sizes := []int{}
	for page := 0; page < 5; page++ {
		views, err := r.ListSaved(f.ctx, viewer, after, 4)
		if err != nil {
			t.Fatal(err)
		}
		if len(views) == 0 {
			break
		}
		sizes = append(sizes, len(views))
		for _, v := range views {
			if v.SavedAt == nil {
				t.Fatal("SavedAt not set")
			}
			all = append(all, v.ID)
		}
		last := views[len(views)-1]
		after = &domain.Cursor{At: *last.SavedAt, ID: last.ID}
	}
	if len(sizes) != 3 || sizes[0] != 4 || sizes[1] != 4 || sizes[2] != 2 {
		t.Fatalf("page sizes = %v, want 4/4/2", sizes)
	}
	for i := range want {
		if all[i] != want[i] {
			t.Fatalf("order mismatch at %d: %v vs %v", i, all, want)
		}
	}
}
