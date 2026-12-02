package service

import (
	"context"
	"errors"
	"io"
	"strings"
	"testing"
	"time"

	"zyad.cloud/internal/modules/social/domain"
	"zyad.cloud/internal/platform/storage"
)

const (
	modActor  = "11111111-1111-4111-8111-111111111111"
	modTarget = "22222222-2222-4222-8222-222222222222"
)

type fakeModStore struct {
	filter    domain.QueueFilter
	items     []domain.QueueItem
	media     domain.MediaObject
	calls     []string
	gotReason string
	gotScope  string
	gotUntil  *time.Time
	gotRemove bool

	// Task 6.
	active, quarantineBytes int64
	override                *int64
	qitems                  []domain.QuarantineItem
	qfilter                 domain.QuarantineFilter
}

func (f *fakeModStore) ListQueue(_ context.Context, q domain.QueueFilter) ([]domain.QueueItem, error) {
	f.filter = q
	return f.items, nil
}
func (f *fakeModStore) GetTarget(_ context.Context, typ, id string) (domain.TargetDetail, error) {
	f.calls = append(f.calls, "target:"+typ)
	return domain.TargetDetail{}, nil
}
func (f *fakeModStore) Summary(context.Context) (domain.ModerationSummary, error) {
	return domain.ModerationSummary{}, nil
}
func (f *fakeModStore) SetPostState(_ context.Context, _, _, reason string, remove bool, _ time.Time) error {
	f.calls, f.gotReason, f.gotRemove = append(f.calls, "post"), reason, remove
	return nil
}
func (f *fakeModStore) SetCommentState(_ context.Context, _, _, reason string, remove bool, scope string, _ time.Time) error {
	f.calls, f.gotReason, f.gotRemove, f.gotScope = append(f.calls, "comment"), reason, remove, scope
	return nil
}
func (f *fakeModStore) Suspend(_ context.Context, _, _, _ string, until *time.Time, _ time.Time) error {
	f.calls, f.gotUntil = append(f.calls, "suspend"), until
	return nil
}
func (f *fakeModStore) Unsuspend(context.Context, string, string, string, time.Time) error {
	f.calls = append(f.calls, "unsuspend")
	return nil
}
func (f *fakeModStore) DismissReport(context.Context, string, string, string, time.Time) error {
	f.calls = append(f.calls, "dismiss")
	return nil
}
func (f *fakeModStore) StorageUsage(context.Context) (int64, int64, error) {
	return f.active, f.quarantineBytes, nil
}
func (f *fakeModStore) UserQuotaOverride(context.Context, string) (*int64, error) {
	return f.override, nil
}
func (f *fakeModStore) SetUserQuota(context.Context, string, string, string, *int64, time.Time) error {
	f.calls = append(f.calls, "quota")
	return nil
}
func (f *fakeModStore) ListQuarantine(_ context.Context, q domain.QuarantineFilter) ([]domain.QuarantineItem, error) {
	f.qfilter = q
	return f.qitems, nil
}
func (f *fakeModStore) PurgePost(_ context.Context, _, _, reason string, _ time.Time) (domain.PurgeResult, error) {
	f.calls, f.gotReason = append(f.calls, "purge"), reason
	return domain.PurgeResult{Requested: 2}, nil
}
func (f *fakeModStore) MediaForContent(context.Context, string) (domain.MediaObject, error) {
	return f.media, nil
}

type fakeModObjects struct {
	have   map[string]string
	opened []string
}

func (f *fakeModObjects) Open(_ context.Context, key string) (io.ReadCloser, string, error) {
	f.opened = append(f.opened, key)
	body, ok := f.have[key]
	if !ok {
		return nil, "", storage.ErrObjectNotFound
	}
	return io.NopCloser(strings.NewReader(body)), "image/webp", nil
}

var modNow = time.Date(2026, 12, 3, 3, 0, 0, 0, time.UTC)

func newModService(store *fakeModStore, objects *fakeModObjects) *ModerationService {
	return NewModerationService(store, objects, func() time.Time { return modNow })
}

