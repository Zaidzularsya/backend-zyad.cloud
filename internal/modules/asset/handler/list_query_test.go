package handler

import (
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/gin-gonic/gin"

	"zyad.cloud/internal/modules/asset/domain"
	"zyad.cloud/internal/modules/asset/service"
)

func queryContext(rawQuery string) *gin.Context {
	gin.SetMode(gin.TestMode)
	c, _ := gin.CreateTestContext(httptest.NewRecorder())
	c.Request = httptest.NewRequest(http.MethodGet, "/admin/storage/objects?"+rawQuery, nil)
	return c
}

func TestParseListQuery_Defaults(t *testing.T) {
	params, paged := parseListQuery(queryContext(""))
	if paged {
		t.Fatal("paged = true, want false without page/per_page")
	}
	if params != (service.ListObjectsParams{}) {
		t.Fatalf("params = %+v, want zero value", params)
	}
}

func TestParseListQuery_PagedWhenPageGiven(t *testing.T) {
	for _, raw := range []string{"page=2", "per_page=10"} {
		if _, paged := parseListQuery(queryContext(raw)); !paged {
			t.Fatalf("%q: paged = false, want true", raw)
		}
	}
	params, paged := parseListQuery(queryContext("page=3&per_page=50&category=image&sort=size&order=ASC"))
	if !paged || params.Page != 3 || params.PerPage != 50 ||
		params.Category != domain.CategoryImage || params.Sort != "size" || params.Order != "asc" {
		t.Fatalf("params = %+v paged = %v", params, paged)
	}
	params, _ = parseListQuery(queryContext("page=abc"))
	if params.Page != 0 {
		t.Fatalf("invalid page = %d, want 0", params.Page)
	}
}

func TestParseListQuery_IgnoresUnknownSortAndCategory(t *testing.T) {
	params, _ := parseListQuery(queryContext("sort=name;DROP+TABLE+x&order=sideways&category=malware"))
	if params.Sort != "" || params.Order != "" || params.Category != "" {
		t.Fatalf("unknown values leaked: %+v", params)
	}
}

func TestParseListQuery_TrimsSearch(t *testing.T) {
	params, _ := parseListQuery(queryContext("q=++kontrak+2026++"))
	if params.Search != "kontrak 2026" {
		t.Fatalf("Search = %q", params.Search)
	}
}
