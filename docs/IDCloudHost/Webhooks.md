# IDCloudHost Reseller — Webhooks Guide & Portal Reference

Dokumen ini merangkum tampilan **Dashboard Webhooks**, **Form Add Endpoint**, dan seluruh event subscription dari portal reseller IDCloudHost (`Dashboard > Webhooks`), diselaraskan dengan spesifikasi teknis di [`API-Docs-Reseller.md`](./API-Docs-Reseller.md#webhooks-event-subscriptions).

---

## 1. Dashboard Webhooks

Tampilan dashboard menyediakan tiga ringkasan KPI dan dua tabel pemantauan:

- **KPI Cards:**
  - `ENDPOINTS` — jumlah endpoint terdaftar & aktif (`GET /v1/webhooks`)
  - `DELIVERY SUCCESS (7 DAYS)` — persentase keberhasilan pengiriman 7 hari terakhir (`GET /v1/webhooks/stats`)
  - `FAILED (24H)` — jumlah pengiriman gagal dalam 24 jam terakhir & status retry
- **Tabel Endpoints:** kolom `URL`, `EVENTS SUBSCRIBED`, `STATUS`, `LAST DELIVERY`, serta tombol **`+ Add Endpoint`**.
- **Tabel Delivery Log:** filter `All | Success | Failed | Retrying` dengan kolom `TIME`, `EVENT`, `ENDPOINT`, `HTTP CODE`, `LATENCY`, `ATTEMPT` (`GET /v1/webhooks/deliveries`).

![Webhooks Dashboard](./assets/webhook-dashboard.png)

---

## 2. Konfigurasi Endpoint (`+ Add Endpoint`)

| Field | Ketentuan Portal & API |
|---|---|
| **URL Endpoint\*** | Wajib HTTPS (TLS 1.2+ direkomendasikan), mis. `https://api.zyad.cloud/api/v1/webhooks/idcloudhost` (DEV: `https://api.zyad.online/api/v1/webhooks/idcloudhost`). |
| **Response Timeout** | Portal menyatakan **harus membalas HTTP 2xx dalam 5 detik** (API reference menyebut 10 detik). **Aturan Zyad Cloud:** verifikasi signature → simpan event ke DB/queue secara idempoten → segera balas `200 OK` dalam `< 1 detik`, lalu proses logika berat di background worker. |
| **Description (opsional)** | Label identifikasi lingkungan, mis. `Zyad Cloud DEV webhook` / `Zyad Cloud PROD webhook`. |
| **Signing Secret (HMAC SHA-256)** | Di-generate otomatis oleh IDCloudHost saat disimpan dan **hanya ditampilkan sekali setelah submit** (juga bisa diambil ulang via `GET /v1/webhooks/{id}` dengan scope `webhook:write`). Simpan di env `DOMAIN_REGISTRAR_WEBHOOK_SECRET` (jangan di-commit). |

### Verifikasi Signature & Anti-Replay

Setiap request HTTP `POST` membawa header berikut:

| Header | Fungsi |
|---|---|
| `X-Event-Type` | Nama event konkret (mis. `domain.registered`). **Routing event wajib membaca header ini**, karena body JSON bersifat flat (tidak selalu membungkus `event_type`). |
| `X-Webhook-Id` | ID unik event yang tetap sama pada setiap retry. Wajib dipakai sebagai **idempotency key** di DB untuk membuang duplikat (*at-least-once delivery*). |
| `X-Webhook-Attempt` | Nomor percobaan pengiriman (mis. `2/10`, atau `test` saat tombol *Kirim tes* / `POST /v1/webhooks/{id}/test` dipanggil). |
| `X-Signature` | `sha256=<hex>` = `HMAC-SHA256(hmac_secret, raw_body)`. |
| `X-Webhook-Signature` | `t=<unix>,v1=<hex>` = `HMAC-SHA256(hmac_secret, "<unix>.<raw_body>")`. Tolak request bila selisih `t` lebih dari 5 menit dari waktu server (anti-replay). |

> [!IMPORTANT]
> Selalu hitung HMAC menggunakan **raw request body bytes** sebelum JSON di-unmarshal, dan bandingkan dengan `crypto/subtle.ConstantTimeCompare` (`hmac.Equal` di Go).

![Form Add Endpoint Webhook - Bagian 1](./assets/webhook-add-endpoint-1.png)

![Form Add Endpoint Webhook - Bagian 2](./assets/webhook-add-endpoint-2.png)

---

## 3. Daftar Event Subscriptions di Portal (38 Event / 6 Grup)

Matching event bersifat **exact** (wildcard seperti `domain.*` tidak didukung).

### A. Status Domain (2 events)
| Event | Keterangan |
|---|---|
| `domain.status_changed` | Status domain berubah dari jalur mana pun |
| `domain.activated` | Domain yang menunggu dokumen (`pending_docs`) resmi aktif di registry |

### B. Dokumen `.id` (4 events)
| Event | Keterangan |
|---|---|
| `domain.docs_required` | Order domain membutuhkan kelengkapan dokumen KYC |
| `document.approved` | Dokumen domain disetujui validator/admin |
| `document.rejected` | Dokumen domain ditolak (berisi `reject_reason`) |
| `document.info_requested` | Admin meminta dokumen diunggah ulang / dilengkapi |

### C. Domain Lifecycle (11 events)
| Event | Keterangan |
|---|---|
| `domain.registered` | Domain berhasil didaftarkan (`deferred: true` jika TLD berdokumen) |
| `domain.renewed` | Domain berhasil diperpanjang |
| `domain.updated` | Nameserver, kontak, atau DNSSEC domain diubah |
| `domain.registrant_changed` | Registrant domain diganti (Change of Registrant) |
| `domain.deleted` | Domain dihapus |
| `domain.restored` | Domain berhasil di-restore dari Redemption Grace Period (RGP) |
| `domain.expiring_soon` | Pengingat domain akan kedaluwarsa |
| `domain.expired` | Domain kedaluwarsa (NS dipindahkan ke parking) |
| `domain.entered_redemption` | Domain masuk masa tebus (redemption) |
| `domain.deleted_after_expired` | Domain dihapus permanen pasca grace period |
| `domain.glue_setup_failed` | Pemasangan glue record / in-bailiwick NS gagal |

### D. Transfer (8 events)
| Event | Keterangan |
|---|---|
| `domain.transfer.requested` | Transfer-in diminta oleh reseller |
| `domain.transfer.completed` | Transfer-in berhasil disetujui registry |
| `domain.transfer_in.cancelled` | Transfer-in dibatalkan atau gagal |
| `domain.transfer_out.requested` | Transfer keluar diminta oleh registrar lain |
| `domain.transfer_out.approved` | Transfer keluar disetujui reseller |
| `domain.transfer_out.rejected` | Transfer keluar ditolak reseller |
| `domain.transfer_out.completed` | Transfer keluar selesai (status `transferred`) |
| `domain.intra_transfer` | Domain dipindahkan antar reseller (intra-registrar claim) |

### E. Saldo & Perpanjangan Otomatis (7 events)
| Event | Keterangan |
|---|---|
| `topup.approved` | Top-up saldo diterima |
| `topup.rejected` | Top-up saldo ditolak |
| `topup.cancelled_post_approve` | Top-up dibatalkan setelah diterima |
| `balance.adjusted` | Saldo disesuaikan secara manual oleh admin |
| `autorenew.succeeded` | Auto-renew berhasil |
| `autorenew.failed` | Auto-renew gagal |
| `autorenew.insufficient_balance` | Auto-renew dilewati karena saldo deposit tidak mencukupi |

### F. Proxy Service (6 events)
| Event | Keterangan |
|---|---|
| `proxy.activated` | Layanan WHOIS/RDAP proxy aktif |
| `proxy.deactivated` | Layanan proxy berhenti |
| `proxy.provision_failed` | Pemasangan proxy gagal (biaya dikembalikan) |
| `proxy.renewed` | Perpanjangan proxy ditagih |
| `proxy.payment_failed` | Perpanjangan proxy gagal karena saldo kurang |
| `proxy.delivery_failed` | Penerusan email proxy terus memantul (*hard bounce*) |

*(Catatan: `API-Docs-Reseller.md` juga mencatat event sistem tambahan di luar form grup di atas seperti `domain.post_expiry_notice`, `domain.wdrp_reminder`, `reseller.kyb_approved`, dan `reseller.kyb_rejected`.)*

---

## 4. Rekomendasi Subscribe Awal untuk Zyad Cloud

Untuk implementasi Fase 1 di Zyad Cloud, subscribe minimal event inti berikut:

- **Aktivasi & Lifecycle:** `domain.registered`, `domain.activated`, `domain.status_changed`, `domain.renewed`, `domain.updated`, `domain.expiring_soon`, `domain.expired`, `domain.entered_redemption`, `domain.deleted_after_expired`
- **Dokumen `.id` (saat `.co.id`/`.or.id`/`.sch.id` aktif):** `domain.docs_required`, `document.approved`, `document.rejected`, `document.info_requested`
- **Operasional Saldo & Alert Admin Platform:** `topup.approved`, `topup.rejected`, `balance.adjusted`, `autorenew.succeeded`, `autorenew.failed`, `autorenew.insufficient_balance`
- **Transfer (bila fitur transfer dibuka):** `domain.transfer.completed`, `domain.transfer_in.cancelled`, `domain.transfer_out.requested`, `domain.transfer_out.completed`
