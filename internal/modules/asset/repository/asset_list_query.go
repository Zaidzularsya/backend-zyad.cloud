package repository

import (
	"fmt"
	"strings"

	"zyad.cloud/internal/modules/asset/domain"
)

// ListFilter: Sort ∈ created_at|name|size, Order ∈ asc|desc; nilai lain jatuh
// ke created_at/desc. Limit 0 berarti tanpa LIMIT/OFFSET.
type ListFilter struct {
	Search   string
	Category domain.Category
	Sort     string
	Order    string
	Limit    int
	Offset   int
}

type MimeTotal struct {
	MimeType  string `json:"mime_type"`
	Count     int64  `json:"count"`
	SizeBytes int64  `json:"size_bytes"`
}

var likeEscaper = strings.NewReplacer(`\`, `\\`, `%`, `\%`, `_`, `\_`)

// buildListQuery murni (tanpa DB). Teks pengguna hanya masuk sebagai argumen
// terparameter; fragmen ORDER BY hanya berasal dari whitelist.
func buildListQuery(orgID string, f ListFilter) (listSQL, countSQL string, args []any) {
	args = []any{orgID}
	where := "o.organization_id = $1 AND o.deleted_at IS NULL"

	if search := strings.TrimSpace(f.Search); search != "" {
		args = append(args, "%"+likeEscaper.Replace(search)+"%")
		where += fmt.Sprintf(` AND o.filename ILIKE $%d ESCAPE '\'`, len(args))
	}
	if f.Category.IsValid() {
		args = append(args, domain.MimeTypesForCategory(f.Category))
		where += fmt.Sprintf(" AND o.mime_type = ANY($%d)", len(args))
	}

	column := "o.created_at"
	switch f.Sort {
	case "name":
		column = "lower(o.filename)"
	case "size":
		column = "o.size_bytes"
	}
	direction := "DESC"
	if f.Order == "asc" {
		direction = "ASC"
	}

	countSQL = "SELECT count(*) FROM asset_objects o WHERE " + where

	// o.id sebagai tie-break supaya paginasi stabil saat nilai sort kembar.
	listSQL = `SELECT
			o.id, o.storage_key, o.filename, o.mime_type, o.size_bytes, o.class, o.label, o.created_by,
			o.created_at, o.updated_at, COALESCE(u.name, '')
		FROM asset_objects o
		LEFT JOIN users u ON u.id = o.created_by
		WHERE ` + where + `
		ORDER BY ` + column + " " + direction + ", o.id " + direction

	if f.Limit > 0 {
		if f.Offset < 0 {
			f.Offset = 0
		}
		args = append(args, f.Limit, f.Offset)
		listSQL += fmt.Sprintf(" LIMIT $%d OFFSET $%d", len(args)-1, len(args))
	}
	return listSQL, countSQL, args
}
