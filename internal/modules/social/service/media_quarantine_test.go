package service

import (
	"context"
	"errors"
	"log/slog"
	"testing"
	"time"

	"zyad.cloud/internal/modules/social/domain"
)

type fakeQuarantineQueue struct {
	jobs        []domain.MediaObject
	claimErr    error
	quarantined []string
	restored    []string
	purged      []string
	retries     []retryCall
	notHeld     bool
}

func (q *fakeQuarantineQueue) QuarantineHeld(context.Context, string, string, int64) (bool, error) {
	return !q.notHeld, nil
}

func (q *fakeQuarantineQueue) ClaimQuarantineJob(context.Context, time.Time, time.Duration) (domain.MediaObject, bool, error) {
	if q.claimErr != nil {
		return domain.MediaObject{}, false, q.claimErr
	}
	if len(q.jobs) == 0 {
		return domain.MediaObject{}, false, nil
	}
	m := q.jobs[0]
	q.jobs = q.jobs[1:]
	return m, true, nil
}
func (q *fakeQuarantineQueue) MarkQuarantined(_ context.Context, id string, _ int64, _ time.Time) error {
	q.quarantined = append(q.quarantined, id)
	return nil
}
func (q *fakeQuarantineQueue) MarkRestored(_ context.Context, id string, _ int64) error {
	q.restored = append(q.restored, id)
	return nil
}
func (q *fakeQuarantineQueue) MarkPurgedQuarantine(_ context.Context, id string, _ int64, _ time.Time) error {
	q.purged = append(q.purged, id)
	return nil
}
func (q *fakeQuarantineQueue) MarkQuarantineRetry(_ context.Context, id string, _ int64, at time.Time) error {
	q.retries = append(q.retries, retryCall{id: id, attempt: 1, at: at})
	return nil
}

var (
	qKey1080 = "photo/2026/11/" + pMedia + "_1080.webp"
	qKey320  = "photo/2026/11/" + pMedia + "_320.webp"
)

func quarantineJob(state string) domain.MediaObject {
	src, l, t := pSource, qKey1080, qKey320
	return domain.MediaObject{ID: pMedia, Status: domain.MediaReady, SourceKey: &src, Key1080: &l, Key320: &t,
		QuarantineState: state, QuarantineAttempts: 1, CreatedAt: time.Date(2026, 11, 3, 0, 0, 0, 0, time.UTC)}
}

func newQuarantiner(q *fakeQuarantineQueue, o *fakeObjects) (*MediaQuarantiner, *logRecorder) {
	rec := &logRecorder{}
	return NewMediaQuarantiner(q, o, fixedNow, slog.New(rec)), rec
}

func has(o *fakeObjects, key string) bool { _, ok := o.objects[key]; return ok }

func TestQuarantineMovesAllVariants(t *testing.T) {
	q := &fakeQuarantineQueue{jobs: []domain.MediaObject{quarantineJob(domain.QuarantinePending)}}
	o := newFakeObjects()
	o.objects[qKey1080], o.objects[qKey320], o.objects[pSource] = []byte("L"), []byte("T"), []byte("S")
	qr, _ := newQuarantiner(q, o)
	ok, err := qr.RunOnce(context.Background())
	if err != nil || !ok {
		t.Fatalf("RunOnce = %v, %v", ok, err)
	}
	for _, k := range []string{qKey1080, qKey320, pSource} {
		if has(o, k) {
			t.Errorf("original %s still in storage", k)
		}
		if !has(o, QuarantineKey(k)) {
			t.Errorf("%s missing from quarantine", k)
		}
	}
	if len(q.quarantined) != 1 || len(q.retries) != 0 {
		t.Fatalf("quarantined=%v retries=%v", q.quarantined, q.retries)
	}
}

func TestQuarantineResumesAfterPartialMove(t *testing.T) {
	q := &fakeQuarantineQueue{jobs: []domain.MediaObject{quarantineJob(domain.QuarantinePending)}}
	o := newFakeObjects()
	// 1080: copied but the worker died before deleting the original.
	o.objects[qKey1080], o.objects[QuarantineKey(qKey1080)] = []byte("L"), []byte("L")
	// 320: already fully moved. Source: not moved yet.
	o.objects[QuarantineKey(qKey320)], o.objects[pSource] = []byte("T"), []byte("S")
	qr, _ := newQuarantiner(q, o)
	if ok, err := qr.RunOnce(context.Background()); err != nil || !ok {
		t.Fatalf("RunOnce = %v, %v", ok, err)
	}
	for _, k := range []string{qKey1080, qKey320, pSource} {
		if has(o, k) || !has(o, QuarantineKey(k)) {
			t.Errorf("%s not fully moved (orig=%v quarantine=%v)", k, has(o, k), has(o, QuarantineKey(k)))
		}
	}
	if len(q.quarantined) != 1 {
		t.Fatalf("quarantined = %v", q.quarantined)
	}
}

