# Dokumentasi Integrasi IDCloudHost Reseller Domain (SRS)

Folder ini menyimpan referensi resmi API, konfigurasi webhook, dan alur DNS terkelola dari portal reseller domain **IDCloudHost SRS** (`app.srs.idch.co.id`) untuk kebutuhan integrasi registrasi domain di backend Zyad Cloud.

## Daftar Dokumen

| File | Isi |
|---|---|
| [`API-Docs-Reseller.md`](./API-Docs-Reseller.md) | Referensi lengkap Reseller REST API (`v1`): autentikasi API Key (`rsl_live_...`), scopes, idempotency, cek ketersediaan, pricing quote, registrasi/renew/delete domain, contacts/WHOIS (WAPS), orders, transfer-in/out, upload dokumen KYC `.id` (presigned S3), billing/ledger, webhooks, WHOIS proxy, dan rate limits. |
| [`Webhooks.md`](./Webhooks.md) | Panduan dashboard & konfigurasi endpoint webhook di portal IDCloudHost, daftar lengkap 38 event berlangganan dalam 6 grup, verifikasi HMAC-SHA256 + anti-replay, kebijakan timeout/retry, dan rekomendasi event untuk Zyad Cloud. |
| [`Managed-DNS.md`](./Managed-DNS.md) | Dokumentasi fitur **DNS Terkelola (DNSCloud.ID)** di portal IDCloudHost (`dcid_...`), alur delegasi nameserver, serta catatan arsitektur Auto-DNS untuk disambungkan ke **Caddy On-Demand TLS** Zyad Cloud. |
| [`assets/`](./assets/) | Tangkapan layar referensi UI portal IDCloudHost (Webhooks Dashboard, Form Add Endpoint Webhook, dan halaman DNS Terkelola). |

## Ringkasan Cepat untuk Developer Backend Zyad Cloud

- **Base URL Aktual:** `https://api.srs.idch.co.id/v1` *(catatan: `api.registrar.id` di `API-Docs-Reseller.md` adalah placeholder dokumentasi).*
- **Autentikasi M2M:** Header `Authorization: Bearer rsl_live_<token>` (simpan di env/secret, jangan pernah commit ke git). Gunakan *least-privilege scopes* (`domain:read`, `domain:write`, `contact:read`, `contact:write`, `order:read`, `balance:read`, `document:read`, `document:write`, `webhook:write`) dan aktifkan **IP allowlist** di portal.
- **Idempotency Wajib:** Semua endpoint mutasi (terutama `POST /v1/domains` dan `POST /v1/domains/{name}/renew`) wajib menyertakan header `Idempotency-Key` yang diturunkan dari ID order internal Zyad Cloud agar webhook DOKU ganda tidak membeli domain dua kali.
- **Pembayaran & Arus Kas:** Checkout tenant dilakukan dalam IDR lewat **DOKU** (`receivable`); setelah status `PAID`, worker Zyad memanggil API registrar dengan memotong saldo deposit prabayar IDR di IDCloudHost. Pantau saldo berkala via `GET /v1/account/balance`.
- **Dokumen TLD `.id`:** Ekstensi seperti `.co.id`, `.or.id`, `.sch.id`, `.ac.id` memerlukan upload dokumen KYC melalui alur 2-langkah presigned URL (`POST /v1/documents/upload-url` → `PUT` ke S3 → `POST /v1/documents`). Status aktivasi dikirim via webhook `domain.activated`.
- **Sandbox / Testing:** Tidak ada endpoint sandbox terpisah di IDCloudHost SRS. Untuk development/CI gunakan mock/stub adapter di Go (`RegistrarProvider`), dan untuk uji end-to-end staging gunakan TLD `.my.id` (tanpa KYB) dengan penghapusan dalam *grace period*.
- **Rate Limits:** `/domains/check` 60 req/menit (burst 10); `POST/PATCH /domains` & `POST /contacts` 30 req/menit (burst 5); GET read-only 600 req/menit. Cache daftar harga & availability seperlunya.
- **Auto-SSL Custom Domain:** Setelah registrasi & pengaturan DNS (`A`/`CNAME` ke server Zyad), aktifkan record di `organization_domains` (`type=custom`, `status=active`) agar **Caddy On-Demand TLS** (`GET /api/v1/internal/domains/allow`) menerbitkan sertifikat HTTPS otomatis.
