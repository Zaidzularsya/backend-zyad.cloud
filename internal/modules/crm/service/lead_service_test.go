package service

import (
	"context"
	"errors"
	"testing"

	coretenant "zyad.cloud/internal/core/tenant"
	"zyad.cloud/internal/modules/crm/domain"
	"zyad.cloud/internal/modules/crm/repository"
	inboxdomain "zyad.cloud/internal/modules/inbox/domain"
)

type fakeOwnerValidator struct {
	members map[string]bool
	checked []string
}

func (f *fakeOwnerValidator) IsActiveMember(_ context.Context, _ coretenant.Scope, userID string) (bool, error) {
	f.checked = append(f.checked, userID)
	return f.members[userID], nil
}

func newLeadServiceFixture() (*leadService, *fakeLeadRepo, *fakeOwnerValidator) {
	repo := &fakeLeadRepo{}
	validator := &fakeOwnerValidator{members: map[string]bool{"member-1": true}}
	svc := NewLeadService(repo, nil, nil, WithLeadOwnerValidator(validator)).(*leadService)
	return svc, repo, validator
}

func TestLeadCreateRejectsOwnerOutsideOrganization(t *testing.T) {
	svc, repo, _ := newLeadServiceFixture()

	_, err := svc.Create(context.Background(), testScope(t), repository.CreateLeadParams{
		ContactName: "Budi", OwnerUserID: "stranger",
	})
	if !errors.Is(err, ErrLeadOwnerNotMember) {
		t.Fatalf("Create() error = %v, want ErrLeadOwnerNotMember", err)
	}
	if repo.lastCreate.ContactName != "" {
		t.Error("repository Create called despite invalid owner")
	}
}

func TestLeadCreateAllowsMemberOwnerAndEmptyOwner(t *testing.T) {
	svc, _, validator := newLeadServiceFixture()

	for _, owner := range []string{"member-1", ""} {
		if _, err := svc.Create(context.Background(), testScope(t), repository.CreateLeadParams{
			ContactName: "Budi", OwnerUserID: owner,
		}); err != nil {
			t.Fatalf("Create(owner=%q) error = %v", owner, err)
		}
	}
	// Owner kosong tidak perlu dicek ke database.
	if len(validator.checked) != 1 {
		t.Errorf("validator checked %v, want only [member-1]", validator.checked)
	}
}

func TestLeadAssignRejectsOwnerOutsideOrganization(t *testing.T) {
	svc, repo, _ := newLeadServiceFixture()

	_, err := svc.Assign(context.Background(), testScope(t), "lead-1", "stranger", "actor")
	if !errors.Is(err, ErrLeadOwnerNotMember) {
		t.Fatalf("Assign() error = %v, want ErrLeadOwnerNotMember", err)
	}
	if repo.assignCalls != 0 {
		t.Error("repository Assign called despite invalid owner")
	}
}

func TestLeadUpdateValidatesAnnualRevenue(t *testing.T) {
	svc, _, _ := newLeadServiceFixture()

	cases := []struct {
		value   string
		wantErr bool
	}{
		{"", false}, // kosongkan nilai
		{"5000", false},
		{"5000.5", false},
		{"5000.55", false},
		{"-1", true},
		{"5000.555", true},
		{"1e6", true},
		{"12345678901234567", true}, // melebihi numeric(18,2)
	}
	for _, tc := range cases {
		value := tc.value
		_, err := svc.Update(context.Background(), testScope(t), "lead-1", repository.UpdateLeadParams{
			AnnualRevenue: &value,
		})
		if gotErr := errors.Is(err, ErrInvalidAnnualRevenue); gotErr != tc.wantErr {
			t.Errorf("Update(annual_revenue=%q) error = %v, wantErr %v", tc.value, err, tc.wantErr)
		}
	}
}

func TestLeadUpdateRejectsTerminalStatuses(t *testing.T) {
	svc, _, _ := newLeadServiceFixture()
	for _, st := range []domain.LeadStatus{domain.LeadStatusUnqualified, domain.LeadStatusConverted} {
		st := st
		_, err := svc.Update(context.Background(), testScope(t), "l1", repository.UpdateLeadParams{Status: &st})
		if !errors.Is(err, ErrUseDisqualifyEndpoint) {
			t.Fatalf("%s: %v", st, err)
		}
	}
}

func TestLeadUpdateValidatesRequirementFields(t *testing.T) {
	svc, _, _ := newLeadServiceFixture()
	bad, ok := "5000.555", "2026-12-01"
	if _, err := svc.Update(context.Background(), testScope(t), "l1", repository.UpdateLeadParams{BudgetEstimate: &bad}); !errors.Is(err, ErrInvalidBudgetEstimate) {
		t.Fatalf("budget: %v", err)
	}
	badDate := "01/12/2026"
	if _, err := svc.Update(context.Background(), testScope(t), "l1", repository.UpdateLeadParams{TargetDate: &badDate}); !errors.Is(err, ErrInvalidTargetDate) {
		t.Fatalf("target date: %v", err)
	}
	if _, err := svc.Update(context.Background(), testScope(t), "l1", repository.UpdateLeadParams{TargetDate: &ok}); err != nil {
		t.Fatalf("valid date: %v", err)
	}
}

