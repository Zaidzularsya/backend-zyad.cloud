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

Pembersihan (job per jam): media `uploading` > 24 jam tanpa postingan dihapus; media postingan `failed`
yang `purge_after`-nya lewat (retensi 30 hari) dihapus dari bucket dan ditandai `deleted`. Media postingan
yang dihapus tidak lagi dibersihkan janitor; lihat "Moderasi dan karantina" di bawah.

## Konfigurasi

Tidak ada nilai rahasia di repo; lihat `.env.example`.

| Env | Default | Catatan |
|---|---|---|
| `SOCIAL_FEED_ENABLED` | `false` | Bila `true`, semua `SOCIAL_STORAGE_*` (kecuali region) dan `SOCIAL_MEDIA_*` wajib terisi, API/worker gagal start bila kosong |
| `SOCIAL_STORAGE_ENDPOINT`, `_REGION` (default `us-east-1`), `_BUCKET`, `_ACCESS_KEY`, `_SECRET_KEY` | - | S3-compatible; instance `S3Provider` terpisah dari storage aset tenant |
| `SOCIAL_MEDIA_BASE_URL` | - | URL https absolut berpath, mis. `https://media.zyad.cloud/v/<env>` |
| `SOCIAL_MEDIA_LINK_SECRET` | - | Secret penanda tangan URL `secure_link` (md5) |
| `SOCIAL_MEDIA_USER_QUOTA_BYTES` | 1 GiB | Kuota per user (media tidak terhapus) |
| `SOCIAL_MEDIA_TOTAL_CAP_BYTES` | 40 GiB | Batas total; penuh -> 503 `MEDIA_STORAGE_FULL`, 80% dan 90% -> email super admin (lihat Moderasi) |
| `SOCIAL_VIPS_BIN` | `vipsthumbnail` | Path biner libvips |
| `SOCIAL_VIDEO_ENABLED` | `false` | Terima upload video (MP4/MOV, maks 300 MB, 1 dtk-5 mnt) |
| `SOCIAL_FFMPEG_BIN` | `ffmpeg` | Path biner ffmpeg (transcode video) |
| `SOCIAL_FFPROBE_BIN` | `ffprobe` | Path biner ffprobe |

Env Tahap 1 (`SOCIAL_SHARE_URL_BASE`, `SOCIAL_CLAIM_URL_BASE`, `SOCIAL_IP_HASH_SECRET`) tidak berubah.

## Prasyarat host worker

Paket `libvips-tools` (menyediakan `vipsthumbnail`) wajib terpasang di host worker, mis.
`sudo apt install libvips-tools`. Tanpa itu job gagal per percobaan (bukan crash) dan log error muncul.
Bila `SOCIAL_VIDEO_ENABLED=true`, paket `ffmpeg` (berisi `ffprobe`) juga wajib terpasang. Video diproses
goroutine worker terpisah (lease 15 menit): H.264 High + AAC, sisi terpanjang 1280, ~2,5 Mbps, maks 30 fps,
`+faststart`, metadata dibuang, poster JPEG di detik 0,5. Object `video/hls/YYYY/MM/<id>.mp4` dan
`poster/YYYY/MM/<id>.jpg` (hanya prefix ini yang dibaca anonim oleh host media; prefix lain 403). Satu postingan berisi 1-4 foto **atau** 1 video. Video vertikal maks 3 menit
juga muncul di `GET /social/reels`. Reverse proxy media harus menerima body upload hingga 300 MB.
Worker juga perlu akses S3 bertanda tangan ke bucket sosial (GET/HEAD/DELETE `upload/`, PUT/DELETE `photo/`).

## Foto DM (privat)

`POST /social/media/uploads` dengan `purpose: "dm"` membuat objek `kind = 'dm_photo'` (hanya foto; video
ditolak `UNSUPPORTED_MEDIA_TYPE`). Setelah PUT, klien memanggil `POST /me/dm/media/{id}/complete` (antre ke
worker foto yang sama, tanpa postingan) dan mem-poll endpoint itu sampai `ready`, lalu mengirim pesan dengan
`media_id`. Foto DM tidak pernah ditempel ke postingan dan tidak pernah diberi URL media publik; unduhan
hanya lewat `GET /me/dm/media/{id}` (presigned GET varian 1080, 5 menit, setelah cek peserta percakapan).
Janitor tidak pernah menghapus foto DM yang dirujuk `dm_messages.media_id`; foto DM yang tidak pernah dikirim
dihapus setelah 24 jam seperti upload yatim.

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

## Relasi, tab, profil, dan simpan (Tahap 3b-2a)

Endpoint (semua di belakang `SOCIAL_FEED_ENABLED`, auth user tanpa tenant; kontrak lengkap di
`api/openapi.yaml`):

