package repository

import (
	"reflect"
	"strings"
	"testing"

	"zyad.cloud/internal/modules/asset/domain"
)

func TestBuildListQuery_EscapesLikeWildcards(t *testing.T) {
	listSQL, countSQL, args := buildListQuery("org-1", ListFilter{Search: `50%_a\b`})

	if !containsArg(args, `%50\%\_a\\b%`) {
		t.Fatalf("args = %#v, want escaped pattern", args)
	}
	for _, q := range []string{listSQL, countSQL} {
		if !strings.Contains(q, `ILIKE $2 ESCAPE '\'`) {
			t.Fatalf("sql missing ILIKE ... ESCAPE: %s", q)
		}
		if strings.Contains(q, "50%") {
			t.Fatalf("user text leaked into SQL: %s", q)
		}
	}
}

func TestBuildListQuery_SortWhitelist(t *testing.T) {
	cases := []struct{ sort, order, want string }{
		{"created_at; DROP TABLE x", "", "ORDER BY o.created_at DESC, o.id DESC"},
		{"name", "asc", "ORDER BY lower(o.filename) ASC, o.id ASC"},
		{"size", "desc", "ORDER BY o.size_bytes DESC, o.id DESC"},
		{"", "asc; --", "ORDER BY o.created_at DESC, o.id DESC"},
	}
	for _, c := range cases {
		listSQL, _, _ := buildListQuery("org-1", ListFilter{Sort: c.sort, Order: c.order})
		if !strings.Contains(listSQL, c.want) {
			t.Errorf("sort=%q order=%q: want %q in %s", c.sort, c.order, c.want, listSQL)
		}
		if strings.Contains(listSQL, "DROP") {
			t.Errorf("injection reached SQL: %s", listSQL)
		}
	}
}

func TestBuildListQuery_CategoryUsesMimeAny(t *testing.T) {
	listSQL, countSQL, args := buildListQuery("org-1", ListFilter{Category: domain.CategoryImage})
	want := domain.MimeTypesForCategory(domain.CategoryImage)
	if !containsArg(args, want) {
		t.Fatalf("args = %#v, want mime list %v", args, want)
	}
	for _, q := range []string{listSQL, countSQL} {
		if !strings.Contains(q, "o.mime_type = ANY($2)") {
			t.Fatalf("sql missing mime ANY: %s", q)
		}
	}
}

func TestBuildListQuery_NoLimitWhenZero(t *testing.T) {
	listSQL, countSQL, _ := buildListQuery("org-1", ListFilter{})
	if strings.Contains(listSQL, "LIMIT") || strings.Contains(listSQL, "OFFSET") {
		t.Fatalf("unexpected LIMIT/OFFSET: %s", listSQL)
	}
	if strings.Contains(countSQL, "LIMIT") || strings.Contains(countSQL, "ORDER BY") {
		t.Fatalf("count sql must not order/limit: %s", countSQL)
	}

	listSQL, _, args := buildListQuery("org-1", ListFilter{Limit: 20, Offset: 40})
	if !strings.Contains(listSQL, "LIMIT $2 OFFSET $3") {
		t.Fatalf("want LIMIT/OFFSET placeholders: %s", listSQL)
	}
	if !reflect.DeepEqual(args, []any{"org-1", 20, 40}) {
		t.Fatalf("args = %#v", args)
	}
}

func TestBuildListQuery_AlwaysScopesOrgAndSoftDelete(t *testing.T) {
	listSQL, countSQL, _ := buildListQuery("org-1", ListFilter{})
	for _, q := range []string{listSQL, countSQL} {
		if !strings.Contains(q, "o.organization_id = $1") || !strings.Contains(q, "o.deleted_at IS NULL") {
			t.Fatalf("missing org/soft-delete filter: %s", q)
		}
	}
}

func containsArg(args []any, want any) bool {
	for _, a := range args {
		if reflect.DeepEqual(a, want) {
			return true
		}
	}
	return false
}