func TestModerationReasonRequired(t *testing.T) {
	store := &fakeModStore{}
	s := newModService(store, nil)
	ctx := context.Background()
	long := strings.Repeat("x", 501)
	for _, reason := range []string{"", "   ", long} {
		for name, err := range map[string]error{
			"restore":   s.RestorePost(ctx, modActor, modTarget, reason),
			"remove":    s.RemovePost(ctx, modActor, modTarget, reason),
			"rmcomment": s.RemoveComment(ctx, modActor, modTarget, reason),
			"rscomment": s.RestoreComment(ctx, modActor, modTarget, reason),
			"suspend":   s.Suspend(ctx, modActor, modTarget, reason, nil),
			"unsuspend": s.Unsuspend(ctx, modActor, modTarget, reason),
			"dismiss":   s.DismissReport(ctx, modActor, modTarget, reason),
			"tenant":    s.RemovePageComment(ctx, modTarget, modActor, modTarget, reason),
		} {
			if !errors.Is(err, domain.ErrModerationInvalid) {
				t.Fatalf("%s with reason %.5q = %v; want ErrModerationInvalid", name, reason, err)
			}
		}
	}
	if len(store.calls) != 0 {
		t.Fatalf("store reached with invalid reason: %v", store.calls)
	}
	if err := s.RemovePost(ctx, modActor, modTarget, "  spam  "); err != nil || store.gotReason != "spam" || !store.gotRemove {
		t.Fatalf("trimmed reason = %q remove=%v err=%v", store.gotReason, store.gotRemove, err)
	}
}

func TestModerationRejectsMalformedIDs(t *testing.T) {
	s := newModService(&fakeModStore{}, nil)
	ctx := context.Background()
	for name, tc := range map[string]struct{ err, want error }{
		"post":    {s.RestorePost(ctx, modActor, "nope", "r"), domain.ErrPostNotFound},
		"comment": {s.RemoveComment(ctx, modActor, "nope", "r"), domain.ErrCommentNotFound},
		"user":    {s.Unsuspend(ctx, modActor, "nope", "r"), domain.ErrSocialUserNotFound},
		"report":  {s.DismissReport(ctx, modActor, "nope", "r"), domain.ErrReportNotFound},
	} {
		if !errors.Is(tc.err, tc.want) {
			t.Fatalf("%s = %v; want %v", name, tc.err, tc.want)
		}
	}
}

func TestModerationSuspendRules(t *testing.T) {
	store := &fakeModStore{}
	s := newModService(store, nil)
	ctx := context.Background()
	if err := s.Suspend(ctx, modActor, modActor, "r", nil); !errors.Is(err, domain.ErrCannotTargetSelf) {
		t.Fatalf("self suspend = %v", err)
	}
	past := modNow.Add(-time.Minute)
	if err := s.Suspend(ctx, modActor, modTarget, "r", &past); !errors.Is(err, domain.ErrModerationInvalid) {
		t.Fatalf("past until = %v", err)
	}
	future := modNow.Add(time.Hour)
	if err := s.Suspend(ctx, modActor, modTarget, "r", &future); err != nil || store.gotUntil == nil || !store.gotUntil.Equal(future) {
		t.Fatalf("future until = %v err=%v", store.gotUntil, err)
	}
}

func TestModerationTenantCommentCarriesOrganizationScope(t *testing.T) {
	store := &fakeModStore{}
	if err := newModService(store, nil).RemovePageComment(context.Background(), "org-1", modActor, modTarget, "r"); err != nil {
		t.Fatal(err)
	}
	if store.gotScope != "org-1" || !store.gotRemove {
		t.Fatalf("scope=%q remove=%v", store.gotScope, store.gotRemove)
	}
}

func TestModerationQueueParams(t *testing.T) {
	store := &fakeModStore{}
	s := newModService(store, nil)
	ctx := context.Background()
	if _, err := s.Queue(ctx, "", "", "", 0); err != nil || store.filter.Status != "open" || store.filter.Limit != 20 {
		t.Fatalf("defaults = %+v err=%v", store.filter, err)
	}
	if _, err := s.Queue(ctx, "open", "post", "", 500); err != nil || store.filter.Limit != 100 || store.filter.TargetType != "post" {
		t.Fatalf("clamp = %+v err=%v", store.filter, err)
	}
	for _, bad := range [][2]string{{"bogus", ""}, {"open", "bogus"}} {
		if _, err := s.Queue(ctx, bad[0], bad[1], "", 10); !errors.Is(err, domain.ErrModerationInvalid) {
			t.Fatalf("Queue(%v) = %v", bad, err)
		}
	}
	if _, err := s.Queue(ctx, "open", "", "%%%", 10); !errors.Is(err, domain.ErrCursorInvalid) {
		t.Fatalf("bad cursor = %v", err)
	}
	store.items = []domain.QueueItem{{TargetID: modTarget, LatestReportAt: modNow}, {TargetID: modActor, LatestReportAt: modNow.Add(-time.Minute)}}
	page, err := s.Queue(ctx, "open", "", "", 2)
	if err != nil || page.NextCursor == "" {
		t.Fatalf("full page = %+v err=%v", page, err)
	}
	c, err := domain.DecodeCursor(page.NextCursor)
	if err != nil || c.ID != modActor || !c.At.Equal(modNow.Add(-time.Minute)) {
		t.Fatalf("next cursor = %+v err=%v", c, err)
	}
	if _, err := s.Queue(ctx, "open", "", page.NextCursor, 2); err != nil || store.filter.After == nil || store.filter.After.ID != modActor {
		t.Fatalf("cursor not forwarded: %+v err=%v", store.filter, err)
	}
	if short, _ := s.Queue(ctx, "open", "", "", 3); short.NextCursor != "" {
		t.Fatalf("short page has cursor %q", short.NextCursor)
	}
}

