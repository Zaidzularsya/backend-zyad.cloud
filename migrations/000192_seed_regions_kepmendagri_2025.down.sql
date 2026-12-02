-- Order matters: children first, so the parent_code FK is never violated mid-statement.
DELETE FROM regions WHERE dataset_version = 'kepmendagri-300.2.2-2138-2025' AND level = 'district';
DELETE FROM regions WHERE dataset_version = 'kepmendagri-300.2.2-2138-2025' AND level = 'regency';
DELETE FROM regions WHERE dataset_version = 'kepmendagri-300.2.2-2138-2025' AND level = 'province';