| Area | Endpoint |
|---|---|
| Ikuti | `PUT/DELETE /social/users/{id}/follow` (200 `{following, follower_count}`) |
| Blokir / bisukan | `PUT/DELETE /social/users/{id}/block`, `.../mute` (204), `GET /social/me/blocks`, `GET /social/me/mutes` |
| Profil | `GET /social/users/{id}`, `GET /social/users/by-username/{username}`, `GET /social/users/{id}/posts`, `.../followers`, `.../following` |
| Simpan | `PUT/DELETE /social/posts/{id}/save` (200 `{saved}`), `GET /social/me/saved` |
| Tab feed | `GET /social/feed?scope=global\|following\|region` |

Objek postingan di semua respons kini memiliki `saved_by_me` (penambahan field, bukan breaking change).

### Aturan

- **Blokir dua arah.** Bila A memblokir B atau sebaliknya, keduanya tidak melihat postingan, komentar, profil,
  maupun entri daftar pengikut satu sama lain, dan ikuti/suka/komentar/simpan terhadap pihak itu menjadi 404
  (tanpa membocorkan blokir). Memblokir menghapus follow dua arah dalam satu transaksi; membuka blokir tidak
  mengembalikannya. Like/komentar lama tidak dihapus, hanya tersembunyi selama blokir.
- **Balasan.** Membalas komentar yang penulisnya terblokir dua arah mengembalikan 422 `COMMENT_PARENT_INVALID`
  (sama dengan parent tidak dikenal), bukan 404.
- **Bisukan satu arah dan hanya feed.** Menyaring tiga scope feed (`global`, `following`, `region`); tidak
  memengaruhi profil, detail postingan, daftar postingan user, Tersimpan, atau komentar.
- **Tab.** `following` = postingan yang diikuti + postingan sendiri yang sudah `published`. `region` = postingan
  dengan snapshot kecamatan sama dengan kecamatan profil penonton (postingan lama tanpa snapshot tidak muncul);
  penonton tanpa kecamatan mendapat 409 `REGION_NOT_SET`. Scope tak dikenal: 422 `FEED_SCOPE_UNSUPPORTED`.
- **Profil.** Tanpa email/telepon/tenant/tagihan. `follower_count` hanya menghitung pengikut aktif;
  `following_count` menghitung semua yang diikuti. `region` bernilai `null` bila belum diatur atau kode tersimpan
  sudah bukan kecamatan aktif. User tidak ada/tidak aktif/terblokir dua arah: 404 `USER_NOT_FOUND`.
- **Simpan.** Idempoten. Hanya postingan yang terlihat; membatalkan simpan pada postingan yang sudah tidak
  terlihat mengembalikan 404. `GET /social/me/saved` hanya memuat yang masih terlihat, urut waktu simpan terbaru.
- **Kode error baru:** `USER_NOT_FOUND` ("Pengguna tidak ditemukan.", 404), `CANNOT_FOLLOW_SELF` (422),
  `CANNOT_TARGET_SELF` (422), `REGION_NOT_SET` (409). `USER_NOT_FOUND` juga dipakai endpoint lama
  `/app/social/customer-invites` dengan pesan berbeda; bedakan lewat konteks endpoint.
- **Event server:** `follow`, `save`, `hide` (bisukan); tidak ada di whitelist klien (`impression|view`).

### Rate limit tambahan

| Aksi | Batas |
|---|---|
| ikuti / batal ikuti (satu bucket) | 60 / jam |
| blokir, buka blokir, bisukan, batal bisukan (satu bucket) | 60 / jam |
| simpan / batal simpan (satu bucket) | 120 / menit |

Aturan per-IP 3x dan akun baru setengah batas berlaku sama seperti di atas.

## Halaman tenant (Tahap 3b-2b)

Organisasi pelanggan dapat punya satu halaman sosial resmi: postingan tampil dengan lencana `page` dan warga
dapat mengikuti halamannya. Seluruhnya di belakang `SOCIAL_FEED_ENABLED` (route tenant dan publik tidak ada
bila mati) dan tanpa gate entitlement. Kontrak lengkap di `api/openapi.yaml`.

| Area | Endpoint |
|---|---|
| Status / aktifkan / nonaktifkan | `GET`, `PUT`, `DELETE /app/social/page` (tenant) |
| Posting sebagai halaman | `POST /app/social/page/posts`, `DELETE /app/social/page/posts/{id}` (tenant) |
| Halaman publik | `GET /social/pages/{org_id}`, `GET /social/pages/{org_id}/posts` |
| Ikuti halaman | `PUT/DELETE /social/pages/{org_id}/follow` (200 `{following, follower_count}`) |

Organisasi selalu berasal dari konteks tenant, tidak pernah dari body atau path endpoint tenant.

### Izin

