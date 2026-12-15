package service

import (
	"bytes"
	"context"
	"errors"
	"log/slog"
	"strings"
	"testing"
	"time"

	"zyad.cloud/internal/modules/social/domain"
	"zyad.cloud/internal/modules/social/repository"
	"zyad.cloud/internal/platform/storage"
)

const (
	feedUser  = "11111111-1111-4111-8111-111111111111"
	feedMedia = "22222222-2222-4222-8222-222222222222"
	feedPost  = "33333333-3333-4333-8333-333333333333"
)

type fakePostStore struct {
	creates          []repository.CreatePostInput
	views            map[string]domain.PostView
	createErr        error
	feedLimit        int
	feedAfter        *domain.Cursor
	feedScope        domain.FeedScope
	mineLimit        int
	deleted          []string
	deleteTime       time.Time
	nextID           int
	pageDeletes      [][3]string
	pageDeleteManage bool
	edits            []repository.EditPostInput
	reels            []domain.PostView
	reelLimit        int
	reelAfter        *domain.Cursor
}

func (f *fakePostStore) Create(_ context.Context, in repository.CreatePostInput) (domain.Post, error) {
	f.creates = append(f.creates, in)
	if f.createErr != nil {
		return domain.Post{}, f.createErr
	}
	f.nextID++
	id := feedPost[:len(feedPost)-1] + string(rune('0'+f.nextID))
	status := domain.PostPublished
	if len(in.MediaIDs) > 0 {
		status = domain.PostProcessing
	}
	p := domain.Post{ID: id, AuthorUserID: in.AuthorID, Body: in.Body, Status: status, CreatedAt: in.Now}
	f.views[id] = domain.PostView{Post: p, Author: domain.AuthorView{ID: in.AuthorID, Name: "Ani"}, IsMine: true, Photos: []domain.PhotoView{}}
	return p, nil
}

func (f *fakePostStore) ListFeed(_ context.Context, _ string, scope domain.FeedScope, after *domain.Cursor, limit int) ([]domain.PostView, error) {
	f.feedLimit, f.feedAfter, f.feedScope = limit, after, scope
	return nil, nil
}

func (f *fakePostStore) ListByAuthor(_ context.Context, _ string, _ *domain.Cursor, limit int) ([]domain.PostView, error) {
	f.mineLimit = limit
	return nil, nil
}

func (f *fakePostStore) Get(_ context.Context, postID, _ string) (domain.PostView, error) {
	v, ok := f.views[postID]
	if !ok {
		return domain.PostView{}, domain.ErrPostNotFound
	}
	return v, nil
}

func (f *fakePostStore) SoftDelete(_ context.Context, postID, _ string, now time.Time) error {
	if _, ok := f.views[postID]; !ok {
		return domain.ErrPostNotFound
	}
	f.deleted = append(f.deleted, postID)
	f.deleteTime = now
	delete(f.views, postID)
	return nil
}

func (f *fakePostStore) SoftDeletePagePost(_ context.Context, postID, orgID, actorID string, canManage bool, now time.Time) error {
	f.pageDeletes = append(f.pageDeletes, [3]string{postID, orgID, actorID})
	f.pageDeleteManage = canManage
	return nil
}

type fakeMediaStore struct {
	userBytes, totalBytes int64
	quotaLimit            *int64
	uploads               []domain.MediaObject
}

func (f *fakeMediaStore) UserQuotaLimit(context.Context, string) (*int64, error) {
	return f.quotaLimit, nil
}

func (f *fakeMediaStore) CreateUpload(_ context.Context, m domain.MediaObject) error {
	f.uploads = append(f.uploads, m)
	return nil
}

func (f *fakeMediaStore) UserQuotaBytes(context.Context, string) (int64, error) {
	return f.userBytes, nil
}
func (f *fakeMediaStore) TotalBytes(context.Context) (int64, error) { return f.totalBytes, nil }

type fakePresigner struct {
	key, contentType string
	size             int64
}

func (f *fakePresigner) PresignPut(_ context.Context, key, contentType string, size int64) (storage.PresignedResult, error) {
	f.key, f.contentType, f.size = key, contentType, size
	return storage.PresignedResult{
		URL: "https://s3.test/bucket/" + key + "?X-Amz-Signature=x", Method: "PUT",
		Headers: map[string]string{"Content-Type": contentType}, ExpiresAt: time.Date(2026, 11, 30, 10, 15, 0, 0, time.UTC),
	}, nil
}

