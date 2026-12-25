package app

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"sort"
	"strings"

	"github.com/jackc/pgx/v5"

	"zyad.cloud/internal/config"
	coretenant "zyad.cloud/internal/core/tenant"
	catalogdomain "zyad.cloud/internal/modules/catalog/domain"
	catalogrepo "zyad.cloud/internal/modules/catalog/repository"
	catalogservice "zyad.cloud/internal/modules/catalog/service"
	organizationservice "zyad.cloud/internal/modules/organization/service"
	productrepo "zyad.cloud/internal/modules/product/repository"
	"zyad.cloud/internal/platform/database"
	"zyad.cloud/internal/shared/pricing"
)

// unusedFeatureKeys terdaftar di registry tetapi tidak ditegakkan modul mana pun: menjualnya berarti
// menjanjikan sesuatu yang tidak terjadi. Dilepas dari produk platform lalu dinonaktifkan.
var unusedFeatureKeys = []string{
	"automation.enabled", "automation.max_runs_per_month", "crm.import_export", "domain.ssl_auto_provision",
	"landing.analytics", "landing.remove_branding", "membership.enabled", "membership.max_members",
	"pos.enabled", "pos.max_products", "roles.custom_roles", "whatsapp.max_messages_per_month",
}

const featureStorageBytes = "storage.max_bytes"

type baseWorkspace struct {
	ID, Slug string
	Kind     workspaceKind
	// Active: key yang punya baris aktif dari sumber selain 'base'.
	Active       map[string]bool
	StorageBytes int64
}

// workspaceBasePlan: dampak akses dasar pada satu workspace, dibanding aksesnya tanpa baris 'base'.
type workspaceBasePlan struct {
	Workspace baseWorkspace
	Gains     []string // fitur yang sebelumnya tidak aktif
	NewLimits []string // kuota yang sebelumnya tanpa batas
	// OverStorage: file yang tersimpan sudah melebihi batas dasar; upload baru akan ditolak.
	OverStorage bool
}

// tenantContractMove: contract milik tenant yang masih tersimpan sebagai contract platform.
type tenantContractMove struct{ OrgID, OrgSlug, ContractID string }

type productFeatureDrop struct {
	SKU  string
	Keys []string
}

type baseAccessPlan struct {
	Workspaces     []workspaceBasePlan
	Moves          []tenantContractMove
	OrphanRefs     []tenantContractMove // contract tidak ditemukan di organisasi mana pun; dibiarkan
	Drops          []productFeatureDrop
	MissingBaseSet []string
}

type dbBaseAccessStore struct{ db *database.Pool }

// withOrg menjalankan fn dalam transaksi ber-scope RLS organisasi itu.
func (s dbBaseAccessStore) withOrg(ctx context.Context, organizationID string, fn func(pgx.Tx) error) error {
	tx, err := s.db.Begin(ctx)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback(context.WithoutCancel(ctx)) }()
	if _, err := tx.Exec(ctx, "SELECT set_config('app.organization_id', $1, true)", organizationID); err != nil {
		return err
	}
	if err := fn(tx); err != nil {
		return err
	}
	return tx.Commit(ctx)
}

