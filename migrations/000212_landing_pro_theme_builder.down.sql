DELETE FROM product_features
WHERE feature_key = 'landing.pro_themes';

ALTER TABLE landing_pages
	DROP CONSTRAINT IF EXISTS landing_pages_builder_check;

ALTER TABLE landing_pages
	ADD CONSTRAINT landing_pages_builder_check CHECK (builder IN ('sections', 'grapesjs'));