func (f *fakePresigner) PresignGet(context.Context, string) (storage.PresignedResult, error) {
	return storage.PresignedResult{}, errors.New("unused")
}

type fakeSigner struct{}

func (fakeSigner) SignURL(key string, _ time.Time) string {
	if key == "" {
		return ""
	}
	return "https://m.test/v/dev/" + key + "?e=1&s=x"
}

type fakeIdem struct {
	keys map[string]string
	err  error
}

func (f *fakeIdem) Lookup(_ context.Context, key string) (string, error) {
	if f.err != nil {
		return "", f.err
	}
	return f.keys[key], nil
}

func (f *fakeIdem) Remember(_ context.Context, key, postID string, _ time.Duration) (string, error) {
	if f.err != nil {
		return "", f.err
	}
	if existing, ok := f.keys[key]; ok {
		return existing, nil
	}
	f.keys[key] = postID
	return "", nil
}

var feedNow = time.Date(2026, 11, 30, 10, 0, 0, 0, time.FixedZone("WIB", 7*3600))

type feedFixture struct {
	svc    *FeedService
	posts  *fakePostStore
	media  *fakeMediaStore
	pre    *fakePresigner
	idem   *fakeIdem
	logBuf *bytes.Buffer
}

func newFeedFixture() feedFixture {
	f := feedFixture{
		posts:  &fakePostStore{views: map[string]domain.PostView{}},
		media:  &fakeMediaStore{},
		pre:    &fakePresigner{},
		idem:   &fakeIdem{keys: map[string]string{}},
		logBuf: &bytes.Buffer{},
	}
	f.svc = NewFeedService(f.posts, f.media, f.pre, fakeSigner{}, f.idem,
		FeedLimits{UserQuotaBytes: 1 << 30, TotalCapBytes: 10 << 30}, func() time.Time { return feedNow })
	f.svc.log = slog.New(slog.NewTextHandler(f.logBuf, nil))
	f.svc.newID = func() string { return feedMedia }
	return f
}

func TestCreateUploadQuotaExceeded(t *testing.T) {
	f := newFeedFixture()
	f.media.userBytes = 1<<30 - 1<<20
	_, err := f.svc.CreateUpload(context.Background(), feedUser, "image/jpeg", 2<<20)
	if !errors.Is(err, domain.ErrMediaQuotaExceeded) {
		t.Fatalf("err = %v, want ErrMediaQuotaExceeded", err)
	}
	if len(f.media.uploads) != 0 || f.pre.key != "" {
		t.Fatalf("nothing must be created: uploads=%v presign=%q", f.media.uploads, f.pre.key)
	}
}

func TestCreateUploadPerUserQuotaOverride(t *testing.T) {
	ctx := context.Background()
	// A lower override than the 1 GiB default blocks an upload the default would allow.
	f := newFeedFixture()
	low := int64(1 << 20)
	f.media.quotaLimit = &low
	if _, err := f.svc.CreateUpload(ctx, feedUser, "image/jpeg", 2<<20); !errors.Is(err, domain.ErrMediaQuotaExceeded) {
		t.Fatalf("low override: err = %v, want ErrMediaQuotaExceeded", err)
	}
	// A higher override allows an upload past the default.
	f = newFeedFixture()
	high := int64(4 << 30)
	f.media.quotaLimit, f.media.userBytes = &high, 2<<30
	if _, err := f.svc.CreateUpload(ctx, feedUser, "image/jpeg", 2<<20); err != nil {
		t.Fatalf("high override: %v", err)
	}
	// Zero blocks everything; nil falls back to the default.
	f = newFeedFixture()
	zero := int64(0)
	f.media.quotaLimit = &zero
	if _, err := f.svc.CreateUpload(ctx, feedUser, "image/jpeg", 1); !errors.Is(err, domain.ErrMediaQuotaExceeded) {
		t.Fatalf("zero override: err = %v", err)
	}
	f = newFeedFixture()
	if _, err := f.svc.CreateUpload(ctx, feedUser, "image/jpeg", 2<<20); err != nil {
		t.Fatalf("default: %v", err)
	}
}