func TestMediaContentPicksKeyByQuarantineState(t *testing.T) {
	large, thumb := "photo/2026/12/m_1080.webp", "photo/2026/12/m_320.webp"
	for _, tc := range []struct {
		name, state, variant string
		have                 map[string]string
		wantBody             string
		wantOpened           []string
		wantErr              error
	}{
		{"active large", "none", "large", map[string]string{large: "L"}, "L", []string{large}, nil},
		{"active thumb default-free", "none", "thumb", map[string]string{thumb: "T"}, "T", []string{thumb}, nil},
		{"pending moved", "pending", "large", map[string]string{"quarantine/" + large: "Q"}, "Q", []string{large, "quarantine/" + large}, nil},
		{"quarantined", "quarantined", "large", map[string]string{large: "WRONG", "quarantine/" + large: "Q"}, "Q", []string{"quarantine/" + large}, nil},
		{"purge pending", "purge_pending", "thumb", map[string]string{"quarantine/" + thumb: "Q"}, "Q", []string{"quarantine/" + thumb}, nil},
		{"restore pending original", "restore_pending", "large", map[string]string{large: "L"}, "L", []string{large}, nil},
		{"restore pending fallback", "restore_pending", "large", map[string]string{"quarantine/" + large: "Q"}, "Q", []string{large, "quarantine/" + large}, nil},
		{"both missing", "restore_pending", "large", map[string]string{}, "", []string{large, "quarantine/" + large}, domain.ErrMediaNotFound},
		{"active missing", "none", "large", map[string]string{}, "", []string{large}, domain.ErrMediaNotFound},
		{"purged", "purged", "large", map[string]string{large: "L"}, "", nil, domain.ErrMediaNotFound},
		{"bad variant", "none", "huge", map[string]string{large: "L"}, "", nil, domain.ErrModerationInvalid},
	} {
		t.Run(tc.name, func(t *testing.T) {
			store := &fakeModStore{media: domain.MediaObject{Key1080: &large, Key320: &thumb, QuarantineState: tc.state}}
			objects := &fakeModObjects{have: tc.have}
			rc, ct, err := newModService(store, objects).MediaContent(context.Background(), modTarget, tc.variant)
			if !errors.Is(err, tc.wantErr) {
				t.Fatalf("err = %v; want %v", err, tc.wantErr)
			}
			if tc.wantErr == nil {
				defer rc.Close()
				b, _ := io.ReadAll(rc)
				if string(b) != tc.wantBody || ct != "image/webp" {
					t.Fatalf("body=%q type=%q", b, ct)
				}
			}
			if strings.Join(objects.opened, ",") != strings.Join(tc.wantOpened, ",") {
				t.Fatalf("opened %v; want %v", objects.opened, tc.wantOpened)
			}
		})
	}
}

// --- Task 6: quarantine, purge, per-user quota, storage ---

type fakeQuotaUsage struct{ used int64 }

func (f fakeQuotaUsage) UserQuotaBytes(context.Context, string) (int64, error) { return f.used, nil }

