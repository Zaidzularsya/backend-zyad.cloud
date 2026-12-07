package service

import (
	"context"
	"errors"
	"strings"
	"testing"

	inboxdomain "zyad.cloud/internal/modules/inbox/domain"
	"zyad.cloud/internal/modules/social/domain"
)

type recSink struct{ got []inboxdomain.Entry }

func (r *recSink) Notify(_ context.Context, e inboxdomain.Entry) { r.got = append(r.got, e) }

type fakeLookup struct {
	owner, parentAuthor string
	blocked             map[string]bool // keyed by recipient
	blockErr            error
}

func (f *fakeLookup) PostOwner(context.Context, string) (string, error) { return f.owner, nil }
func (f *fakeLookup) CommentAuthor(context.Context, string) (string, error) {
	return f.parentAuthor, nil
}
func (f *fakeLookup) HasBlockOrMute(_ context.Context, owner, _ string) (bool, error) {
	return f.blocked[owner], f.blockErr
}

const (
	nOwner  = "aaaaaaaa-aaaa-4aaa-8aaa-aaaaaaaaaaaa"
	nActor  = "bbbbbbbb-bbbb-4bbb-8bbb-bbbbbbbbbbbb"
	nParent = "cccccccc-cccc-4ccc-8ccc-cccccccccccc"
)

func newNotifyInteraction(l *fakeLookup, s *recSink) *InteractionService {
	return NewInteractionService(&fakeInteractionStore{}, nil, nil).WithNotifications(s, l)
}

func TestLike_NotifiesAuthorGrouped(t *testing.T) {
	s := &recSink{}
	if _, err := newNotifyInteraction(&fakeLookup{owner: nOwner}, s).Like(context.Background(), nActor, iPost); err != nil {
		t.Fatal(err)
	}
	if len(s.got) != 1 {
		t.Fatalf("got %d entries", len(s.got))
	}
	e := s.got[0]
	if e.UserID != nOwner || e.ActorUserID != nActor || e.Type != inboxdomain.TypeLike || e.GroupKey != "like:"+iPost ||
		e.TargetType != "post" || e.TargetID != iPost || e.DedupeKey != "" || e.Data["post_id"] != iPost {
		t.Fatalf("entry = %+v", e)
	}
}

func TestLike_OwnPost_NoNotification(t *testing.T) {
	s := &recSink{}
	_, _ = newNotifyInteraction(&fakeLookup{owner: nActor}, s).Like(context.Background(), nActor, iPost)
	if len(s.got) != 0 {
		t.Fatalf("got %+v", s.got)
	}
}

func TestLike_PagePost_NoNotification(t *testing.T) {
	s := &recSink{}
	_, _ = newNotifyInteraction(&fakeLookup{owner: ""}, s).Like(context.Background(), nActor, iPost)
	if len(s.got) != 0 {
		t.Fatalf("got %+v", s.got)
	}
}

func TestLike_MutedActor_NoNotification(t *testing.T) {
	s := &recSink{}
	res, err := newNotifyInteraction(&fakeLookup{owner: nOwner, blocked: map[string]bool{nOwner: true}}, s).Like(context.Background(), nActor, iPost)
	if err != nil || !res.LikedByMe || len(s.got) != 0 {
		t.Fatalf("res=%+v err=%v got=%+v", res, err, s.got)
	}
}

func TestLike_LookupErrorSkipsButSucceeds(t *testing.T) {
	s := &recSink{}
	res, err := newNotifyInteraction(&fakeLookup{owner: nOwner, blockErr: errors.New("db")}, s).Like(context.Background(), nActor, iPost)
	if err != nil || !res.LikedByMe || len(s.got) != 0 {
		t.Fatalf("res=%+v err=%v got=%+v", res, err, s.got)
	}
}

