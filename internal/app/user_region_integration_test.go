//go:build integration

package app

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"testing"
	"time"

	coreerrors "zyad.cloud/internal/core/errors"
	regionrepo "zyad.cloud/internal/modules/region/repository"
	regionservice "zyad.cloud/internal/modules/region/service"
	"zyad.cloud/internal/modules/user/dto"
	userrepo "zyad.cloud/internal/modules/user/repository"
	userservice "zyad.cloud/internal/modules/user/service"
	"zyad.cloud/internal/platform/database/testutil"
)

// Review Focus #4: a regency/province code or an inactive district sent as the user's district is
// a 422 REGION_INVALID through the real adapter + region service + user repository, never a 500.
func TestUserRegionAdapterRejectsNonDistrictAndInactive(t *testing.T) {
	db := testutil.OpenTestDatabase(t)
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()

	const inactive = "32.16.98"
	if _, err := db.Exec(ctx, `
		INSERT INTO regions (code, parent_code, level, name, name_normalized, dataset_version, active)
		VALUES ($1, '32.16', 'district', 'Kecamatan Nonaktif Uji', 'nonaktif uji', 'test', false)
		ON CONFLICT (code) DO UPDATE SET active = false
	`, inactive); err != nil {
		t.Fatalf("insert inactive district: %v", err)
	}
	t.Cleanup(func() { _, _ = db.Exec(context.Background(), `DELETE FROM regions WHERE code = $1`, inactive) })

	repo := userrepo.NewUserRepository(db)
	svc := userservice.NewUserService(repo)
	svc.SetRegionValidator(userRegionValidator{svc: regionservice.NewRegionService(regionrepo.NewRegionRepository(db))})

	var userID string
	if err := db.QueryRow(ctx, `
		INSERT INTO users (name, email, username, status) VALUES ('Adapter User', $1, $1, 'active') RETURNING id
	`, fmt.Sprintf("adapter-%d@example.test", time.Now().UnixNano())).Scan(&userID); err != nil {
		t.Fatalf("insert user: %v", err)
	}
	t.Cleanup(func() { _, _ = db.Exec(context.Background(), `DELETE FROM users WHERE id = $1`, userID) })

	for _, code := range []string{"32", "32.16", inactive, "99.99.99", "bukan-kode"} {
		_, err := svc.SetSelfRegion(ctx, userID, dto.SetRegionRequest{RegionCode: code, Source: "manual"})
		var appErr *coreerrors.AppError
		if !errors.As(err, &appErr) || appErr.Code != "REGION_INVALID" || appErr.Status != http.StatusUnprocessableEntity {
			t.Fatalf("code %q: err = %#v, want 422 REGION_INVALID", code, err)
		}
	}

	got, err := svc.SetSelfRegion(ctx, userID, dto.SetRegionRequest{RegionCode: "32.16.04", Source: "gps"})
	if err != nil || got.Code != "32.16.04" || got.DistrictName == "" || got.RegencyName == "" || got.ProvinceName != "Jawa Barat" {
		t.Fatalf("valid district: %#v err = %v", got, err)
	}
	me, err := svc.GetMe(ctx, userID, "")
	if err != nil || me.Region == nil || *me.Region != got {
		t.Fatalf("GetMe region = %#v, want %#v (err %v)", me.Region, got, err)
	}
}
