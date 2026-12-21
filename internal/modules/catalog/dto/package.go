package dto

import (
	"encoding/json"

	"zyad.cloud/internal/modules/catalog/domain"
)

type PackageFeature struct {
	FeatureKey string          `json:"feature_key" binding:"required,max=100"`
	Value      json.RawMessage `json:"value" binding:"required"`
}

type PackageRequest struct {
	Name         string            `json:"name"`
	Description  string            `json:"description"`
	TaxPercent   string            `json:"tax_percent"`
	MonthlyPrice string            `json:"monthly_price"`
	AnnualPrice  *string           `json:"annual_price"`
	IsPublic     bool              `json:"is_public"`
	Features     []PackageFeature  `json:"features" binding:"omitempty,dive"`
	CardTexts    map[string]string `json:"card_texts"`
}

type PackageRestoreRequest struct {
	ProductIDs []string `json:"product_ids" binding:"required,min=1,max=10,dive,uuid"`
}

type PackageResponse struct {
	ID           string            `json:"id"`
	Name         string            `json:"name"`
	Description  string            `json:"description"`
	TaxPercent   string            `json:"tax_percent"`
	MonthlyPrice string            `json:"monthly_price"`
	AnnualPrice  *string           `json:"annual_price"`
	IsPublic     bool              `json:"is_public"`
	System       string            `json:"system"`
	Features     []PackageFeature  `json:"features"`
	CardTexts    map[string]string `json:"card_texts"`
	// Synced: jumlah workspace yang ikut diperbarui; hanya untuk set akses dasar.
	Synced *int `json:"synced,omitempty"`
}

type PackageListResponse struct {
	Packages []PackageResponse `json:"packages"`
	BaseSets []PackageResponse `json:"base_sets"`
}

func PackageFromDomain(p domain.Package) PackageResponse {
	features := make([]PackageFeature, 0, len(p.Features))
	for _, f := range p.Features {
		features = append(features, PackageFeature{FeatureKey: f.FeatureKey, Value: f.Value})
	}
	texts := p.CardTexts
	if texts == nil {
		texts = map[string]string{}
	}
	return PackageResponse{ID: p.ID, Name: p.Name, Description: p.Description, TaxPercent: p.TaxPercent, MonthlyPrice: p.MonthlyPrice,
		AnnualPrice: p.AnnualPrice, IsPublic: p.IsPublic, System: p.System, Features: features, CardTexts: texts}
}

func PackagesFromDomain(list []domain.Package) []PackageResponse {
	out := make([]PackageResponse, 0, len(list))
	for _, p := range list {
		out = append(out, PackageFromDomain(p))
	}
	return out
}