func TestComment_TopLevelNotifiesOwnerWithExcerpt(t *testing.T) {
	s := &recSink{}
	body := strings.Repeat("é", 100)
	if _, err := newNotifyInteraction(&fakeLookup{owner: nOwner}, s).CreateComment(context.Background(), nActor, iPost, body, nil); err != nil {
		t.Fatal(err)
	}
	if len(s.got) != 1 || s.got[0].Type != inboxdomain.TypeComment || s.got[0].UserID != nOwner {
		t.Fatalf("got %+v", s.got)
	}
	d := s.got[0].Data
	if d["excerpt"] != strings.Repeat("é", 80) || d["comment_id"] != iComment || d["post_id"] != iPost {
		t.Fatalf("data = %+v", d)
	}
}

func TestReply_NotifiesParentAuthorAndPostAuthorOnce(t *testing.T) {
	parent := iComment
	s := &recSink{}
	if _, err := newNotifyInteraction(&fakeLookup{owner: nOwner, parentAuthor: nParent}, s).CreateComment(context.Background(), nActor, iPost, "ok", &parent); err != nil {
		t.Fatal(err)
	}
	if len(s.got) != 2 || s.got[0].UserID != nParent || s.got[0].Type != inboxdomain.TypeReply ||
		s.got[1].UserID != nOwner || s.got[1].Type != inboxdomain.TypeComment {
		t.Fatalf("got %+v", s.got)
	}

	// Parent author is also the post owner: one notification (reply).
	s = &recSink{}
	_, _ = newNotifyInteraction(&fakeLookup{owner: nOwner, parentAuthor: nOwner}, s).CreateComment(context.Background(), nActor, iPost, "ok", &parent)
	if len(s.got) != 1 || s.got[0].Type != inboxdomain.TypeReply {
		t.Fatalf("same owner/parent got %+v", s.got)
	}

	// Replier is the post owner: only the parent author is notified.
	s = &recSink{}
	_, _ = newNotifyInteraction(&fakeLookup{owner: nActor, parentAuthor: nParent}, s).CreateComment(context.Background(), nActor, iPost, "ok", &parent)
	if len(s.got) != 1 || s.got[0].UserID != nParent {
		t.Fatalf("replier owner got %+v", s.got)
	}
}

func TestFollow_Notifies(t *testing.T) {
	s := &recSink{}
	svc := NewRelationService(&fakeRelationStore{}, nil, nil).WithNotifications(s, &fakeLookup{})
	if _, err := svc.Follow(context.Background(), nActor, nOwner); err != nil {
		t.Fatal(err)
	}
	if len(s.got) != 1 {
		t.Fatalf("got %+v", s.got)
	}
	e := s.got[0]
	if e.UserID != nOwner || e.ActorUserID != nActor || e.Type != inboxdomain.TypeFollow || e.DedupeKey != "follow:"+nActor || e.GroupKey != "" {
		t.Fatalf("entry = %+v", e)
	}
}

func TestPostHidden_NotifiesAuthor(t *testing.T) {
	// Moderator removal.
	s := &recSink{}
	mod := newModService(&fakeModStore{}, nil).WithNotifications(s, &fakeLookup{owner: nOwner})
	if err := mod.RemovePost(context.Background(), nActor, reportTarget, "spam"); err != nil {
		t.Fatal(err)
	}
	if len(s.got) != 1 || s.got[0].UserID != nOwner || s.got[0].Type != inboxdomain.TypePostHidden ||
		s.got[0].DedupeKey != "hidden:"+reportTarget || s.got[0].Data["post_id"] != reportTarget {
		t.Fatalf("remove got %+v", s.got)
	}
	// Restore does not notify.
	s.got = nil
	_ = mod.RestorePost(context.Background(), nActor, reportTarget, "ok")
	if len(s.got) != 0 {
		t.Fatalf("restore got %+v", s.got)
	}

	// Auto-hide by reports.
	s = &recSink{}
	store := &fakeReportStore{created: true, autoHidden: true, report: domain.Report{ID: "r1", TargetType: "post", TargetID: reportTarget}}
	rep := NewReportService(store, nil, nil).WithNotifications(s, &fakeLookup{owner: nOwner})
	if _, _, err := rep.Report(context.Background(), "u1", postReport()); err != nil {
		t.Fatal(err)
	}
	if len(s.got) != 1 || s.got[0].UserID != nOwner || s.got[0].Type != inboxdomain.TypePostHidden {
		t.Fatalf("auto-hide got %+v", s.got)
	}
}