func TestCreateUploadStorageFull(t *testing.T) {
	f := newFeedFixture()
	f.media.totalBytes = 10 << 30
	_, err := f.svc.CreateUpload(context.Background(), feedUser, "image/png", 1<<20)
	if !errors.Is(err, domain.ErrMediaStorageFull) {
		t.Fatalf("err = %v, want ErrMediaStorageFull", err)
	}
}

func TestCreateUploadWarnsNearCap(t *testing.T) {
	f := newFeedFixture()
	f.media.totalBytes = 8 << 30 // 80%
	if _, err := f.svc.CreateUpload(context.Background(), feedUser, "image/webp", 1<<20); err != nil {
		t.Fatal(err)
	}
	if out := f.logBuf.String(); !strings.Contains(out, "level=WARN") || !strings.Contains(out, "social media storage") {
		t.Fatalf("want warn log, got %q", out)
	}

	g := newFeedFixture()
	g.media.totalBytes = 7 << 30
	if _, err := g.svc.CreateUpload(context.Background(), feedUser, "image/webp", 1<<20); err != nil {
		t.Fatal(err)
	}
	if g.logBuf.Len() != 0 {
		t.Fatalf("no warn below 80%%, got %q", g.logBuf.String())
	}
}

func TestCreateUploadPresignsSourceKey(t *testing.T) {
	f := newFeedFixture()
	ticket, err := f.svc.CreateUpload(context.Background(), feedUser, "image/jpeg", 3<<20)
	if err != nil {
		t.Fatal(err)
	}
	wantKey := "upload/2026/11/" + feedMedia + ".jpg"
	if f.pre.key != wantKey || f.pre.contentType != "image/jpeg" || f.pre.size != 3<<20 {
		t.Fatalf("presign = %q %q %d", f.pre.key, f.pre.contentType, f.pre.size)
	}
	if len(f.media.uploads) != 1 {
		t.Fatalf("uploads = %d", len(f.media.uploads))
	}
	m := f.media.uploads[0]
	if m.ID != feedMedia || m.OwnerUserID != feedUser || m.SourceKey == nil || *m.SourceKey != wantKey ||
		m.ContentType == nil || *m.ContentType != "image/jpeg" || m.DeclaredBytes == nil || *m.DeclaredBytes != 3<<20 {
		t.Fatalf("upload row = %+v", m)
	}
	if ticket.MediaID != feedMedia || ticket.Method != "PUT" || ticket.Headers["Content-Type"] != "image/jpeg" ||
		!strings.Contains(ticket.URL, wantKey) || ticket.ExpiresAt.IsZero() {
		t.Fatalf("ticket = %+v", ticket)
	}
}

func TestCreateUploadRejectsTypeAndSize(t *testing.T) {
	f := newFeedFixture()
	if _, err := f.svc.CreateUpload(context.Background(), feedUser, "image/gif", 10); !errors.Is(err, domain.ErrUnsupportedMediaType) {
		t.Fatalf("gif err = %v", err)
	}
	if _, err := f.svc.CreateUpload(context.Background(), feedUser, "image/png", 10<<20+1); !errors.Is(err, domain.ErrMediaTooLarge) {
		t.Fatalf("size err = %v", err)
	}
}

func TestCreatePostIdempotent(t *testing.T) {
	f := newFeedFixture()
	first, created, err := f.svc.CreatePost(context.Background(), feedUser, "  halo  ", nil, "key-1")
	if err != nil || !created {
		t.Fatalf("first: created=%v err=%v", created, err)
	}
	if first.Body != "halo" || first.Status != domain.PostPublished {
		t.Fatalf("first = %+v", first)
	}
	second, created, err := f.svc.CreatePost(context.Background(), feedUser, "  halo  ", nil, "key-1")
	if err != nil || created {
		t.Fatalf("second: created=%v err=%v", created, err)
	}
	if second.ID != first.ID {
		t.Fatalf("second id %s != first %s", second.ID, first.ID)
	}
	if len(f.posts.creates) != 1 {
		t.Fatalf("repo Create called %d times", len(f.posts.creates))
	}
	if _, ok := f.idem.keys["idem:social:post:"+feedUser+":key-1"]; !ok {
		t.Fatalf("idempotency key not stored: %v", f.idem.keys)
	}
	if !f.posts.creates[0].Now.Equal(feedNow) || f.posts.creates[0].Now.Location() != time.UTC {
		t.Fatalf("Now must be UTC clock: %v", f.posts.creates[0].Now)
	}
}

