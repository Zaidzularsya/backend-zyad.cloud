-- Adds the 'pro_theme' landing page builder (paid non-editor engineered Vue
-- themes configured via structured forms) and registers its entitlement key
-- `landing.pro_themes` in product_features.

ALTER TABLE landing_pages
	DROP CONSTRAINT IF EXISTS landing_pages_builder_check;

ALTER TABLE landing_pages
	ADD CONSTRAINT landing_pages_builder_check CHECK (builder IN ('sections', 'grapesjs', 'pro_theme'));

INSERT INTO product_features (
	feature_key, module, name, description, value_type, unit, reset_strategy, is_active, tenant_offerable, created_at, updated_at
)
VALUES
	('landing.pro_themes', 'landing', 'Tema Pro Non-Editor', 'Membuat landing page berbasis Tema Pro Vue tanpa drag-and-drop', 'boolean', NULL, 'never', true, false, now(), now())
ON CONFLICT (feature_key)
DO UPDATE SET
	module = EXCLUDED.module,
	name = EXCLUDED.name,
	description = EXCLUDED.description,
	value_type = EXCLUDED.value_type,
	unit = EXCLUDED.unit,
	reset_strategy = EXCLUDED.reset_strategy,
	is_active = true,
	updated_at = now();