func (s dbBaseAccessStore) ListWorkspaces(ctx context.Context) ([]baseWorkspace, error) {
	rows, err := s.db.Query(ctx, `
		SELECT o.id::text, o.slug, `+workspaceKindSQL+`,
			COALESCE(array_agg(DISTINCT e.feature_key) FILTER (WHERE e.feature_key IS NOT NULL), '{}')
		FROM organizations o
		LEFT JOIN organization_entitlements e ON e.organization_id = o.id AND e.source <> 'base' AND e.status = 'active'
			AND e.effective_from <= now() AND (e.effective_until IS NULL OR e.effective_until > now())
		WHERE o.type = 'customer' AND o.deleted_at IS NULL
		GROUP BY o.id ORDER BY o.slug`)
	if err != nil {
		return nil, fmt.Errorf("list workspaces: %w", err)
	}
	defer rows.Close()
	var out []baseWorkspace
	for rows.Next() {
		w := baseWorkspace{Active: map[string]bool{}}
		var keys []string
		if err := rows.Scan(&w.ID, &w.Slug, &w.Kind, &keys); err != nil {
			return nil, err
		}
		for _, k := range keys {
			w.Active[k] = true
		}
		out = append(out, w)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	for i := range out {
		err := s.withOrg(ctx, out[i].ID, func(tx pgx.Tx) error {
			return tx.QueryRow(ctx, `SELECT COALESCE(SUM(size_bytes), 0)::bigint FROM asset_objects
				WHERE organization_id = $1 AND deleted_at IS NULL`, out[i].ID).Scan(&out[i].StorageBytes)
		})
		if err != nil {
			return nil, fmt.Errorf("org %s: storage usage: %w", out[i].Slug, err)
		}
	}
	return out, nil
}

// planBaseAccess menghitung dampak tanpa menulis apa pun.
func planBaseAccess(workspaces []baseWorkspace, sets map[workspaceKind][]catalogdomain.ProductFeature) ([]workspaceBasePlan, error) {
	out := make([]workspaceBasePlan, 0, len(workspaces))
	for _, w := range workspaces {
		plan := workspaceBasePlan{Workspace: w}
		for _, f := range sets[baseKind(w.Kind)] {
			if w.Active[f.FeatureKey] {
				continue
			}
			if organizationservice.IsUncappedWhenAbsent(f.FeatureKey) || f.FeatureKey == featureStorageBytes {
				plan.NewLimits = append(plan.NewLimits, f.FeatureKey)
			} else {
				plan.Gains = append(plan.Gains, f.FeatureKey)
			}
			if f.FeatureKey == featureStorageBytes {
				var limit int64
				if err := json.Unmarshal(f.Value, &limit); err != nil {
					return nil, fmt.Errorf("feature %s: %w", f.FeatureKey, err)
				}
				plan.OverStorage = w.StorageBytes > limit
			}
		}
		out = append(out, plan)
	}
	return out, nil
}

// contractMoves memisahkan contract tenant dari contract platform. RLS menutup contract organisasi lain,
// jadi tiap calon penjual ditanya satu per satu.
func (s dbBaseAccessStore) contractMoves(ctx context.Context, platformID string) (moves, orphans []tenantContractMove, err error) {
	rows, err := s.db.Query(ctx, `
		SELECT DISTINCT e.organization_id::text, o.slug, e.source_reference
		FROM organization_entitlements e JOIN organizations o ON o.id = e.organization_id
		WHERE e.source = 'contract' AND e.status = 'active' AND COALESCE(e.source_reference, '') <> ''
		ORDER BY 2, 3`)
	if err != nil {
		return nil, nil, fmt.Errorf("list contract entitlements: %w", err)
	}
	var all []tenantContractMove
	for rows.Next() {
		var m tenantContractMove
		if err := rows.Scan(&m.OrgID, &m.OrgSlug, &m.ContractID); err != nil {
			rows.Close()
			return nil, nil, err
		}
		all = append(all, m)
	}
	rows.Close()
	if err := rows.Err(); err != nil || len(all) == 0 {
		return nil, nil, err
	}
	refs := make([]string, len(all))
	for i, m := range all {
		refs[i] = m.ContractID
	}
	sellers, err := s.organizationIDs(ctx)
	if err != nil {
		return nil, nil, err
	}
	owner := map[string]string{}
	for _, seller := range sellers {
		err := s.withOrg(ctx, seller, func(tx pgx.Tx) error {
			found, err := tx.Query(ctx, `SELECT id::text FROM receivable_contracts WHERE organization_id = $1 AND id::text = ANY($2)`, seller, refs)
			if err != nil {
				return err
			}
			defer found.Close()
			for found.Next() {
				var id string
				if err := found.Scan(&id); err != nil {
					return err
				}
				owner[id] = seller
			}
			return found.Err()
		})
		if err != nil {
			return nil, nil, fmt.Errorf("find contract owners: %w", err)
		}
	}
	for _, m := range all {
		switch seller, ok := owner[m.ContractID]; {
		case !ok:
			orphans = append(orphans, m)
		case seller != platformID:
			moves = append(moves, m)
		}
	}
	return moves, orphans, nil
}

func (s dbBaseAccessStore) organizationIDs(ctx context.Context) ([]string, error) {
	rows, err := s.db.Query(ctx, `SELECT id::text FROM organizations ORDER BY id`)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, pgx.RowTo[string])
}

