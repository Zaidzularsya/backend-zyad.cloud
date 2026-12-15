# Wilayah dan Area Layanan (Tahap 2)

Dokumen ini menjelaskan modul `region`: data wilayah administratif Indonesia (provinsi, kabupaten/kota,
kecamatan), resolve nama dari geocoder ponsel ke kecamatan, Area Layanan tenant, dan kecamatan milik user.
Kontrak endpoint yang berlaku ada di `api/openapi.yaml` (tag `Regions`, `Users`); dokumen ini merangkum
alur dan aturannya.

## Tujuan

- Aplikasi mobile bisa menentukan kecamatan user dari nama tempat hasil reverse geocoder di ponsel,
  tanpa pernah mengirim koordinat ke server.
- Tenant mendaftarkan kecamatan yang dilayaninya (Area Layanan), dibatasi kuota.
- User menyimpan kecamatannya sendiri (bebas diganti).

## Data wilayah

Tabel `regions` (migration `000191`) bersifat **global tanpa RLS**: data referensi publik yang dibaca sebelum
ada konteks organisasi. Kode memakai format titik Kemendagri, `varchar(13)`: `32` (provinsi), `32.16`
(kab/kota), `32.16.04` (kecamatan). Kolom: `code`, `parent_code`, `level`
(`province`|`regency`|`district`), `regency_kind` (`kabupaten`|`kota`, hanya level regency), `name`,
`name_normalized`, `dataset_version`, `active`. Level kelurahan/desa tidak diimpor.

- **Sumber:** repositori `cahyadsn/wilayah` (`db/wilayah.sql`), lisensi MIT, hak cipta 2017-2025 Cahya DSN.
  Isi dataset mengikuti Kepmendagri No 300.2.2-2138 Tahun 2025.
- **Seed:** migration `000192`, dihasilkan oleh `go run ./scripts/regions`; jangan diedit tangan. Commit
  upstream yang dipakai dan tanggal pengambilan tertulis di header file migration tersebut.
- **Versi tersimpan:** `dataset_version = kepmendagri-300.2.2-2138-2025`. Label upstream tidak konsisten
  (menyebut 2138 di satu tempat dan 2430 di tempat lain); nilai di atas adalah label yang dipakai dan
  disimpan di setiap baris.
- **Jumlah:** 38 provinsi, 514 kabupaten/kota, 7.285 kecamatan.
- **Pembaruan dataset:** generator ada di `scripts/regions` (lihat `README.md` di sana). Karena Area Layanan
  dan profil user memiliki FK ke `regions.code`, wilayah yang sudah dipakai tidak bisa dihapus; wilayah yang
  tidak berlaku lagi sebaiknya ditandai `active = false` lewat migration baru. Hanya kecamatan `active = true`
  yang boleh dipilih.

## Normalisasi nama

`domain.Normalize(level, name)` membentuk `name_normalized`, dipakai untuk pencarian dan resolve:
huruf kecil, tanda baca dibuang (apostrof dibuang tanpa spasi), spasi dirapatkan, lalu awalan administratif
sesuai level dibuang **sebagai kata utuh** dan hanya bila masih ada sisa nama.

| Level | Awalan yang dibuang |
|---|---|
| `district` | `kec`, `kecamatan` |
| `regency` | `kab`, `kabupaten`, `kota`, `kota administrasi`, `kabupaten administrasi` |
| `province` | `provinsi` |

Contoh: kecamatan "Kota Baru" tetap `kota baru`; "Kotabaru" tidak terpotong.

Alias kecil untuk keluaran geocoder: provinsi berbahasa Inggris (`West Java` -> Jawa Barat, `DKI Jakarta`
-> Daerah Khusus Ibukota Jakarta, dst.) dan akhiran `Regency`/`City` pada kab/kota (`Bekasi Regency` ->
kabupaten Bekasi, `... City` -> kota).

## Resolve (kontrak untuk aplikasi mobile)

`POST /api/v1/public/regions/resolve`, body:

```json
{ "province": "West Java", "regency": "Bekasi Regency", "district": "Cikarang Utara" }
```

Aturan:

- **Kirim nama dari reverse geocoder OS, jangan kirim koordinat.** Server tidak menerima, menyimpan, atau
  me-log koordinat; body resolve juga tidak di-log.
- `district` wajib (kosong setelah sanitasi -> 422). `province` dan `regency` opsional dan hanya **petunjuk
  lunak**: bila dikenali (nama ternormalisasi atau alias) mempersempit cakupan, bila tidak dikenali diabaikan.