| Izin | Pemegang | Dipakai untuk |
|---|---|---|
| `social.page.manage` | `organization_owner` | `PUT`/`DELETE /app/social/page`; menghapus postingan halaman milik orang lain |
| `social.post` | `organization_owner`, `admin` | `POST /app/social/page/posts` |

`GET /app/social/page` terbuka untuk semua anggota tenant. `DELETE /app/social/page/posts/{id}` sengaja tanpa
gate izin: penulis tetap dapat menghapus postingannya walau `social.post`-nya dicabut; pemegang
`social.page.manage` dapat menghapus postingan halaman siapa pun; selain itu 404 `POST_NOT_FOUND` (termasuk
postingan halaman tenant lain dan postingan pribadi).

### Kelayakan dan snapshot

- `GET /app/social/page` -> `{status: active|inactive|none, can_activate, reason|null, page|null}`.
  `reason`: `not_customer`, `inactive`, `checkout_workspace` (workspace hasil checkout tenant).
- `PUT` mengaktifkan (atau mengaktifkan ulang) dan menyegarkan snapshot; tidak layak -> 409 `PAGE_NOT_ALLOWED`
  dan tidak ada baris dibuat. `DELETE` -> 204; belum pernah aktif -> 404 `PAGE_NOT_FOUND`.
- Snapshot: `display_name` = nama organisasi; `logo_url` = logo terang branding (path relatif dijadikan
  absolut dengan base URL frontend, kosong -> `null`); `service_area_codes` = Area Layanan saat ini.
  Disegarkan saat aktivasi dan setiap kali memposting sebagai halaman.

### Postingan halaman

- Alur sama dengan postingan pribadi (upload foto 3b-1, <= 4 foto, `Idempotency-Key`, email terverifikasi) dan
  memakai bucket rate limit `post` yang sama (10 / jam per user). Kunci idempotensi dipisah per organisasi,
  jadi postingan pribadi dan halaman tidak berbagi kunci.
- Halaman bukan `active` -> 409 `PAGE_NOT_ACTIVE`.
- Kecamatan postingan = `service_area_codes` halaman (kosong -> tanpa baris wilayah, tidak muncul di tab
  Wilayah). Staf tanpa kecamatan profil tetap boleh memposting.
- Objek postingan memiliki field `page`: `null` untuk postingan pribadi, atau
  `{organization_id, name, logo_url, official: true}` (penambahan field, bukan breaking change). `author`
  tetap staf penulis.

### Visibilitas dan ikuti

- Postingan halaman terlihat bila aturan postingan biasa terpenuhi **dan** halaman `active` **dan**
  organisasi `active`. Blokir/bisukan terhadap staf penulis tetap berlaku (bisukan tidak berlaku di daftar
  postingan halaman). Halaman dinonaktifkan -> postingannya hilang dari Global, Wilayah, Mengikuti, detail, dan
  halaman publik; diaktifkan lagi -> tampil kembali.
- Tab Mengikuti = penulis diikuti OR halaman diikuti OR milik sendiri.
- Halaman publik: `{organization_id, name, logo_url, service_areas, follower_count, post_count,
  followed_by_me, landing_url}` tanpa email/telepon/anggota/tagihan. `landing_url` = `https://<host>` domain
  kustom aktif dengan TLS aktif (`ssl_status = 'active'`), kalau tidak ada subdomain aktif, kalau tidak ada `null`.
- Halaman tidak aktif / tidak dikenal / id salah format: 404 `PAGE_NOT_FOUND`. Ikuti idempoten, butuh email
  terverifikasi, bucket rate limit `follow` (60 / jam) dibagi dengan ikuti user. `follower_count` hanya
  menghitung pengikut dengan akun aktif.

### Kode error baru

`PAGE_NOT_ALLOWED` (409), `PAGE_NOT_ACTIVE` (409), `PAGE_NOT_FOUND` (404).

## Moderasi dan karantina (Tahap 3c)

Kontrak lengkap ada di `api/openapi.yaml` (tag `Social`). Semua route di belakang `SOCIAL_FEED_ENABLED`.

### Izin

| Izin | Pemegang | Dipakai untuk |
|---|---|---|
| `platform.social.moderate` | `super_admin` | seluruh `/social/moderation/*` (tanpa konteks tenant, dicek global) |
| `platform.social.purge` | hanya `super_admin` | `DELETE /social/moderation/quarantine/posts/{post_id}` (tambahan di atas `moderate`) |
| `social.moderate` | `organization_owner`, `admin` | `DELETE /app/social/page/comments/{id}` (komentar pada postingan halaman tenant sendiri) |

Owner/admin tenant yang memanggil `/social/moderation/*` mendapat 403. Setiap aksi moderator wajib `reason`
(1-500 karakter) dan menulis `audit_logs` (`module='social'`).