func (s dbBaseAccessStore) unusedFeatureDrops(ctx context.Context, platformID string) ([]productFeatureDrop, error) {
	var out []productFeatureDrop
	err := s.withOrg(ctx, platformID, func(tx pgx.Tx) error {
		rows, err := tx.Query(ctx, `
			SELECT COALESCE(p.sku, p.name), array_agg(f.feature_key::text ORDER BY f.feature_key)
			FROM catalog_product_features f JOIN catalog_products p ON p.id = f.product_id AND p.organization_id = f.organization_id
			WHERE f.organization_id = $1 AND p.deleted_at IS NULL AND f.feature_key = ANY($2)
			GROUP BY p.id ORDER BY 1`, platformID, unusedFeatureKeys)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var d productFeatureDrop
			if err := rows.Scan(&d.SKU, &d.Keys); err != nil {
				return err
			}
			out = append(out, d)
		}
		return rows.Err()
	})
	return out, err
}

func (s dbBaseAccessStore) retireUnusedFeatures(ctx context.Context, platformID string) error {
	return s.withOrg(ctx, platformID, func(tx pgx.Tx) error {
		if _, err := tx.Exec(ctx, `DELETE FROM catalog_product_features WHERE organization_id = $1 AND feature_key = ANY($2)`, platformID, unusedFeatureKeys); err != nil {
			return err
		}
		_, err := tx.Exec(ctx, `UPDATE product_features SET is_active = false, updated_at = now() WHERE feature_key = ANY($1) AND is_active`, unusedFeatureKeys)
		return err
	})
}

func (s dbBaseAccessStore) moveTenantContract(ctx context.Context, m tenantContractMove) error {
	_, err := s.db.Exec(ctx, `UPDATE organization_entitlements SET source = 'tenant_contract', updated_at = now()
		WHERE organization_id = $1 AND source = 'contract' AND source_reference = $2`, m.OrgID, m.ContractID)
	return err
}

// baseSetProducts: nama yang tampil di console untuk kedua set dasar.
var baseSetProducts = []struct {
	Kind              workspaceKind
	Name, Description string
}{
	{workspaceTenant, "Dasar Tenant", "Selalu dimiliki setiap workspace tenant, apa pun paketnya."},
	{workspaceTenantCustomer, "Dasar Pelanggan", "Selalu dimiliki pelanggan yang membeli produk dari tenant."},
}

// SyncBaseAccess menyamakan semua workspace jenis itu dengan isi set dasarnya; dipanggil setelah set diubah.
func (s baseAccessSyncer) SyncBaseAccess(ctx context.Context, sku string) (int, error) {
	workspaces, err := s.store.ListWorkspaces(ctx)
	if err != nil {
		return 0, err
	}
	done := 0
	for _, w := range workspaces {
		if setSKU, _, ok := baseSetFor(w.Kind); !ok || setSKU != sku { // termasuk pelanggan tenant yang memakai paket Zyad
			continue
		}
		if err := s.provisioner.provisionBase(ctx, w.ID, w.Kind); err != nil {
			return done, fmt.Errorf("org %s: %w", w.Slug, err)
		}
		done++
	}
	return done, nil
}

type baseAccessSyncer struct {
	store       dbBaseAccessStore
	provisioner defaultAccessProvisioner
}