func TestQuarantineStorageFailureSchedulesRetryAndLogsError(t *testing.T) {
	q := &fakeQuarantineQueue{jobs: []domain.MediaObject{quarantineJob(domain.QuarantinePending)}}
	o := newFakeObjects()
	o.objects[qKey1080] = []byte("L")
	o.deleteErr = errors.New("minio down")
	qr, rec := newQuarantiner(q, o)
	if ok, err := qr.RunOnce(context.Background()); err != nil || !ok {
		t.Fatalf("RunOnce = %v, %v", ok, err)
	}
	if len(q.quarantined) != 0 || len(q.retries) != 1 || false {
		t.Fatalf("quarantined=%v retries=%v", q.quarantined, q.retries)
	}
	if want := fixedNow().Add(30 * time.Second); !q.retries[0].at.Equal(want) {
		t.Fatalf("retry at %v, want %v", q.retries[0].at, want)
	}
	if rec.count(slog.LevelError) != 1 {
		t.Fatalf("error logs = %d, want 1", rec.count(slog.LevelError))
	}
	// Second run after the outage: completes without losing the file.
	o.deleteErr = nil
	q.jobs = []domain.MediaObject{quarantineJob(domain.QuarantinePending)}
	if _, err := qr.RunOnce(context.Background()); err != nil {
		t.Fatal(err)
	}
	if has(o, qKey1080) || !has(o, QuarantineKey(qKey1080)) || len(q.quarantined) != 1 {
		t.Fatal("file lost or not moved after recovery")
	}
}

func TestQuarantineRetryDelayNeverGivesUp(t *testing.T) {
	cases := map[int]time.Duration{1: 30 * time.Second, 2: 2 * time.Minute, 3: 10 * time.Minute, 4: time.Hour, 50: time.Hour}
	for attempt, want := range cases {
		if got := domain.QuarantineRetryDelay(attempt); got != want {
			t.Errorf("QuarantineRetryDelay(%d) = %v, want %v", attempt, got, want)
		}
	}
}

func TestRestoreMovesBack(t *testing.T) {
	q := &fakeQuarantineQueue{jobs: []domain.MediaObject{quarantineJob(domain.QuarantineRestorePending)}}
	o := newFakeObjects()
	o.objects[QuarantineKey(qKey1080)], o.objects[QuarantineKey(qKey320)] = []byte("L"), []byte("T")
	qr, _ := newQuarantiner(q, o)
	if ok, err := qr.RunOnce(context.Background()); err != nil || !ok {
		t.Fatalf("RunOnce = %v, %v", ok, err)
	}
	for _, k := range []string{qKey1080, qKey320} {
		if !has(o, k) || has(o, QuarantineKey(k)) {
			t.Errorf("%s not restored", k)
		}
	}
	if len(q.restored) != 1 {
		t.Fatalf("restored = %v", q.restored)
	}
}

func TestPurgeDeletesQuarantineOnly(t *testing.T) {
	q := &fakeQuarantineQueue{jobs: []domain.MediaObject{quarantineJob(domain.QuarantinePurgePending)}}
	o := newFakeObjects()
	o.objects[QuarantineKey(qKey1080)], o.objects[QuarantineKey(qKey320)] = []byte("L"), []byte("T")
	o.objects["photo/2026/11/other_1080.webp"] = []byte("keep")
	qr, _ := newQuarantiner(q, o)
	if ok, err := qr.RunOnce(context.Background()); err != nil || !ok {
		t.Fatalf("RunOnce = %v, %v", ok, err)
	}
	if len(o.objects) != 1 || !has(o, "photo/2026/11/other_1080.webp") {
		t.Fatalf("storage after purge = %v", o.objects)
	}
	if len(q.purged) != 1 {
		t.Fatalf("purged = %v", q.purged)
	}
}

func TestQuarantineNothingDue(t *testing.T) {
	qr, _ := newQuarantiner(&fakeQuarantineQueue{}, newFakeObjects())
	if ok, err := qr.RunOnce(context.Background()); ok || err != nil {
		t.Fatalf("RunOnce = %v, %v", ok, err)
	}
}

func TestQuarantineSupersededJobDeletesNothing(t *testing.T) {
	q := &fakeQuarantineQueue{jobs: []domain.MediaObject{quarantineJob(domain.QuarantinePending)}, notHeld: true}
	o := newFakeObjects()
	o.objects[qKey1080] = []byte("L")
	qr, _ := newQuarantiner(q, o)
	if ok, err := qr.RunOnce(context.Background()); err != nil || !ok {
		t.Fatalf("RunOnce = %v, %v", ok, err)
	}
	if !has(o, qKey1080) || !has(o, QuarantineKey(qKey1080)) {
		t.Fatal("both copies must survive when the job is superseded")
	}
	if len(q.quarantined) != 0 || len(q.retries) != 0 || len(o.deleted) != 0 {
		t.Fatalf("superseded job changed state: %v %v %v", q.quarantined, q.retries, o.deleted)
	}
}

func TestQuarantineMissingEverywhereIsAbsentNotError(t *testing.T) {
	q := &fakeQuarantineQueue{jobs: []domain.MediaObject{quarantineJob(domain.QuarantinePending)}}
	qr, _ := newQuarantiner(q, newFakeObjects())
	if ok, err := qr.RunOnce(context.Background()); err != nil || !ok || len(q.quarantined) != 1 {
		t.Fatalf("RunOnce = %v, %v quarantined=%v", ok, err, q.quarantined)
	}
}
