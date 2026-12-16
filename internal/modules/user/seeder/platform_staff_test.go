package seeder

import (
	"context"
	"errors"
	"testing"
)

func TestSeedPlatformStaffValidation(t *testing.T) {
	ctx := context.Background()

	_, err := SeedPlatformStaff(ctx, nil, PlatformStaffSeedConfig{Password: "long-enough-password", AppEnv: "production"})
	if !errors.Is(err, ErrStaffSeedRefusedInProduction) {
		t.Fatalf("production: expected ErrStaffSeedRefusedInProduction, got %v", err)
	}

	for _, pw := range []string{"", "12345678901"} {
		_, err := SeedPlatformStaff(ctx, nil, PlatformStaffSeedConfig{Password: pw, AppEnv: "development"})
		if !errors.Is(err, ErrStaffPasswordRequired) {
			t.Fatalf("password %q: expected ErrStaffPasswordRequired, got %v", pw, err)
		}
	}
}
