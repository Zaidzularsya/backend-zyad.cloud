package service

import (
	"context"
	"errors"
	"log/slog"

	"github.com/jackc/pgx/v5"

	"zyad.cloud/internal/modules/landing/domain"
	"zyad.cloud/internal/modules/landing/repository"
	"zyad.cloud/internal/modules/landing/templates"
)

type seedAction int

const (
	seedSkip seedAction = iota
	seedInsert
	seedUpdate
)

// decideSeedAction menerapkan aturan spec §5.5.
func decideSeedAction(existing *domain.PageTemplate, s templates.Seed) seedAction {
	switch {
	case existing == nil:
		return seedInsert
	case existing.Source == domain.PageTemplateSourceAdmin:
		return seedSkip
	case existing.SeedModified:
		return seedSkip
	case existing.SeedVersion == nil || *existing.SeedVersion < s.Version:
		return seedUpdate
	}
	return seedSkip
}

// SeedPageTemplates memasukkan file seed ke DB secara idempoten. Seluruh run
// berada dalam advisory lock supaya beberapa instance yang start bersamaan
// tidak saling menimpa. Seed lama yang sudah dihapus dari binary (dan belum
// dimodifikasi admin) otomatis diarsipkan agar tidak memenuhi galeri template.
// Error per-seed dicatat; hanya kegagalan lock yang dikembalikan.
func SeedPageTemplates(ctx context.Context, repo repository.PlatformPageTemplateRepository, seeds []templates.Seed, log *slog.Logger) error {
	return repo.WithSeedLock(ctx, func(ctx context.Context) error {
		activeSlugs := make(map[string]bool, len(seeds))
		for _, s := range seeds {
			activeSlugs[s.Slug] = true
			if err := seedOne(ctx, repo, s, log); err != nil {
				log.Error("seed page template gagal", "slug", s.Slug, "error", err)
			}
		}
		if err := archiveRetiredSeeds(ctx, repo, activeSlugs, log); err != nil {
			log.Error("arsip seed template usang gagal", "error", err)
		}
		return nil
	})
}

func archiveRetiredSeeds(ctx context.Context, repo repository.PlatformPageTemplateRepository, activeSlugs map[string]bool, log *slog.Logger) error {
	existing, err := repo.List(ctx, repository.PageTemplateListFilter{IncludePlatformOnly: true})
	if err != nil {
		return err
	}
	archived := domain.PageTemplateStatusArchived
	for _, row := range existing {
		if row.Slug == "" || row.Source != domain.PageTemplateSourceSeed || row.SeedModified || row.Status == archived {
			continue
		}
		if activeSlugs[row.Slug] {
			continue
		}
		if _, err := repo.Update(ctx, row.ID, repository.UpdatePageTemplateParams{Status: &archived}); err != nil {
			log.Error("gagal mengarsipkan seed template usang", "slug", row.Slug, "error", err)
		}
	}
	return nil
}

func seedOne(ctx context.Context, repo repository.PlatformPageTemplateRepository, s templates.Seed, log *slog.Logger) error {
	var existing *domain.PageTemplate
	found, err := repo.FindBySlug(ctx, s.Slug)
	switch {
	case err == nil:
		existing = &found
	case !errors.Is(err, pgx.ErrNoRows):
		return err
	}

	html, css := SanitizeGrapesHTML(s.HTML), SanitizeGrapesCSS(s.CSS)
	platformOnly := LockPlatformOnly(html, s.PlatformOnly)
	version := s.Version

	switch decideSeedAction(existing, s) {
	case seedInsert:
		_, err := repo.Create(ctx, repository.CreatePageTemplateParams{
			Slug: s.Slug, Name: s.Name, Description: s.Description, Category: s.Category,
			SortOrder: s.SortOrder, Status: domain.PageTemplateStatusPublished,
			PlatformOnly: platformOnly, HTML: html, CSS: css,
			Source: domain.PageTemplateSourceSeed, SeedVersion: &version,
		})
		if errors.Is(err, repository.ErrPageTemplateSlugTaken) {
			return nil // instance lain menang balapan
		}
		return err
	case seedUpdate:
		_, err := repo.Update(ctx, existing.ID, repository.UpdatePageTemplateParams{
			Name: &s.Name, Description: &s.Description, Category: &s.Category, SortOrder: &s.SortOrder,
			PlatformOnly: &platformOnly, HTML: &html, CSS: &css, SeedVersion: &version,
		})
		return err
	default:
		if existing != nil && existing.Source == domain.PageTemplateSourceAdmin {
			log.Warn("page template seed slug dipakai template admin", "slug", s.Slug)
		}
	}
	return nil
}
