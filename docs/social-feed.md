# Social Feed (Tahap 3b-1)

Modul `internal/modules/social` (lanjutan `docs/social-identity.md`): postingan pribadi dengan 0-4 foto,
feed Global, suka, komentar satu tingkat balasan, dan event impression/view. Kontrak API ada di
`api/openapi.yaml` (tag `Social`, path `/api/v1/social/...`).

## Tujuan

User memilih foto + teks di app mobile, postingan muncul di feed Global beberapa detik kemudian dengan foto
WebP 1080 px dan 320 px tanpa metadata EXIF/GPS, lalu user lain dapat suka dan komentar. Pemrosesan foto
tidak pernah berjalan di proses API; semuanya di `cmd/worker`.

Seluruh fitur berada di belakang flag `SOCIAL_FEED_ENABLED` (default `false`). Bila mati: route feed
mengembalikan 404, job prosesor/pembersihan foto tidak didaftarkan, dan env `SOCIAL_STORAGE_*` boleh kosong.
Job pemeliharaan partisi `social_events` selalu berjalan.

## Alur

```plantuml
@startuml
actor "App mobile" as App
boundary "API /social" as API
database "PostgreSQL" as DB
participant "Object storage\n(upload/, photo/)" as S3
control "Worker\nmedia processor" as W
participant "media.zyad.cloud\n(/v/<env>/photo/...)" as CDN

App -> API : POST /social/media/uploads {content_type, size_bytes}
API -> DB : cek kuota user & cap total, insert media (uploading)
API --> App : 201 {media_id, upload{url, headers}}
App -> S3 : PUT file (header persis: Content-Type + Content-Length)
App -> API : POST /social/posts {body, media_ids} (+ Idempotency-Key)
API -> DB : post (processing), media -> queued, snapshot wilayah
API --> App : 201 post (status processing)
loop tiap 5 detik
  W -> DB : klaim 1 media queued (FOR UPDATE SKIP LOCKED, lease 5 menit)
  W -> S3 : GET upload/..., sniff isi (JPEG/PNG/WebP)
  W -> W : vipsthumbnail 1080 & 320 (WebP, strip metadata)
  W -> S3 : PUT photo/..._1080.webp, _320.webp ; DELETE upload/...
  W -> DB : media ready; bila semua ready -> post published
end
App -> API : GET /social/posts/{id} (polling) / GET /social/feed
API --> App : post published + URL foto bertanda tangan
App -> CDN : GET url (secure_link ?e=&s=)
@enduml
```

## Status dan retry

| Objek | Status |
|---|---|
| `social_posts` | `processing` (hanya terlihat penulis), `published`, `failed` (hanya penulis; `failure_reason` ramah) |
| `social_media_objects` | `uploading`, `queued`, `processing`, `ready`, `failed`, `deleted` |

Worker mencoba maksimal **4 kali** (1 awal + 3 ulang). Jeda setelah gagal ke-1/2/3: 30 detik, 2 menit,
10 menit. Setelah habis, media `failed`, postingan `failed`, objek sumber dihapus. Kegagalan permanen langsung
(bukan tipe gambar valid, > 10 MiB, > 50 MP) tidak diulang.

**Lease fencing:** klaim memberi `lease_until = now()+5 menit` dan menaikkan `attempts`. Hasil (ready, retry,
failed) hanya diterapkan bila `attempts` baris masih sama dengan percobaan yang diklaim; worker yang
lease-nya sudah diambil alih proses lain menjatuhkan hasilnya (`ErrLeaseLost`), sehingga tidak ada dua
worker yang saling menimpa. Row yang di-reclaim setelah lease habis berulang lebih dari 4 kali langsung gagal.

Pembersihan (job per jam): media `uploading` > 24 jam tanpa postingan dihapus; media postingan terhapus/gagal
yang `purge_after`-nya lewat (retensi 30 hari) dihapus dari bucket dan ditandai `deleted`.

## Konfigurasi

Tidak ada nilai rahasia di repo; lihat `.env.example`.

