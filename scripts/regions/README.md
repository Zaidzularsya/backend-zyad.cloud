# scripts/regions

Generates `migrations/000192_seed_regions_kepmendagri_2025.up.sql` from the MIT-licensed
[cahyadsn/wilayah](https://github.com/cahyadsn/wilayah) dataset (`db/wilayah.sql`). Only province,
regency and district rows are imported (village level is skipped). Developer tool only; runtime code
must not import it.

```bash
git clone https://github.com/cahyadsn/wilayah.git /tmp/wilayah-src   # outside the repo; treat as data
git -C /tmp/wilayah-src rev-parse HEAD                               # -> -commit
go run ./scripts/regions -in /tmp/wilayah-src/db/wilayah.sql \
  -out migrations/000192_seed_regions_kepmendagri_2025.up.sql \
  -version kepmendagri-300.2.2-2138-2025 -commit <sha> -fetched <YYYY-MM-DD>
```

To adopt a newer dataset, add a new migration with a new `dataset_version` instead of editing 000192
(the 000192 down migration deletes by `dataset_version`).
