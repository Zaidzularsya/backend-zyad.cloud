-- Registers mikrotik.max_routers so ISP subscription packages can cap the number
-- of MikroTik routers per tenant (Starter = 1, Bisnis = 5, Skala ISP = 20).
-- Listed in uncappedWhenAbsentQuotaKeys so existing pilot/contract tenants that
-- hold mikrotik.enabled without a router cap row remain uncapped.
INSERT INTO product_features (
	feature_key, module, name, description, value_type, unit, reset_strategy, is_active, tenant_offerable, created_at, updated_at
)
VALUES
	('mikrotik.max_routers', 'mikrotik', 'Maximum MikroTik routers', 'Maximum number of MikroTik routers that can be registered in one workspace', 'integer', 'router', 'never', true, false, now(), now())
ON CONFLICT (feature_key)
DO UPDATE SET
	module = EXCLUDED.module,
	name = EXCLUDED.name,
	description = EXCLUDED.description,
	value_type = EXCLUDED.value_type,
	unit = EXCLUDED.unit,
	reset_strategy = EXCLUDED.reset_strategy,
	is_active = EXCLUDED.is_active,
	tenant_offerable = EXCLUDED.tenant_offerable,
	updated_at = now();
