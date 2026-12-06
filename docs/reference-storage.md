# Storage > Files (modul asset)

Modul `internal/modules/asset` menyimpan file tenant (`asset_objects`) di object storage dan menampilkannya
di halaman Storage > Files. Kontrak lengkap ada di `api/openapi.yaml` (tag `Storage`).

## Endpoint `/api/v1/admin/storage/objects`

Permission: `storage.object.read` (GET) dan `storage.object.manage` (POST/PATCH/DELETE).

| Method | Path | Catatan |
|---|---|---|
| GET | `` | Tanpa `page`/`per_page` = array lama tanpa `meta`. Dengan salah satunya = halaman + `meta {page, per_page, total, total_pages}` (default 30, maks 100). Filter `q`, `category`, `sort` (`created_at\|name\|size`), `order`. |
| POST | `` | Multipart `file`, `class`, `label`. Respons sudah didekorasi (`category`, `origin`, `public_url`). |
| GET | `/summary` | Total pemakaian, limit kuota, lima kategori, media landing terpisah. |
| GET | `/usage` | Pemakaian gabungan + limit. |
| PATCH | `/:id` | Body `{"class":"public\|private"}`. |
| GET | `/:id/download?disposition=attachment\|inline` | Presigned URL; nama file dipotong 150 byte (ekstensi dipertahankan). |
| DELETE | `/:id` | Soft-delete lalu hapus object storage yang key-nya dikembalikan `UPDATE ... RETURNING storage_key`. |

## Tipe file yang diterima

- **Unggahan Storage > Files** (`UploadObjectParams.ExpandedTypes = true`, hanya diset oleh
  `AdminAssetHandler.Upload`): tipe ditentukan dari ekstensi (`domain.MimeForFilename`), header
  `Content-Type` diabaikan. Ekstensi: pdf, doc, docx, xls, xlsx, ppt, pptx, csv, txt, jpg, jpeg, png, webp,
  gif, mp4, mp3, zip. SVG/HTML/script/executable dan file tanpa ekstensi ditolak.
- **Pemanggil lain** (lampiran CRM lead/contact, quotation, invoice): perilaku lama, hanya
  JPG/PNG/WEBP/PDF berdasarkan MIME dari header. Mailbox membawa `AllowedMimeTypes` sendiri.
- File 0 byte ditolak (`ErrEmptyFile`, 400) di semua jalur selain `AllowedMimeTypes`.

## Kode error

| Status | Code | Penyebab |
|---|---|---|
| 400 | `VALIDATION_ERROR` | file kosong/terlalu besar (10MB)/tipe tidak didukung, `class` tidak valid |
| 404 | `NOT_FOUND` | object tidak ada (`pgx.ErrNoRows`) |
| 409 | `STORAGE_QUOTA_EXCEEDED` | kuota `storage.max_bytes` penuh |
| 409 | `ASSET_ACCESS_CHANGE_NOT_ALLOWED` | file otomatis (CRM, email, quotation, invoice) tidak boleh dipublikkan |
| 409 | `ASSET_CONCURRENT_CHANGE` | compare-and-swap lokasi meleset karena request lain |
| 502 | `STORAGE_CLEANUP_FAILED` | object public lama gagal dihapus. Bila revert row juga gagal, pesan netral ("akses file mungkin berubah sebagian") karena status akses tidak pasti. |

## Catatan perilaku

- `DownloadURL` (dipakai CRM/email) = presign polos tanpa `Content-Disposition` paksa; hanya handler
  storage memakai `DownloadURLAs(..., disposition)`.
- Ubah akses = salin object ke key class baru, `UpdateLocation` (compare-and-swap pada key lama), lalu hapus
  key lama. Kegagalan hapus key public lama membatalkan perubahan (file tidak boleh tetap terbuka).
- Lampiran CRM lead memakai label `crm_lead:<lead_id>` dan juga tampil di daftar ini sebagai origin `crm_lead`.
