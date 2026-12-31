package service

import (
	"context"
	"errors"
	"io"
	"net/http"
	"strings"
	"testing"

	coreerrors "zyad.cloud/internal/core/errors"
	"zyad.cloud/internal/modules/talent/domain"
)

type fakeDocStorage struct{ DocumentStorage }

func (fakeDocStorage) Open(_ context.Context, _ string) (io.ReadCloser, string, error) {
	return io.NopCloser(strings.NewReader("isi")), "", nil
}

func statusOf(err error) int {
	var appErr *coreerrors.AppError
	if errors.As(err, &appErr) {
		return appErr.Status
	}
	if err != nil {
		return http.StatusInternalServerError
	}
	return http.StatusOK
}

func TestBatchContentAndMaterialsNeedEnrollment(t *testing.T) {
	repo := newFakeRepo()
	repo.materialsByID = map[string]domain.BatchMaterial{
		"tayang": {ID: "tayang", BatchID: "batch-1", Phase: domain.PhaseClass, IsPublished: true, PDFObjectKey: "a.pdf", ThumbnailObjectKey: "a.png"},
		"draf":   {ID: "draf", BatchID: "batch-1", PDFObjectKey: "b.pdf", ThumbnailObjectKey: "b.png"},
	}
	repo.appsByUser["terdaftar:batch-1"] = domain.Application{UserID: "terdaftar", BatchID: "batch-1", Status: domain.StatusAccepted}
	repo.appsByUser["ditolak:batch-1"] = domain.Application{UserID: "ditolak", BatchID: "batch-1", Status: domain.StatusRejected}
	repo.appsByUser["batch-lain:batch-2"] = domain.Application{UserID: "batch-lain", BatchID: "batch-2", Status: domain.StatusAccepted}

	svc := New(repo, nil, "https://talent.example.test")
	svc.docStorage = fakeDocStorage{}
	ctx := context.Background()

	for _, tc := range []struct {
		user, material string
		want           int
	}{
		{"terdaftar", "tayang", http.StatusOK},
		{"ditolak", "tayang", http.StatusForbidden},
		{"asing", "tayang", http.StatusForbidden},
		{"batch-lain", "tayang", http.StatusForbidden},
		{"terdaftar", "draf", http.StatusNotFound},
		{"terdaftar", "tidak-ada", http.StatusNotFound},
	} {
		if _, _, _, err := svc.OpenMyMaterialPDF(ctx, tc.user, tc.material); statusOf(err) != tc.want {
			t.Errorf("pdf %s/%s: got %d, want %d", tc.user, tc.material, statusOf(err), tc.want)
		}
		if _, _, err := svc.OpenMyMaterialThumbnail(ctx, tc.user, tc.material); statusOf(err) != tc.want {
			t.Errorf("thumbnail %s/%s: got %d, want %d", tc.user, tc.material, statusOf(err), tc.want)
		}
	}

	if _, _, _, err := svc.OpenMaterialPDF(ctx, "draf"); err != nil {
		t.Errorf("admin should open drafts: %v", err)
	}

	for user, want := range map[string]int{"terdaftar": http.StatusOK, "ditolak": http.StatusOK, "asing": http.StatusForbidden, "batch-lain": http.StatusForbidden} {
		if _, err := svc.GetMyBatchContent(ctx, user, "batch-1"); statusOf(err) != want {
			t.Errorf("content %s: got %d, want %d", user, statusOf(err), want)
		}
	}
}
