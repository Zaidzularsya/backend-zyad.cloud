package service

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"zyad.cloud/internal/modules/social/domain"
)

type fakeReportStore struct {
	in         domain.ReportInput
	report     domain.Report
	created    bool
	autoHidden bool
	err        error
	calls      int
}

func (f *fakeReportStore) Create(_ context.Context, in domain.ReportInput, _ time.Time) (domain.Report, bool, bool, error) {
	f.calls++
	f.in = in
	return f.report, f.created, f.autoHidden, f.err
}

type fakeNotifier struct {
	calls   int
	postID  string
	excerpt string
	count   int
	err     error
}

func (f *fakeNotifier) PostAutoHidden(_ context.Context, postID, excerpt string, count int) error {
	f.calls++
	f.postID, f.excerpt, f.count = postID, excerpt, count
	return f.err
}

const reportTarget = "55555555-5555-4555-8555-555555555555"

func postReport() domain.ReportInput {
	return domain.ReportInput{TargetType: "post", TargetID: reportTarget, Reason: "spam"}
}

func TestReportAutoHideNotifiesOnce(t *testing.T) {
	store := &fakeReportStore{created: true, autoHidden: true,
		report: domain.Report{ID: "r1", TargetType: "post", TargetID: reportTarget, Reason: "spam", EligibleCount: 3, TargetExcerpt: "  promo \n judi  "}}
	n := &fakeNotifier{err: errors.New("smtp down")}
	svc := NewReportService(store, n, nil)

	dto, created, err := svc.Report(context.Background(), "u1", postReport())
	if err != nil || !created || dto.ID != "r1" {
		t.Fatalf("Report = %+v, %v, %v; notifier failure must not fail the request", dto, created, err)
	}
	if n.calls != 1 || n.postID != reportTarget || n.count != 3 || n.excerpt != "promo judi" {
		t.Fatalf("notifier = %+v", n)
	}
	if store.in.ReporterID != "u1" {
		t.Fatalf("reporter = %q", store.in.ReporterID)
	}

	// A later report that does not cause the transition sends nothing.
	store.autoHidden = false
	if _, _, err := svc.Report(context.Background(), "u2", postReport()); err != nil || n.calls != 1 {
		t.Fatalf("fourth report: err=%v notifier calls=%d; want still 1", err, n.calls)
	}
}

func TestReportValidation(t *testing.T) {
	long := strings.Repeat("a", 501)
	ok := strings.Repeat("é", 500)
	for _, tc := range []struct {
		name string
		in   domain.ReportInput
		want error
	}{
		{"bad type", domain.ReportInput{TargetType: "page", TargetID: reportTarget, Reason: "spam"}, domain.ErrReportInvalid},
		{"bad reason", domain.ReportInput{TargetType: "post", TargetID: reportTarget, Reason: "rude"}, domain.ErrReportInvalid},
		{"other needs note", domain.ReportInput{TargetType: "post", TargetID: reportTarget, Reason: "other"}, domain.ErrReportInvalid},
		{"other blank note", domain.ReportInput{TargetType: "post", TargetID: reportTarget, Reason: "other", Note: ptr("  ")}, domain.ErrReportInvalid},
		{"note too long", domain.ReportInput{TargetType: "post", TargetID: reportTarget, Reason: "spam", Note: &long}, domain.ErrReportInvalid},
		{"note 500 ok", domain.ReportInput{TargetType: "post", TargetID: reportTarget, Reason: "spam", Note: &ok}, nil},
		{"post non-uuid", domain.ReportInput{TargetType: "post", TargetID: "x", Reason: "spam"}, domain.ErrPostNotFound},
		{"comment non-uuid", domain.ReportInput{TargetType: "comment", TargetID: "x", Reason: "spam"}, domain.ErrCommentNotFound},
		{"user non-uuid", domain.ReportInput{TargetType: "user", TargetID: "x", Reason: "spam"}, domain.ErrSocialUserNotFound},
	} {
		store := &fakeReportStore{created: true}
		_, _, err := NewReportService(store, nil, nil).Report(context.Background(), "u1", tc.in)
		if !errors.Is(err, tc.want) || (tc.want != nil && store.calls != 0) {
			t.Fatalf("%s: err=%v calls=%d; want %v", tc.name, err, store.calls, tc.want)
		}
	}
}

func TestReportSuspendedUserBlocked(t *testing.T) {
	store := &fakeReportStore{}
	svc := NewReportService(store, nil, nil).WithSuspension(&fakeSuspension{suspended: true})
	if _, _, err := svc.Report(context.Background(), "u1", postReport()); !errors.Is(err, domain.ErrSocialSuspended) || store.calls != 0 {
		t.Fatalf("err=%v calls=%d; want ErrSocialSuspended and no store call", err, store.calls)
	}
}

func TestReportStoreErrorsPropagate(t *testing.T) {
	for _, want := range []error{domain.ErrReportSelf, domain.ErrPostNotFound} {
		_, _, err := NewReportService(&fakeReportStore{err: want}, nil, nil).Report(context.Background(), "u1", postReport())
		if !errors.Is(err, want) {
			t.Fatalf("err = %v; want %v", err, want)
		}
	}
}

func ptr(s string) *string { return &s }
