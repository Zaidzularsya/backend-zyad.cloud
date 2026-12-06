package handler

import (
	"strconv"
	"strings"

	"github.com/gin-gonic/gin"

	"zyad.cloud/internal/modules/asset/domain"
	"zyad.cloud/internal/modules/asset/service"
)

// parseListQuery membaca filter daftar file. paged=true bila klien mengirim
// page atau per_page; tanpa keduanya endpoint tetap berperilaku lama (array
// tanpa meta) supaya konsumen lama tidak rusak.
func parseListQuery(c *gin.Context) (params service.ListObjectsParams, paged bool) {
	_, hasPage := c.GetQuery("page")
	_, hasPerPage := c.GetQuery("per_page")
	paged = hasPage || hasPerPage

	params.Search = strings.TrimSpace(c.Query("q"))
	params.Page, _ = strconv.Atoi(c.Query("page"))
	params.PerPage, _ = strconv.Atoi(c.Query("per_page"))

	// Nilai tak dikenal dibuang di sini; service/repo yang menentukan default.
	if category := domain.Category(c.Query("category")); category.IsValid() {
		params.Category = category
	}
	switch sort := c.Query("sort"); sort {
	case "created_at", "name", "size":
		params.Sort = sort
	}
	switch order := strings.ToLower(c.Query("order")); order {
	case "asc", "desc":
		params.Order = order
	}
	return params, paged
}