func TestCreatePostWithoutRedisStillCreates(t *testing.T) {
	f := newFeedFixture()
	f.idem.err = errors.New("redis down")
	for i := 0; i < 2; i++ {
		if _, created, err := f.svc.CreatePost(context.Background(), feedUser, "halo", nil, "key-1"); err != nil || !created {
			t.Fatalf("round %d: created=%v err=%v", i, created, err)
		}
	}
	if n := strings.Count(f.logBuf.String(), "idempotency"); n != 1 {
		t.Fatalf("want one idempotency log line, got %d: %q", n, f.logBuf.String())
	}
}

func TestCreatePostValidation(t *testing.T) {
	f := newFeedFixture()
	five := []string{feedMedia, feedMedia, feedMedia, feedMedia, feedMedia}
	cases := []struct {
		body  string
		media []string
		want  error
	}{
		{"   ", nil, domain.ErrPostEmpty},
		{strings.Repeat("a", 2001), nil, domain.ErrPostBodyTooLong},
		{"x", five, domain.ErrTooManyPhotos},
		{"x", []string{"not-a-uuid"}, domain.ErrMediaInvalid},
		{"x", []string{feedMedia, feedMedia}, domain.ErrMediaInvalid},
	}
	for _, tc := range cases {
		if _, _, err := f.svc.CreatePost(context.Background(), feedUser, tc.body, tc.media, ""); !errors.Is(err, tc.want) {
			t.Fatalf("body %q media %v: err = %v, want %v", tc.body[:1], tc.media, err, tc.want)
		}
	}
	if len(f.posts.creates) != 0 {
		t.Fatalf("invalid input reached repo: %d", len(f.posts.creates))
	}
}

func TestPostDTOSignsPhotosAndSkipsUnsigned(t *testing.T) {
	f := newFeedFixture()
	published := feedNow.Add(-time.Hour)
	f.posts.views[feedPost] = domain.PostView{
		Post:      domain.Post{ID: feedPost, AuthorUserID: feedUser, Status: domain.PostPublished, PublishedAt: &published},
		Author:    domain.AuthorView{ID: feedUser, Name: "Ani"},
		SavedByMe: true,
		Photos: []domain.PhotoView{
			{ID: "p1", Width: 1080, Height: 810, LargeKey: "photo/2026/11/p1_1080.webp", ThumbKey: "photo/2026/11/p1_320.webp"},
			{ID: "p2", LargeKey: "", ThumbKey: "photo/2026/11/p2_320.webp"},
		},
	}
	got, err := f.svc.Get(context.Background(), feedUser, feedPost)
	if err != nil {
		t.Fatal(err)
	}
	if !got.SavedByMe {
		t.Fatal("SavedByMe not mapped to PostDTO")
	}
	if len(got.Photos) != 1 {
		t.Fatalf("photos = %+v", got.Photos)
	}
	p := got.Photos[0]
	if p.ID != "p1" || p.Width != 1080 || p.Height != 810 ||
		p.URL != "https://m.test/v/dev/photo/2026/11/p1_1080.webp?e=1&s=x" ||
		p.ThumbURL != "https://m.test/v/dev/photo/2026/11/p1_320.webp?e=1&s=x" {
		t.Fatalf("photo = %+v", p)
	}
}

func TestFeedScopeAndLimit(t *testing.T) {
	f := newFeedFixture()
	if _, err := f.svc.Feed(context.Background(), feedUser, "bogus", "", 20); !errors.Is(err, domain.ErrFeedScopeUnsupported) {
		t.Fatalf("bogus err = %v", err)
	}
	for scope, want := range map[string]domain.FeedScope{"": domain.ScopeGlobal, "global": domain.ScopeGlobal, "following": domain.ScopeFollowing, "region": domain.ScopeRegion} {
		if _, err := f.svc.Feed(context.Background(), feedUser, scope, "", 20); err != nil {
			t.Fatalf("scope %q: %v", scope, err)
		}
		if f.posts.feedScope != want {
			t.Fatalf("scope %q passed %q; want %q", scope, f.posts.feedScope, want)
		}
	}
	if _, err := f.svc.Feed(context.Background(), feedUser, "global", "%%%", 20); !errors.Is(err, domain.ErrCursorInvalid) {
		t.Fatalf("cursor err = %v", err)
	}
	// The store is asked for one extra row to detect the next page.
	for _, tc := range []struct{ in, want int }{{0, 20}, {-3, 20}, {80, 50}, {7, 7}} {
		if _, err := f.svc.Feed(context.Background(), feedUser, "", "", tc.in); err != nil {
			t.Fatal(err)
		}
		if f.posts.feedLimit != tc.want+1 {
			t.Fatalf("limit %d → store %d, want %d", tc.in, f.posts.feedLimit, tc.want+1)
		}
		if _, err := f.svc.Mine(context.Background(), feedUser, "", tc.in); err != nil {
			t.Fatal(err)
		}
		if f.posts.mineLimit != tc.want+1 {
			t.Fatalf("mine limit %d → store %d, want %d", tc.in, f.posts.mineLimit, tc.want+1)
		}
	}
}