func TestLeadDisqualifyValidatesReason(t *testing.T) {
	svc, _, _ := newLeadServiceFixture()
	_, err := svc.Disqualify(context.Background(), testScope(t), "l1", repository.DisqualifyLeadParams{Reason: "nope"})
	if !errors.Is(err, ErrInvalidDisqualifyReason) {
		t.Fatalf("err=%v", err)
	}
}

type recLeadSink struct{ got []inboxdomain.Entry }

func (r *recLeadSink) Notify(_ context.Context, e inboxdomain.Entry) { r.got = append(r.got, e) }

type fakeOrgNamer struct{}

func (fakeOrgNamer) OrganizationName(context.Context, string) (string, error) {
	return "PT Contoh", nil
}

func TestAssign_NotifiesNewOwnerNotSelf(t *testing.T) {
	repo := &fakeLeadRepo{}
	sink := &recLeadSink{}
	svc := NewLeadService(repo, nil, nil, WithLeadNotifications(sink, fakeOrgNamer{})).(*leadService)

	if _, err := svc.Assign(context.Background(), testScope(t), "lead-1", "member-1", "admin-1"); err != nil {
		t.Fatal(err)
	}
	if len(sink.got) != 1 {
		t.Fatalf("got %+v", sink.got)
	}
	e := sink.got[0]
	if e.UserID != "member-1" || e.ActorUserID != "admin-1" || e.Type != inboxdomain.TypeLeadAssigned || e.TargetType != "lead" ||
		e.TargetID != "lead-1" || e.DedupeKey != "" || e.Data["lead_id"] != "lead-1" || e.Data["organization_name"] != "PT Contoh" {
		t.Fatalf("entry = %+v", e)
	}

	sink.got = nil
	if _, err := svc.Assign(context.Background(), testScope(t), "lead-1", "member-1", "member-1"); err != nil {
		t.Fatal(err)
	}
	if len(sink.got) != 0 {
		t.Fatalf("self-assign notified: %+v", sink.got)
	}
}

func TestCreate_NotifiesOwnerOtherThanCreator(t *testing.T) {
	sink := &recLeadSink{}
	svc := NewLeadService(&fakeLeadRepo{}, nil, nil, WithLeadNotifications(sink, fakeOrgNamer{}))
	for _, p := range []repository.CreateLeadParams{
		{ContactName: "Budi", OwnerUserID: "member-1", CreatedBy: "admin-1"},
		{ContactName: "Budi", OwnerUserID: "member-1", CreatedBy: "member-1"},
		{ContactName: "Budi", CreatedBy: "admin-1"},
	} {
		if _, err := svc.Create(context.Background(), testScope(t), p); err != nil {
			t.Fatal(err)
		}
	}
	if len(sink.got) != 1 || sink.got[0].UserID != "member-1" || sink.got[0].Data["lead_name"] != "Budi" {
		t.Fatalf("got %+v", sink.got)
	}
}

func newNotifyLeadService(owner string) (*leadService, *recLeadSink) {
	repo := &fakeLeadRepo{leads: map[string]domain.Lead{"lead-1": {ID: "lead-1", OwnerUserID: owner, ContactName: "Budi"}}}
	sink := &recLeadSink{}
	return NewLeadService(repo, nil, nil, WithLeadNotifications(sink, fakeOrgNamer{})).(*leadService), sink
}

func TestAssign_SameOwner_NoNotification(t *testing.T) {
	svc, sink := newNotifyLeadService("member-1")
	if _, err := svc.Assign(context.Background(), testScope(t), "lead-1", "member-1", "admin-1"); err != nil {
		t.Fatal(err)
	}
	if len(sink.got) != 0 {
		t.Fatalf("got %+v", sink.got)
	}
}

func TestUpdate_OwnerChange_NotifiesNewOwner(t *testing.T) {
	svc, sink := newNotifyLeadService("member-0")
	owner := "member-1"
	if _, err := svc.Update(context.Background(), testScope(t), "lead-1", repository.UpdateLeadParams{OwnerUserID: &owner, UpdatedBy: "admin-1"}); err != nil {
		t.Fatal(err)
	}
	if len(sink.got) != 1 || sink.got[0].UserID != "member-1" || sink.got[0].ActorUserID != "admin-1" || sink.got[0].Type != inboxdomain.TypeLeadAssigned {
		t.Fatalf("got %+v", sink.got)
	}
}

func TestUpdate_SameOwner_NoNotification(t *testing.T) {
	svc, sink := newNotifyLeadService("member-1")
	owner := "member-1"
	if _, err := svc.Update(context.Background(), testScope(t), "lead-1", repository.UpdateLeadParams{OwnerUserID: &owner, UpdatedBy: "admin-1"}); err != nil {
		t.Fatal(err)
	}
	if _, err := svc.Update(context.Background(), testScope(t), "lead-1", repository.UpdateLeadParams{UpdatedBy: "admin-1"}); err != nil {
		t.Fatal(err)
	}
	if len(sink.got) != 0 {
		t.Fatalf("got %+v", sink.got)
	}
}
