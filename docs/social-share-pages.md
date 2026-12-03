# Halaman ringan berbagi (Sosial Tahap 3d)

Halaman publik hasil render server (HTML tanpa JavaScript) untuk tautan yang dibagikan dari app:
postingan, profil, halaman tenant, dan ajakan referral. Aktif hanya bila `SOCIAL_FEED_ENABLED=true`;
bila mati semua rute halaman di bawah (`/p`, `/u`, `/t`, `/r`) tidak terpasang (404). Pengecualian:
`GET /api/v1/public/social/app-links` selalu terpasang dan mengembalikan `null` untuk URL yang belum diisi.

## Rute

Dipasang di root engine (di luar `/api/v1`), tanpa auth dan tanpa tenant middleware.

| Rute | Isi |
|---|---|
| `GET /p/:id` | Postingan lengkap + "Lagi ramai" |
| `GET /p/:id/og-image` | 302 ke URL bertanda tangan foto pertama (404 bila tidak ada foto) |
| `GET /u/:username` | Profil publik + 6 postingan terbaru (username tidak peka huruf besar/kecil) |
| `GET /t/:slug` | Halaman tenant + 6 postingan terbaru (slug tidak peka huruf besar/kecil) |
| `GET /r/:code` | Ajakan bergabung + "Lagi ramai"; selalu 200, tidak menyebut pemilik kode |
| `GET /r/_assets/og-default.png` | Gambar `og:image` bawaan |
| `GET /api/v1/public/social/app-links` | `{"data":{"android_url":string\|null,"ios_url":string\|null}}` |

Semua kasus "tidak boleh tampil" (tidak ada, dihapus, disembunyikan, suspended, halaman nonaktif) menjadi
satu halaman 404 bergaya sama dengan `<meta name="robots" content="noindex">` dan blok "Lagi ramai".
Halaman tidak pernah menampilkan isi komentar, daftar penyuka/pengikut, kontak, status moderasi, atau
data pelanggan/tagihan.

## Header dan cache

- `Content-Type: text/html; charset=utf-8`, `X-Content-Type-Options: nosniff`,
  `Referrer-Policy: strict-origin-when-cross-origin`.
- CSP: `default-src 'none'; img-src 'self' https:; style-src 'unsafe-inline'; base-uri 'none'; form-action 'none'; frame-ancestors 'none'`.
- `Cache-Control`: tanpa `ref` (200 maupun 404) `public, max-age=60`; dengan `ref` `private, no-store`;
  `og-image` `public, max-age=300`; gambar bawaan `public, max-age=86400`.
- Rate limit 120 request/menit per IP (Redis, prefix `rl:share:ip:`); 429 bila terlampaui.

## Atribusi

- `ref=<kode>` dan `utm_source=<wa|ig|fb|x|copy>` (nilai lain menjadi `other`) diteruskan ke setiap link
  internal halaman. Pada `/r/:code`, kode diambil dari path. `ref` lebih panjang dari panjang kode
  referral dianggap tidak valid: halaman tetap 200, tanpa cookie, kunjungan, atau penerusan.
- Kunjungan dicatat lewat `AttributionService.RecordVisit` hanya bila ada `ref` dan User-Agent bukan
  crawler pratinjau (WhatsApp, Facebook, Twitter, Telegram, Slack, LinkedIn, Discord, Google, Bing, Apple;
  UA kosong juga dianggap crawler). Kegagalan hanya dicatat di log.
- Cookie `zy_ref` di-set bila ada `ref` valid dan belum ada cookie yang bisa di-decode (crawler juga
  mendapat cookie): nilai base64url tanpa padding dari JSON `{code, channel, post_id, first_seen_at}`,
  `Path=/`, `Max-Age=2592000`, `SameSite=None`, `Secure`, tanpa `HttpOnly`, tanpa `Domain`. `SameSite=None` disengaja: mode redirect
  Google Identity Services mengirim POST lintas-situs (top-level) dari accounts.google.com ke
  `/api/v1/auth/google/callback`, dan cookie `Lax` tidak ikut terkirim pada request itu sehingga atribusi
  selalu hilang. Isi cookie tidak sensitif dan divalidasi ulang di server.
  Cookie ini dibaca SPA/backend saat pendaftaran Google.
- Tombol Daftar: `<base>/auth/register?intent=social&redirect=%2Fselamat-datang`; tombol Masuk:
  `<base>/auth/login`.

## Konfigurasi

| Env | Fungsi |
|---|---|
| `SOCIAL_FEED_ENABLED` | Memasang atau mematikan rute halaman di atas (kecuali `app-links`, selalu terpasang) |
| `SOCIAL_SHARE_URL_BASE` | Origin kanonik (`og:url`, canonical, link internal); bukan header `Host` |
| `SOCIAL_APP_ANDROID_URL` | Tautan unduh Android; kosong atau `https://`, selain itu app gagal start |
| `SOCIAL_APP_IOS_URL` | Tautan unduh iOS; aturan sama |

Tombol "Unduh untuk Android/iPhone" hanya tampil bila env-nya terisi; mengisi env lalu restart sudah cukup.

## Pemecahan masalah

- Pratinjau tautan tidak menampilkan gambar: periksa `og:image`; postingan tanpa foto siap memakai
  `/r/_assets/og-default.png`, dan foto yang masih diproses atau dikarantina tidak pernah dipakai.
- Link internal menuju origin yang salah: periksa `SOCIAL_SHARE_URL_BASE`.

## Pendaftaran

Halaman berbagi men-set cookie `zy_ref` (first-touch) saat pengunjung datang lewat link `?ref=`. Saat
pengunjung masuk dengan Google, `POST /auth/google/callback` membaca cookie itu (via
`firsttouch.Decode`) dan meneruskannya sebagai `Attribution` pada `GoogleAuthRequest`
(`code`, `channel`, `post_id`, `first_seen_at`). Cookie tidak dihapus oleh callback.

- Validasi tetap di server: kode referral diperiksa oleh service atribusi (kode tak dikenal, kedaluwarsa,
  atau milik sendiri diabaikan). Isi cookie tidak pernah dipercaya begitu saja.
- Atribusi hanya diterapkan untuk pengguna baru; login pengguna lama tidak berubah.
- Cookie rusak atau tanpa `code` dianggap tidak ada: login tetap berhasil tanpa atribusi (bukan `google_error`).