- Tahap 1: cocok persis pada nama ternormalisasi dalam cakupan. Tahap 2 (bila tahap 1 kosong): toleransi
  jarak edit <= 2 dalam cakupan yang dikenali, <= 1 tanpa cakupan; nama pendek lebih ketat (kira-kira satu
  edit per empat karakter).
- Maksimal 5 kandidat, skor tertinggi dulu (1 = persis). Satu kandidat -> `matched`, lebih -> `ambiguous`,
  tidak ada -> `not_found`. Pada `ambiguous` aplikasi menampilkan daftar dan meminta user memilih.
- Respons memakai `Cache-Control: no-store`.

Contoh respons:

```json
{
  "status": "matched",
  "candidates": [
    { "code": "32.16.09", "parent_code": "32.16", "level": "district", "name": "Cikarang Utara",
      "regency_kind": null, "regency_name": "Kabupaten Bekasi", "province_name": "Jawa Barat", "score": 1 }
  ]
}
```

(Dibungkus envelope `response.JSON` standar proyek; field snake_case.)

Implementasi: indeks seluruh wilayah aktif disimpan di memori proses dan **dimuat ulang paling lama tiap
satu jam**, jadi pembaruan dataset sampai ke resolve tanpa restart dalam <= 1 jam. Tabel ini kecil
(sekitar 7.800 baris).

## Endpoint publik (tanpa login)

Semua di bawah prefix `/api/v1/public/regions`, rate limit `rl:region:ip:` 120 permintaan/menit/IP.

| Endpoint | Fungsi |
|---|---|
| `GET /public/regions?parent=<kode>` | Anak langsung dari `parent`; tanpa `parent` = daftar provinsi. `Cache-Control: public, max-age=86400` |
| `GET /public/regions/search?q=&level=&limit=` | Cari nama (`level` default `district`; `province`/`regency`/`district`). `q` minimal 3 karakter, hasil berisi nama kab/kota dan provinsi untuk disambiguasi. Prefix match lebih dulu. `limit` default 20, maksimal 50 |
| `POST /public/regions/resolve` | Lihat bagian Resolve |

Input publik: field teks maksimal 100 karakter; byte UTF-8 tidak valid dan NUL dibuang sebelum diproses.
`q` kurang dari 3 karakter, `level`/`limit` salah, atau `parent` yang bukan kode wilayah -> `422
VALIDATION_ERROR`.

## Area Layanan tenant

Tabel `organization_service_areas` (migration `000193`): kecamatan yang dilayani sebuah organisasi, PK
`(organization_id, region_code)`. Tabel tenant: `apply_organization_rls` **dan** filter `organization_id`
eksplisit di setiap query. Hanya kode level `district` dengan `active = true` yang diterima.

| Endpoint | Izin | Fungsi |
|---|---|---|
| `GET /app/service-areas` | anggota tenant | Daftar kecamatan + `used`, `limit` (`null` = tanpa batas), `over_limit` |
| `PUT /app/service-areas` | `service_area.manage` (di-seed untuk `organization_owner` dan `admin`) | Ganti seluruh daftar: body `{ "region_codes": [...] }` (maksimal 1000 kode, duplikat dibuang) |
| `GET`/`PUT /platform/organizations/{id}/service-areas` | `platform.organization.manage` pada organisasi platform | Sama, atas nama organisasi lain; aturan batas tetap berlaku |

Penulisan dibatasi `rl:region:areas:org:` 30 permintaan/jam/organisasi. Setiap penggantian dicatat di
`audit_logs` (modul `region`, event `service_areas_replaced`, berisi kode sebelum dan sesudah).

Kesalahan penulisan: kode yang bukan kecamatan aktif (termasuk kode provinsi/kab-kota, kode tidak ada, atau
`active = false`) -> `422 REGION_INVALID` (`data.region_code` menyebut kodenya); menambah melebihi batas ->
`422 SERVICE_AREA_LIMIT_EXCEEDED`.

### Kuota

Key entitlement `social.max_service_areas` (tipe integer, di-seed ke `product_features`).

- **Tanpa baris entitlement efektif = batas 10 kecamatan.** Baris yang sudah kedaluwarsa atau tidak aktif
  dianggap tidak ada, jadi batas kembali ke 10.
- Baris dengan `limits.limit = N` mengganti default menjadi N. Baris aktif tanpa `limit` numerik (mis. `{}` atau
  `{"enabled": true}`) **tetap memakai default 10**, bukan tanpa batas. Untuk memberi kuota sangat besar ke satu
  tenant, set `--limit` besar secara eksplisit.