// RunBaseAccess menyiapkan akses dasar untuk data yang sudah ada. apply=false hanya mencetak dampaknya.
// Idempoten: apply kedua tidak mengubah apa pun.
func RunBaseAccess(ctx context.Context, cfg config.Config, db *database.Pool, apply bool, out io.Writer) error {
	store := dbBaseAccessStore{db: db}
	provisioner := workerDefaultAccess(cfg, db)
	scope, err := provisioner.scopes.PlatformScope(ctx)
	if err != nil {
		return fmt.Errorf("resolve platform scope: %w", err)
	}
	platformID := scope.OrganizationID()

	var plan baseAccessPlan
	sets := map[workspaceKind][]catalogdomain.ProductFeature{}
	for _, set := range baseSetProducts {
		sku, fallback, _ := baseSetFor(set.Kind)
		product, err := provisioner.products.FindBySKU(ctx, scope, sku)
		switch {
		case isProductNotFound(err):
			plan.MissingBaseSet = append(plan.MissingBaseSet, set.Name)
			sets[set.Kind] = fallback
		case err != nil:
			return err
		default:
			sets[set.Kind] = product.Features
		}
	}
	workspaces, err := store.ListWorkspaces(ctx)
	if err != nil {
		return err
	}
	if plan.Workspaces, err = planBaseAccess(workspaces, sets); err != nil {
		return err
	}
	if plan.Moves, plan.OrphanRefs, err = store.contractMoves(ctx, platformID); err != nil {
		return err
	}
	if plan.Drops, err = store.unusedFeatureDrops(ctx, platformID); err != nil {
		return fmt.Errorf("find unused features: %w", err)
	}
	writeBaseAccessReport(out, plan, apply)
	if !apply {
		return nil
	}

	botID, err := (&botUser{db: db, email: cfg.SelfServe.BotEmail}).ID(ctx)
	if err != nil {
		return err
	}
	if err := createMissingBaseSets(ctx, db, scope, provisioner.products, botID); err != nil {
		return err
	}
	if err := store.retireUnusedFeatures(ctx, platformID); err != nil {
		return fmt.Errorf("retire unused features: %w", err)
	}
	// Contract tenant dipindah lebih dulu supaya tidak lagi menghalangi paket Free workspace itu dan tidak
	// lagi terbaca sebagai paket Zyad.
	for _, m := range plan.Moves {
		if err := store.moveTenantContract(ctx, m); err != nil {
			return fmt.Errorf("org %s: move tenant contract: %w", m.OrgSlug, err)
		}
	}
	moved := map[string]bool{}
	for _, m := range plan.Moves {
		moved[m.OrgID] = true
	}
	done := 0
	for _, w := range workspaces {
		// Paket Free hanya untuk tenant yang selama ini terhalang contract tenant; workspace lain sudah
		// memegang paketnya sendiri dan tidak disentuh.
		grant := func() error { return provisioner.provisionBase(ctx, w.ID, w.Kind) }
		if moved[w.ID] {
			grant = func() error { return provisioner.ProvisionDefaultAccess(ctx, w.ID) }
		}
		if err := grant(); err != nil {
			fmt.Fprintf(out, "\nGAGAL SEBAGIAN: %d/%d workspace selesai; jalankan ulang setelah diperbaiki\n", done, len(workspaces))
			return fmt.Errorf("org %s: %w", w.Slug, err)
		}
		done++
	}
	fmt.Fprintf(out, "\nAPPLIED: %d workspace punya akses dasar\n", done)
	return nil
}

