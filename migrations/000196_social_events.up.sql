-- Append-only behaviour events, partitioned monthly. No FKs: partitions are dropped by age and
-- events must survive user/post deletion for aggregate analysis.
CREATE TABLE IF NOT EXISTS social_events (
	user_id uuid NULL,
	post_id uuid NULL,
	type text NOT NULL,
	surface text NULL,
	dwell_ms integer NULL,
	created_at timestamptz NOT NULL DEFAULT now()
) PARTITION BY RANGE (created_at);

CREATE TABLE IF NOT EXISTS social_events_default PARTITION OF social_events DEFAULT;

-- Current month and the next 2 months, relative to migration run time (UTC month boundaries).
DO $$
DECLARE
	m date;
	i int;
BEGIN
	FOR i IN 0..2 LOOP
		m := (date_trunc('month', now() AT TIME ZONE 'UTC') + make_interval(months => i))::date;
		EXECUTE format(
			'CREATE TABLE IF NOT EXISTS %I PARTITION OF social_events FOR VALUES FROM (%L) TO (%L)',
			'social_events_' || to_char(m, 'YYYYMM'),
			(m::timestamp AT TIME ZONE 'UTC'),
			((m + interval '1 month')::timestamp AT TIME ZONE 'UTC')
		);
	END LOOP;
END $$;

CREATE INDEX IF NOT EXISTS idx_social_events_post ON social_events (post_id, created_at);