func TestSetUserQuotaValidation(t *testing.T) {
	store := &fakeModStore{}
	s := newModService(store, nil)
	ctx := context.Background()
	i := func(v int64) *int64 { return &v }
	for _, bad := range []*int64{i(-1), i(domain.MaxUserQuotaBytes + 1)} {
		if err := s.SetUserQuota(ctx, modActor, modTarget, "alasan", bad); !errors.Is(err, domain.ErrQuotaInvalid) {
			t.Fatalf("quota %d = %v, want ErrQuotaInvalid", *bad, err)
		}
	}
	if err := s.SetUserQuota(ctx, modActor, modTarget, " ", i(10)); !errors.Is(err, domain.ErrModerationInvalid) {
		t.Fatalf("blank reason = %v", err)
	}
	if err := s.SetUserQuota(ctx, modActor, "bukan-uuid", "alasan", i(10)); !errors.Is(err, domain.ErrSocialUserNotFound) {
		t.Fatalf("bad id = %v", err)
	}
	if len(store.calls) != 0 {
		t.Fatalf("store reached on invalid input: %v", store.calls)
	}
	for _, ok := range []*int64{nil, i(0), i(domain.MaxUserQuotaBytes)} {
		if err := s.SetUserQuota(ctx, modActor, modTarget, "alasan", ok); err != nil {
			t.Fatalf("valid quota %v = %v", ok, err)
		}
	}
	if len(store.calls) != 3 {
		t.Fatalf("calls = %v", store.calls)
	}
}

func TestUserQuotaResponse(t *testing.T) {
	store := &fakeModStore{}
	s := newModService(store, nil).WithStorage(FeedLimits{UserQuotaBytes: 1000, TotalCapBytes: 5000}, fakeQuotaUsage{used: 123})
	q, err := s.UserQuota(context.Background(), modTarget)
	if err != nil || q.QuotaBytes != nil || q.DefaultBytes != 1000 || q.UsedBytes != 123 {
		t.Fatalf("quota = %+v, %v", q, err)
	}
	v := int64(7)
	store.override = &v
	if q, _ = s.UserQuota(context.Background(), modTarget); q.QuotaBytes == nil || *q.QuotaBytes != 7 {
		t.Fatalf("override = %+v", q)
	}
}

func TestStorageEndpointUsesCap(t *testing.T) {
	store := &fakeModStore{active: 600, quarantineBytes: 200}
	s := newModService(store, nil).WithStorage(FeedLimits{TotalCapBytes: 1000}, fakeQuotaUsage{})
	u, err := s.Storage(context.Background())
	if err != nil || u.TotalBytes != 800 || u.Percent == nil || *u.Percent != 80 || u.CapBytes != 1000 {
		t.Fatalf("storage = %+v, %v", u, err)
	}
}

func TestPurgePostNeedsReasonAndUUID(t *testing.T) {
	store := &fakeModStore{}
	s := newModService(store, nil)
	if _, err := s.PurgePost(context.Background(), modActor, modTarget, ""); !errors.Is(err, domain.ErrModerationInvalid) {
		t.Fatalf("no reason = %v", err)
	}
	if _, err := s.PurgePost(context.Background(), modActor, "x", "alasan"); !errors.Is(err, domain.ErrPostNotFound) {
		t.Fatalf("bad id = %v", err)
	}
	if len(store.calls) != 0 {
		t.Fatalf("store reached: %v", store.calls)
	}
	res, err := s.PurgePost(context.Background(), modActor, modTarget, " bersih ")
	if err != nil || res.Requested != 2 || store.gotReason != "bersih" {
		t.Fatalf("purge = %+v, %v reason=%q", res, err, store.gotReason)
	}
}

func TestQuarantineListPaginatesAndValidates(t *testing.T) {
	store := &fakeModStore{qitems: []domain.QuarantineItem{{PostID: modTarget, DeletedAt: modNow}}}
	s := newModService(store, nil)
	ctx := context.Background()
	if _, err := s.Quarantine(ctx, "bukan-uuid", nil, "", 0); !errors.Is(err, domain.ErrModerationInvalid) {
		t.Fatalf("bad user_id = %v", err)
	}
	if _, err := s.Quarantine(ctx, "", nil, "###", 0); err == nil {
		t.Fatal("bad cursor must fail")
	}
	page, err := s.Quarantine(ctx, modActor, nil, "", 1)
	if err != nil || len(page.Items) != 1 || page.NextCursor == "" || store.qfilter.UserID != modActor || store.qfilter.Limit != 1 {
		t.Fatalf("page = %+v, %v filter=%+v", page, err, store.qfilter)
	}
	if _, err := s.Quarantine(ctx, "", nil, "", 1000); err != nil || store.qfilter.Limit != 100 {
		t.Fatalf("limit not clamped: %+v", store.qfilter)
	}
}