### Laporan dan sembunyi otomatis

`POST /social/reports` (target `post|comment|user`; alasan `spam|gambling|pornography|sara|violence|fraud|other`,
`note` <= 500 karakter dan wajib untuk `other`). 20 laporan / jam per user. 201 untuk laporan baru, 200 bila user
sudah punya laporan `open` pada target yang sama, 422 `REPORT_SELF` untuk diri sendiri/konten sendiri.

Postingan `visible` berubah ke `hidden_pending_review` saat ada **3 pelapor berbeda** berstatus `open` dengan
akun berumur **>= 24 jam**. Laporan dari akun lebih muda tetap tersimpan tetapi tidak dihitung. Transisi ini
mengirim satu email ke super admin (sekali per transisi). Postingan tersembunyi hanya terlihat oleh penulisnya
(field `moderation_state` pada responsnya; tidak ada untuk viewer lain). Moderator memutuskan lewat
restore/remove, yang menutup laporan terbuka; `dismiss` menolak semua laporan terbuka pada target tanpa mengubah
target. Komentar yang dihapus moderator tampil sebagai placeholder (`removed_by_moderator: true`).

### Suspend

`POST /social/moderation/users/{id}/suspend` (`until` opsional, harus di masa depan; kosong = tanpa batas).
User suspended menerima 403 `SOCIAL_SUSPENDED` untuk posting, komentar, suka, ikuti, lapor, dan posting halaman;
kontennya hilang dari feed dan profilnya 404 `USER_NOT_FOUND`. **Postingan halaman tenant yang ia tulis tetap
tampil.** Setelah `until` lewat, akun otomatis aktif lagi.

### Karantina

- Tidak ada penghapusan permanen otomatis. Postingan yang dihapus (penulis, halaman, atau moderator) memindahkan
  semua varian fotonya ke prefix `quarantine/<key>`; key lama tidak lagi ada di storage dan API tidak menerbitkan
  URL. Host media wajib menolak (deny) prefix `quarantine/`. Moderator melihat foto lewat endpoint stream
  `GET /social/moderation/media/{media_id}/content` (`Cache-Control: private, no-store`).
- Hanya super admin yang menghapus permanen, lewat `DELETE .../quarantine/posts/{post_id}` dengan `reason`:
  202 `{requested, skipped}` (worker yang mengeksekusi), 409 `QUARANTINE_NOT_READY` bila belum ada file yang
  berstatus `quarantined`.
- Worker karantina memindahkan satu file per job. Status `quarantine_state`: `none`, `pending` (menuju karantina),
  `quarantined`, `restore_pending` (restore moderator), `purge_pending`, `purged`. Tiap langkah idempoten (copy lalu
  delete), sehingga run yang mati di tengah cukup diulang; kegagalan storage dijadwalkan ulang dengan backoff dan
  tidak pernah ditinggalkan. Klaim memakai lease 5 menit plus `quarantine_token`: hasil hanya diterapkan bila
  state dan token baris masih sama, sehingga worker yang kalah klaim tidak menimpa progres.
- Janitor tidak lagi menghapus media postingan terhapus.

### Kuota per user dan peringatan storage

- Kuota per user (default `SOCIAL_MEDIA_USER_QUOTA_BYTES`) dapat diubah super admin lewat
  `PUT /social/moderation/users/{id}/quota` (0 sampai 1 TiB; `null` = default). Media karantina **tidak** dihitung
  ke kuota user, tetapi dihitung ke cap total bucket.
- `GET /social/moderation/storage` menampilkan pemakaian aktif/karantina terhadap `SOCIAL_MEDIA_TOTAL_CAP_BYTES`.
  Email super admin dikirim saat pemakaian melewati **80%** dan **90%**, sekali per ambang per hari
  (Asia/Jakarta). Pada 100% unggah tetap 503 `MEDIA_STORAGE_FULL`.

### Perubahan perilaku dari 3b-1

Janitor tidak lagi menghapus media postingan terhapus setelah 30 hari. Media itu masuk karantina dan tinggal
sampai super admin menghapusnya. Hanya postingan `failed` yang tetap dibersihkan setelah 30 hari, plus upload
`uploading` > 24 jam tanpa postingan.

### Kode error baru

`SOCIAL_SUSPENDED` (403), `REPORT_SELF` (422), `REPORT_INVALID` (422), `MODERATION_INVALID` (422),
`QUOTA_INVALID` (422), `POST_DELETED_BY_AUTHOR` (409), `MODERATION_STATE_CONFLICT` (409),
`QUARANTINE_NOT_READY` (409), `REPORT_NOT_FOUND` (404), `MEDIA_NOT_FOUND` (404); `CANNOT_TARGET_SELF` (422) juga
dipakai saat moderator men-suspend dirinya sendiri.