func createMissingBaseSets(ctx context.Context, db *database.Pool, scope coretenant.Scope, products defaultAccessProducts, botID string) error {
	svc := catalogservice.NewProductService(catalogrepo.NewProductRepository(db), catalogFeatureRegistry{features: productrepo.NewFeatureRepository(db)})
	for _, set := range baseSetProducts {
		sku, features, _ := baseSetFor(set.Kind)
		if _, err := products.FindBySKU(ctx, scope, sku); err == nil {
			continue
		} else if !isProductNotFound(err) {
			return err
		}
		values := make([]catalogrepo.FeatureValue, len(features))
		for i, f := range features {
			values[i] = catalogrepo.FeatureValue{FeatureKey: f.FeatureKey, Value: f.Value, Position: f.Position}
		}
		if _, err := svc.Create(ctx, scope, catalogservice.ProductInput{
			SKU: sku, Name: set.Name, Description: set.Description, Unit: "paket", IsActive: true, Platform: true, Features: values,
			Pricing: pricing.Attributes{ChargeType: pricing.Recurring, Frequency: pricing.Monthly, PaymentTiming: pricing.Prepaid},
		}, botID); err != nil {
			return fmt.Errorf("create %s: %w", set.Name, err)
		}
	}
	return nil
}

func writeBaseAccessReport(w io.Writer, plan baseAccessPlan, apply bool) {
	if apply {
		fmt.Fprintln(w, "MODE: APPLY")
	} else {
		fmt.Fprintln(w, "MODE: DRY-RUN (tidak ada yang ditulis; tambahkan --apply untuk menjalankan)")
	}
	if len(plan.MissingBaseSet) > 0 {
		fmt.Fprintf(w, "\nSet dasar yang akan dibuat: %s\n", strings.Join(plan.MissingBaseSet, ", "))
	}

	fmt.Fprintf(w, "\nWorkspace: %d\n", len(plan.Workspaces))
	over := 0
	for _, p := range plan.Workspaces {
		if p.OverStorage {
			over++
		}
		fmt.Fprintf(w, "  %s [%s]\n", p.Workspace.Slug, kindLabel(p.Workspace.Kind))
		if len(p.Gains) > 0 {
			fmt.Fprintf(w, "    fitur baru     : %s\n", strings.Join(p.Gains, ", "))
		}
		if len(p.NewLimits) > 0 {
			fmt.Fprintf(w, "    kini dibatasi  : %s\n", strings.Join(p.NewLimits, ", "))
		}
		if p.OverStorage {
			fmt.Fprintf(w, "    MELEWATI BATAS : sudah menyimpan %d MB; upload baru akan ditolak\n", p.Workspace.StorageBytes/(1024*1024))
		}
	}
	fmt.Fprintf(w, "\nMelewati batas penyimpanan dasar: %d\n", over)

	fmt.Fprintf(w, "\nContract tenant yang dipisah dari contract Zyad: %d\n", len(plan.Moves))
	for _, m := range plan.Moves {
		fmt.Fprintf(w, "  %s contract %s\n", m.OrgSlug, m.ContractID)
	}
	if len(plan.OrphanRefs) > 0 {
		fmt.Fprintf(w, "Contract tidak ditemukan, dibiarkan: %d\n", len(plan.OrphanRefs))
		for _, m := range plan.OrphanRefs {
			fmt.Fprintf(w, "  %s contract %s\n", m.OrgSlug, m.ContractID)
		}
	}

	fmt.Fprintf(w, "\nProduk yang memuat fitur belum bekerja: %d\n", len(plan.Drops))
	sort.Slice(plan.Drops, func(i, j int) bool { return plan.Drops[i].SKU < plan.Drops[j].SKU })
	for _, d := range plan.Drops {
		fmt.Fprintf(w, "  %s: %s\n", d.SKU, strings.Join(d.Keys, ", "))
	}
}

// baseKind: jenis yang memiliki set dasar untuk workspace itu.
func baseKind(kind workspaceKind) workspaceKind {
	if kind == workspacePaidCustomer {
		return workspaceTenant
	}
	return kind
}

func kindLabel(kind workspaceKind) string {
	switch kind {
	case workspaceTenantCustomer:
		return "pelanggan tenant"
	case workspacePaidCustomer:
		return "pelanggan tenant dengan paket Zyad"
	}
	return "tenant"
}