| Env | Default | Catatan |
|---|---|---|
| `SOCIAL_FEED_ENABLED` | `false` | Bila `true`, semua `SOCIAL_STORAGE_*` (kecuali region) dan `SOCIAL_MEDIA_*` wajib terisi, API/worker gagal start bila kosong |
| `SOCIAL_STORAGE_ENDPOINT`, `_REGION` (default `us-east-1`), `_BUCKET`, `_ACCESS_KEY`, `_SECRET_KEY` | - | S3-compatible; instance `S3Provider` terpisah dari storage aset tenant |
| `SOCIAL_MEDIA_BASE_URL` | - | URL https absolut berpath, mis. `https://media.zyad.cloud/v/<env>` |
| `SOCIAL_MEDIA_LINK_SECRET` | - | Secret penanda tangan URL `secure_link` (md5) |
| `SOCIAL_MEDIA_USER_QUOTA_BYTES` | 1 GiB | Kuota per user (media tidak terhapus) |
| `SOCIAL_MEDIA_TOTAL_CAP_BYTES` | 40 GiB | Batas total; penuh -> 503 `MEDIA_STORAGE_FULL`, 80% -> log warn |
| `SOCIAL_VIPS_BIN` | `vipsthumbnail` | Path biner libvips |

Env Tahap 1 (`SOCIAL_SHARE_URL_BASE`, `SOCIAL_CLAIM_URL_BASE`, `SOCIAL_IP_HASH_SECRET`) tidak berubah.

## Prasyarat host worker

Paket `libvips-tools` (menyediakan `vipsthumbnail`) wajib terpasang di host worker, mis.
`sudo apt install libvips-tools`. Tanpa itu job gagal per percobaan (bukan crash) dan log error muncul.
Worker juga perlu akses S3 bertanda tangan ke bucket sosial (GET/HEAD/DELETE `upload/`, PUT/DELETE `photo/`).

## Aturan object key

- Karakter hanya `[A-Za-z0-9/._-]` (batas nginx host media).
- Sumber: `upload/<yyyy>/<mm>/<media_id>.<ext>`; hasil: `photo/<yyyy>/<mm>/<media_id>_1080.webp` dan `_320.webp`.
- Database menyimpan **key**, tidak pernah URL. URL dibentuk saat respons:
  `SOCIAL_MEDIA_BASE_URL + "/" + key + "?e=<e>&s=<s>"`, `e` = awal jam berjalan + 2 jam (unix), sehingga
  URL berlaku 1-2 jam dan stabil dalam satu jam. Klien jangan menyimpan URL foto.

## Catatan untuk klien (mobile)

- Presigned PUT menandatangani **`Content-Type` dan `Content-Length`**. Kirim PUT dengan header persis seperti
  `upload.headers`; ukuran byte yang dikirim harus sama dengan `size_bytes` saat presign. Kedaluwarsa 15 menit.
- Batas: teks <= 2000 karakter, komentar 1..1000, <= 4 foto, foto 1 byte..10 MiB, `image/jpeg|png|webp`.
- `POST /social/posts` dengan `Idempotency-Key` yang sama (24 jam per user) mengembalikan postingan awal
  dengan 200 (bukan 201). Poll `GET /social/posts/{id}` selama `processing`.
- Endpoint tulis butuh email terverifikasi (`403 EMAIL_NOT_VERIFIED`); `POST /social/events` hanya butuh login.

## Rate limit

Per user, plus per-IP 3x batas user; akun berumur < 24 jam mendapat setengah batas. Lewat batas: `429 RATE_LIMITED`.

| Aksi | Batas |
|---|---|
| upload presign | 40 / jam |
| buat postingan | 10 / jam |
| komentar | 30 / 10 menit |
| suka / batal suka (satu bucket) | 120 / menit |
| event | 30 panggilan / menit |

## Menjalankan test lokal

```bash
# Unit
go test ./internal/modules/social/... ./internal/platform/storage/... ./internal/config/...

# Integration (Postgres lokal, role non-superuser, nama DB wajib mengandung "test")
TEST_DB_HOST=localhost TEST_DB_USERNAME=<role_test> TEST_DB_PASSWORD=<password> TEST_DB_NAME=<db_test> \
  go test -tags integration -count=1 ./internal/modules/social/...

# Integration + libvips asli (butuh libvips-tools terpasang)
TEST_DB_HOST=localhost TEST_DB_USERNAME=<role_test> TEST_DB_PASSWORD=<password> TEST_DB_NAME=<db_test> \
  go test -tags 'integration vips' -count=1 ./internal/modules/social/service/...
```

Bila DB test atau `vipsthumbnail` tidak tersedia, test terkait belum dijalankan; jangan dianggap lulus.
