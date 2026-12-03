//go:build integration

package handler_test

import (
	"context"
	"fmt"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/gin-gonic/gin"

	"zyad.cloud/internal/core/middleware"
	permissionrepo "zyad.cloud/internal/core/permission/repository"
	permissionservice "zyad.cloud/internal/core/permission/service"
	"zyad.cloud/internal/modules/social"
	"zyad.cloud/internal/modules/social/handler"
	"zyad.cloud/internal/platform/database/testutil"
)

// roleAuth maps the bearer token to a user id.
type roleAuth map[string]string

func (r roleAuth) AuthenticateAccessToken(_ context.Context, token string) (middleware.AuthenticatedUser, error) {
	return middleware.AuthenticatedUser{ID: r[token], EmailVerified: true}, nil
}

// TestModerationRequiresGlobalPermission runs the real permission service: a
// tenant owner (organization-level organization_owner, which carries
// social.moderate) is denied on every moderation route; a super admin
// (global role) is allowed.
func TestModerationRequiresGlobalPermission(t *testing.T) {
	db := testutil.OpenTestDatabase(t)
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()

	var orgID, ownerID, adminID string
	suffix := strings.ReplaceAll(testutil.UniqueCode("modperm"), ".", "-")
	if err := db.QueryRow(ctx, `INSERT INTO organizations (type, slug, name, status, data_placement)
		VALUES ('customer', $1, $1, 'active', 'shared') RETURNING id::text`, "mp-"+suffix).Scan(&orgID); err != nil {
		t.Fatal(err)
	}
	for _, dst := range []*string{&ownerID, &adminID} {
		if err := db.QueryRow(ctx, `INSERT INTO users (name, email, status) VALUES ('Perm Test', $1, 'active') RETURNING id::text`,
			fmt.Sprintf("mp-%s@x.test", testutil.UniqueCode("mp"))).Scan(dst); err != nil {
			t.Fatal(err)
		}
	}
	t.Cleanup(func() {
		c, cc := context.WithTimeout(context.Background(), 10*time.Second)
		defer cc()
		_, _ = db.Exec(c, `DELETE FROM user_roles WHERE user_id = ANY($1::uuid[])`, []string{ownerID, adminID})
		_, _ = db.Exec(c, `DELETE FROM users WHERE id = ANY($1::uuid[])`, []string{ownerID, adminID})
		_, _ = db.Exec(c, `DELETE FROM organizations WHERE id = $1::uuid`, orgID)
	})
	if _, err := db.Exec(ctx, `INSERT INTO user_roles (user_id, role_id, organization_id)
		SELECT $1::uuid, id, $2::uuid FROM roles WHERE slug = 'organization_owner'`, ownerID, orgID); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(ctx, `INSERT INTO user_roles (user_id, role_id, organization_id)
		SELECT $1::uuid, id, NULL FROM roles WHERE slug = 'super_admin'`, adminID); err != nil {
		t.Fatal(err)
	}

	checker := permissionservice.New(permissionrepo.New(db))
	// Guard against a vacuous test: the owner really holds social.moderate inside the tenant.
	if err := checker.CanOrganization(ctx, ownerID, orgID, []string{"social.moderate"}); err != nil {
		t.Fatalf("owner lacks tenant social.moderate: %v", err)
	}
	if err := checker.Can(ctx, ownerID, []string{"platform.social.moderate"}); err == nil {
		t.Fatal("owner unexpectedly holds platform.social.moderate globally")
	}
	gin.SetMode(gin.TestMode)
	engine := gin.New()
	api := engine.Group("/api/v1")
	protected := api.Group("")
	protected.Use(middleware.Authenticate(roleAuth{"owner": ownerID, "admin": adminID}))
	fake := &fakeModerationAPI{content: "bytes"}
	h := handler.NewModerationHandler(fake)
	social.RegisterRoutes(api, protected, social.Handlers{Moderation: h})
	h.RegisterRoutes(protected, checker)

	for _, r := range moderationRoutes {
		if w := do(engine, r.method, r.path, r.body, "owner"); w.Code != http.StatusForbidden {
			t.Fatalf("tenant owner %s %s = %d, want 403", r.method, r.path, w.Code)
		}
	}
	if len(fake.calls) != 0 {
		t.Fatalf("service reached by tenant owner: %v", fake.calls)
	}
	if w := do(engine, purgeRoute.method, purgeRoute.path, purgeRoute.body, "owner"); w.Code != http.StatusForbidden {
		t.Fatalf("tenant owner purge = %d, want 403", w.Code)
	}
	if w := do(engine, purgeRoute.method, purgeRoute.path, purgeRoute.body, "admin"); w.Code != http.StatusAccepted {
		t.Fatalf("super admin purge = %d %s, want 202", w.Code, w.Body.String())
	}
	for _, r := range moderationRoutes {
		if w := do(engine, r.method, r.path, r.body, "admin"); w.Code != http.StatusOK && w.Code != http.StatusNoContent {
			t.Fatalf("super admin %s %s = %d %s", r.method, r.path, w.Code, w.Body.String())
		}
	}
}