type pagedPostStore struct {
	fakePostStore
	rows []domain.PostView
}

func (p *pagedPostStore) ListFeed(_ context.Context, _ string, _ domain.FeedScope, _ *domain.Cursor, limit int) ([]domain.PostView, error) {
	if limit > len(p.rows) {
		limit = len(p.rows)
	}
	return p.rows[:limit], nil
}

func TestFeedNextCursor(t *testing.T) {
	at := time.Date(2026, 11, 30, 1, 0, 0, 0, time.UTC)
	rows := []domain.PostView{}
	for i, id := range []string{"33333333-3333-4333-8333-333333333331", "33333333-3333-4333-8333-333333333332", "33333333-3333-4333-8333-333333333333"} {
		pub := at.Add(-time.Duration(i) * time.Minute)
		rows = append(rows, domain.PostView{Post: domain.Post{ID: id, Status: domain.PostPublished, PublishedAt: &pub}})
	}
	store := &pagedPostStore{rows: rows}
	svc := NewFeedService(store, &fakeMediaStore{}, &fakePresigner{}, fakeSigner{}, nil, FeedLimits{}, func() time.Time { return feedNow })
	page, err := svc.Feed(context.Background(), feedUser, "global", "", 2)
	if err != nil {
		t.Fatal(err)
	}
	if len(page.Items) != 2 || page.NextCursor == "" {
		t.Fatalf("page = %d items, cursor %q", len(page.Items), page.NextCursor)
	}
	cur, err := domain.DecodeCursor(page.NextCursor)
	if err != nil || cur.ID != rows[1].ID || !cur.At.Equal(*rows[1].PublishedAt) {
		t.Fatalf("cursor = %+v err=%v", cur, err)
	}
	last, err := svc.Feed(context.Background(), feedUser, "global", "", 5)
	if err != nil || len(last.Items) != 3 || last.NextCursor != "" {
		t.Fatalf("last page = %+v err=%v", last, err)
	}
}

func TestDeletePost(t *testing.T) {
	f := newFeedFixture()
	f.posts.views[feedPost] = domain.PostView{Post: domain.Post{ID: feedPost, AuthorUserID: feedUser}}
	if err := f.svc.Delete(context.Background(), feedUser, feedPost); err != nil {
		t.Fatal(err)
	}
	if len(f.posts.deleted) != 1 || f.posts.deleteTime.Location() != time.UTC {
		t.Fatalf("deleted = %v at %v", f.posts.deleted, f.posts.deleteTime)
	}
	if err := f.svc.Delete(context.Background(), feedUser, feedPost); !errors.Is(err, domain.ErrPostNotFound) {
		t.Fatalf("second delete err = %v", err)
	}
}

func TestCreateUploadTicketSignsContentLength(t *testing.T) {
	f := newFeedFixture()
	provider, err := storage.NewS3Provider(storage.S3Config{
		Endpoint: "https://s3.example.test", Bucket: "b", AccessKey: "key", SecretKey: "secret",
		UsePathStyle: true, SignContentLength: true,
	})
	if err != nil {
		t.Fatal(err)
	}
	f.svc.presigner = provider
	ticket, err := f.svc.CreateUpload(context.Background(), feedUser, "image/jpeg", 4321)
	if err != nil {
		t.Fatal(err)
	}
	if ticket.Headers["Content-Length"] != "4321" || ticket.Headers["Content-Type"] != "image/jpeg" ||
		!strings.Contains(ticket.URL, "content-length") {
		t.Fatalf("ticket = %+v", ticket)
	}
}