- Organisasi platform tidak dibatasi.
- Baris dengan `limits.enabled = false` mematikan fitur: `GET` dan `PUT /app/service-areas` menjawab
  `403 FEATURE_NOT_ENABLED`.
- `PUT` diterima bila jumlah baru **tidak lebih besar dari jumlah tersimpan saat ini**, walaupun masih di atas
  batas. Menambah melewati batas -> `422 SERVICE_AREA_LIMIT_EXCEEDED`. Dengan demikian tenant yang grant-nya
  kedaluwarsa (mis. 12 kecamatan, batas kembali 10) tetap bisa menghapus atau menukar kecamatan, tetapi tidak
  bisa menambah; `GET` menandai `over_limit: true`. Data yang sudah ada tidak dihapus otomatis.
- Pengecekan batas dan penulisan berlangsung dalam satu transaksi dengan advisory lock per organisasi, sehingga dua `PUT`
  bersamaan tidak bisa sama-sama melewati batas.

### Cara menaikkan batas

Pakai CLI `cmd/entitlementgrant` dengan `--limit` (detail dan peringatan zona waktu di
`docs/runbook-entitlement-grant.md`):

```bash
go run ./cmd/entitlementgrant --org <organization-uuid> --feature social.max_service_areas \
  --days 90 --limit 25 --reason "perluas area layanan" --by <user-uuid>
```

Perilaku menjalankan ulang (idempoten, memperbarui baris `platform_override` yang sama): kolom `limits`
**diganti seluruhnya** oleh nilai grant terbaru. Menjalankan ulang **tanpa `--limit` menghapus limit yang
sebelumnya tersimpan**, sehingga batas kembali ke default 10 (baris tanpa `limit` untuk key ini = default).
Selalu sertakan `--limit` saat memperpanjang grant agar override tetap berlaku. Untuk mematikan fitur, simpan baris dengan
`limits.enabled = false` (belum ada flag CLI untuk itu).

## Kecamatan user

Kolom `user_profiles.region_code` dan `region_source` (migration `000194`): kecamatan tempat user tinggal,
`NULL` bila belum diatur. `region_source` = `gps` (hasil resolve) atau `manual` (dipilih sendiri); keduanya
terisi atau keduanya kosong. Hanya kode kecamatan aktif yang diterima.

| Endpoint | Fungsi |
|---|---|
| `PUT /users/me/region` | Body `{ "region_code": "32.16.09", "source": "gps" }`. Tanpa konteks tenant dan tanpa syarat email terverifikasi. Rate limit 30 perubahan/user/jam. Kode salah -> `422 REGION_INVALID` |
| `DELETE /users/me/region` | Mengosongkan kecamatan (idempoten, 204) |
| `GET /users/me` | Menyertakan `region` (kecamatan beserta kab/kota dan provinsi) atau `null` |

Kecamatan bebas diganti kapan saja. Koordinat tidak pernah disimpan.

## Batasan Tahap 2 dan kebutuhan Tahap 3

Tahap 3 (snapshot kecamatan saat posting dan feed Wilayah) perlu membaca `organization_service_areas`
**lintas tenant**. Tahap 2 belum menyediakannya: tabel ber-RLS organisasi sehingga hanya terbaca dalam
konteks tenant masing-masing. Tahap 3 harus menambahkan policy SELECT terbatas mengikuti pola migration
`000167` dan `000189` (bukan membuka tabel secara umum).

## Pemecahan masalah

| Gejala | Penyebab umum |
|---|---|
| `422 REGION_INVALID` pada kode yang tampak benar | Kode level provinsi/kab-kota, salah format (harus `NN.NN.NN`), atau wilayah `active = false` |
| `422 SERVICE_AREA_LIMIT_EXCEEDED` | Jumlah baru > jumlah tersimpan dan > batas; cek `limit` di `GET /app/service-areas`, naikkan lewat grant |
| `403 FEATURE_NOT_ENABLED` pada `/app/service-areas` | Ada baris entitlement `social.max_service_areas` dengan `enabled = false` |
| Batas tiba-tiba kembali ke 10 padahal grant masih aktif | Grant dijalankan ulang tanpa `--limit` (atau override API tanpa `limit`); jalankan ulang dengan `--limit` |
| Resolve `not_found` untuk nama yang benar | Nama geocoder terlalu berbeda (jarak edit); minta user memilih lewat `search` |
| Dataset baru belum terlihat di resolve | Indeks memori dimuat ulang tiap jam; restart proses untuk segera |
