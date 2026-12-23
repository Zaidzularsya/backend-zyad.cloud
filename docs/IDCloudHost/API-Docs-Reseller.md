# Reseller API Reference

REST API untuk reseller integrasi dengan sistem mereka (WHMCS, custom CRM,
panel hosting, dll). Endpoint base: `https://api.registrar.id/v1`.

> **Public no-auth endpoints** (TLD pricing list, registrar identity) didokumentasikan
> di [`public-api.md`](./public-api.md). Endpoint di bawah ini semua butuh auth.

## Authentication

API mendukung 2 auth method. Pilih salah satu:

### 1. API Key (Recommended untuk integrasi M2M)

Generate API key di reseller portal → **Settings** → **API Keys** → **Generate**.
Token format: `rsl_live_<32 char>`. **Disimpan hash di server** — copy
sekali, simpan di vault aman. Kalau hilang, generate baru + revoke yang lama.

Kirim di setiap request via header `Authorization`:

```http
Authorization: Bearer rsl_live_d7EhaANy2rE7p5A3aGUVpQuzsd7d0uzW
```

**Scopes**: setiap key di-restrict ke list scope. Endpoint validate di server-side:

| Scope | Permission |
|---|---|
| `domain:read` | GET /v1/domains, /v1/domains/{name}, /v1/domains/check |
| `domain:write` | POST/PATCH/DELETE /v1/domains/* |
| `contact:read` | GET /v1/contacts, /v1/contacts/{handle} |
| `contact:write` | POST/PATCH/DELETE /v1/contacts/* |
| `order:read` | GET /v1/orders |
| `order:write` | POST /v1/orders cancellation |
| `balance:read` | GET /v1/account/balance, /v1/account/ledger |
| `document:read` | GET /v1/documents, /v1/documents/{id}/download |
| `document:write` | POST /v1/documents/upload-url, POST /v1/documents (confirm) |
| `webhook:write` | POST/PATCH/DELETE /v1/webhooks (subscriptions) |
| `*` | Full access (tidak recommended — least-privilege principle) |

**Catatan dokumen**: scope `document:write` hanya allow **upload** dokumen
KYB reseller (NPWP/NIB/AKTA/dst) via API. Approve/reject **selalu** di-handle
registrar admin via `/admin/v1/document-verification` — tidak ada self-approve.
Reseller upload via WHMCS/integration, admin verify di backoffice.

**IP allowlist** (optional): saat generate key, set comma-separated IP atau
CIDR. Backend reject 403 `ip_not_allowed` kalau request datang dari IP lain.

### 2. Session Cookie (Web portal flow)

Setelah POST `/v1/account/login` dengan email+password, browser menerima
cookie `registrar_session` (HttpOnly, Secure, SameSite=Lax). Tidak relevan
untuk M2M — gunakan API Key.

---

## Common conventions

### Idempotency

Endpoint mutating (POST/PATCH) support header `Idempotency-Key`. Send UUID
v4 atau random string ≥16 char. Server cache response 24 jam — retry
dengan key sama return cached response (handle network failure aman).

```bash
curl -X POST .../v1/domains \
  -H "Idempotency-Key: $(uuidgen)" \
  -H "Authorization: Bearer rsl_live_..." \
  -d '{...}'
```

### Pagination

List endpoint pakai `?page=N&per_page=M`. Default `per_page=20`, max 200.
Response include `meta.page`, `meta.per_page`, `meta.total`, `meta.total_pages`.

### Money

Semua money dalam **integer rupiah** (tidak ada fractional). Field bernama
`*_idr`. Mis. `Rp 250.000` = `250000`.

### Timestamps

ISO 8601 UTC: `2026-05-11T03:24:57Z`.

### Error response

```json
{
  "error": {
    "code": "scope_required",
    "message": "API key butuh scope 'domain:write'",
    "request_id": "req_abc123..."
  }
}
```

Common error codes:

| HTTP | Code | Cause |
|---|---|---|
| 400 | `invalid_json` | Body bukan JSON valid |
| 400 | `invalid_input` | Field validation fail |
| 401 | `unauthenticated` | Token missing / expired |
| 401 | `invalid_api_key` | API key tidak match DB |
| 403 | `scope_required` | API key tidak punya scope yang diperlukan |
| 403 | `ip_not_allowed` | Source IP tidak di allowlist |
| 403 | `account_suspended` | Reseller account suspended |
| 404 | `not_found` | Resource tidak exist atau bukan milik reseller |
| 409 | `idempotency_conflict` | Idempotency key bentrok dengan request lain |
| 409 | `transfer_locked` | Domain dalam 60-day transfer lock (ICANN Transfer Policy, post-register/transfer) |
| 409 | `epp_status_prohibition` | Operasi update/transfer/delete diblokir oleh status codes (mis. `clientUpdateProhibited` dari UDRP/URS lock atau DNS abuse action) — admin perlu resolve dispute / clear abuse action dulu |
| 422 | `insufficient_balance` | Saldo tidak cukup untuk operation |
| 429 | `rate_limited` | Rate limit hit (default 30/sec, 1800/min per reseller) |
| 5xx | `*` | Server error — retry dengan exponential backoff |

---

## Endpoints

### Document types catalog

`GET /v1/doc-types` — **no auth required (public catalog)**

Returns daftar jenis dokumen yang sistem kenali + mana TLD yang require dokumen
mana. Pakai untuk render form upload + cek apakah register/transfer butuh
dokumen sebelum submit.

**Response (200):**
```json
{
  "data": [
    {
      "code": "NPSN",
      "label": "NPSN .sch.id",
      "description": "Nomor Pokok Sekolah Nasional",
      "category": "endorsement",
      "applies_to": "registrant",
      "required_for": [".sch.id"],
      "max_size_mb": 10
    },
    {
      "code": "SIUPK",
      "label": "SIUPK / TDP",
      "category": "operational",
      "applies_to": "registrant",
      "required_for": [".co.id"],
      "max_size_mb": 10
    }
  ]
}
```

`required_for=[]` artinya doc opsional (reseller KYC umum, bukan per-domain).
TLD yang butuh dokumen saat ini (berdasarkan DB):
`.sch.id`, `.ac.id`, `.or.id`, `.co.id`, `.go.id`.
TLD `.id`, `.my.id`, `.web.id`, `.biz.id`, `.net.id`, `.desa.id` **tidak** butuh
dokumen (langsung aktif setelah register, mengikuti PANDI individual/light tier).

Saat register domain di TLD yang butuh dokumen, status awal `pending_docs`
sampai admin approve doc yang sesuai. Lihat **Domain registration** + **Documents**.

### Pricing quote (length-based + premium aware)

`GET /v1/pricing/quote?domain=<name>&years=<n>&action=register|renew|restore` — **scope: domain:read**

Returns exact effective price untuk domain spesifik (post tier-discount). Resolver priority:
1. **`premium_domains`** exact match (mis. `ai.id` di-set premium manual)
2. **`tld_length_pricing`** match (panjang SLD untuk TLD dengan `is_length_based=true` — `.id` 1-4 char, `.my.id` 1-2 char, dst)
3. **`tld_pricing`** default fallback

**Response (200):**
```json
{
  "data": {
    "domain": "ai.id",
    "tld": ".id",
    "sld_length": 2,
    "action": "register",
    "years": 1,
    "tier": "GOLD",
    "source": "length",
    "is_premium": true,
    "unit_price_idr": 13000000,
    "total_price_idr": 13000000,
    "subtotal_idr": 13000000,
    "tax_idr": 1430000,
    "tax_pct": 11.00,
    "tax_label": "PPN",
    "tax_inclusive": false,
    "grand_total_idr": 14430000,
    "currency": "IDR",
    "active": true
  }
}
```

Field `source` = `"premium" | "length" | "default"`. Pakai ini di UI Anda untuk badge ("Premium Domain", "Length-tier pricing", dst).

**PPN (Phase 2.6+):** semua quote include tax breakdown otomatis (default 11% per UU HPP 2022, configurable admin via `tax_pct` di `registrar_identity`). Yang **didebit dari saldo** saat register/renew = `grand_total_idr` (subtotal + PPN). Field `total_price_idr` = subtotal pre-tax untuk backward compat. Admin bisa toggle `tax_inclusive=true` kalau jurisdiction beda — saat itu catalog price sudah include PPN dan resolver back-out tax dari total.

**Errors:**
- `404 tld_not_supported` — TLD belum dikonfigurasi di registrar
- `422 pricing_inactive` — pricing entry sedang di-disable admin

### Premium domains catalog

`GET /v1/pricing/premium-list?tld=<tld>&q=<substring>&limit=<n>&offset=<n>` — **scope: domain:read**

Browse semua domain premium yang aktif. Harga sudah di-tier untuk akun Anda
(field `effective_price`). `tld` opsional (mis. `.id`), `q` substring match
nama domain (case-insensitive), `limit` default 100 (max 500), `offset` default 0.

**Response (200):**
```json
{
  "data": [
    {
      "domain": "ai.id",
      "tld": "id",
      "category": "two-letter",
      "retail_price": 50000000,
      "effective_price": 45000000,
      "renew_price": 22500000,
      "restore_price": 90000000,
      "currency": "IDR"
    }
  ]
}
```

`retail_price` = harga list tanpa diskon (untuk UI strike-through),
`effective_price` = yang Anda bayar. Order via `POST /v1/domains` seperti biasa
— pricing resolver akan auto-pakai harga premium kalau domain match.

### Premium check (cheap flag-only)

`GET /v1/pricing/premium-check?domain=<name>` — **scope: domain:read**

Quick boolean check: domain ini punya harga premium atau tidak. Lebih murah dari `/quote` kalau Anda hanya butuh flag untuk filter / badge.

**Response (200):**
```json
{ "data": { "domain": "ai.id", "is_premium": true } }
```

`is_premium=true` artinya ada match di `premium_domains` ATAU `tld_length_pricing`. Pakai `/quote` untuk dapat harga aktual.

### Domain availability

`POST /v1/domains/check` — bulk check 1-50 names sekaligus.

**Request:**
```json
{ "names": ["example.id", "example.co.id", "google.id"] }
```

**Response (200):**
```json
{
  "data": {
    "results": [
      {
        "name": "example.id",
        "available": true,
        "registry": "PANDI",
        "description": "Tersedia di PANDI · pricing source: default",
        "pricing": {
          "retail": 250000,
          "effective": 195000,
          "tax": 21450,
          "grand_total": 216450,
          "tax_pct": 11.00,
          "tax_label": "PPN",
          "source": "default",
          "currency": "IDR"
        }
      },
      {
        "name": "ai.id",
        "available": true,
        "is_premium": true,
        "is_length_based": true,
        "registry": "PANDI",
        "description": "Tersedia di PANDI · pricing source: length",
        "pricing": {
          "retail": 50000000,
          "effective": 45000000,
          "tax": 4950000,
          "grand_total": 49950000,
          "tax_pct": 11.00,
          "tax_label": "PPN",
          "source": "length",
          "currency": "IDR"
        }
      },
      {
        "name": "google.id",
        "available": false,
        "registry": "PANDI",
        "description": "Sudah terdaftar di PANDI (In Use)",
        "reason": "registered_at_registry"
      }
    ]
  }
}
```

**Pricing flow** (Phase 2.9 — sama dengan `/v1/pricing/quote`):
1. **`premium_domains`** exact match → `source: "premium"`
2. **`tld_length_pricing`** match per-TLD per-SLD-length → `source: "length"`
3. **`tld_pricing`** default + tier discount → `source: "default"`

Field `source` di response wajib ditampilkan ke user supaya jelas kategori pricing. `grand_total` = `effective` + `tax` — ini yang akan didebit dari saldo saat register.

**Reason codes:**
- `registered_at_registry` — sudah taken di PANDI/Verisign/dll
- `already_registered` — sudah terdaftar di registrar kami (database lokal)
- `tld_disabled` — TLD tidak active di registrar (admin disable)
- `unsupported_tld` — TLD tidak supported
- `registry_maintenance` — registry sedang maintenance
- `registry_not_configured` — TLD valid tapi credentials belum di-setup admin

**Required scope**: `domain:read`

---

### Register domain

`POST /v1/domains` — register baru. Backend orchestrate full flow:
1. Validasi name + reseller balance cukup
2. Hold balance
3. EPP `<domain:check>` ke registry (avoid duplicate work)
4. **Doc-required TLD** (`.sch.id`, `.co.id`, `.ac.id`, `.go.id`, `.or.id` — per
   `/v1/doc-types`): SKIP EPP `<create>`, save status `pending_docs`. Balance
   ter-debit. EPP create fire setelah admin approve semua dokumen.
5. **TLD biasa**: EPP `<domain:create>` langsung ke registry
6. INSERT `domains` table + `orders` + `ledger_entries` (atomic)
7. Emit `domain.registered` webhook

**Request:**
```json
{
  "name": "example.id",
  "period_years": 1,
  "nameservers": ["ns1.example.id", "ns2.example.id"],
  "registrant_handle_id": "rsl0001-5643",
  "admin_handle_id": "rsl0001-5643",
  "tech_handle_id": "rsl0001-5643",
  "auto_renew": false
}
```

**Field constraints:**
- `name` — lowercase, max 253 char, TLD harus di whitelist registrar
- `period_years` — 1-10 (PANDI typically 1-5)
- `nameservers` — min 2, max 13 (RFC 5731). In-bailiwick host (ns1.{name})
  butuh tambahan `glue_records` field
- `registrant_handle_id` — required, harus sudah ada di /v1/contacts (sync ke PANDI)
- `admin_handle_id`, `tech_handle_id`, `billing_handle_id` — optional, default
  fallback ke registrant
- `auto_renew` — default false. Kalau true, expiring worker auto-charge balance + renew
- `premium_price_idr_ack` — **wajib untuk premium domain**. Set = `total_price_idr`
  dari `GET /v1/pricing/quote?domain=…&years=…`. Backend reject dengan
  `premium_ack_required` (400) kalau domain match `premium_domains` /
  `tld_length_pricing` tapi field ini kosong / 0. Reject `premium_price_mismatch`
  (400) kalau ack ≠ actual price (mis. harga premium berubah antara quote +
  register call). **Flow**: quote dulu → kalau `is_premium=true`, kirim
  `premium_price_idr_ack: <total_price_idr>` di body POST /v1/domains.

**Response (200):**
```json
{
  "data": {
    "order_id": "ORD-5001",
    "domain": "example.id",
    "status": "active",
    "expires_at": "2027-05-11T00:00:00Z",
    "charged": 195000,
    "balance_after": 99805000
  }
}
```

**Status:**
- `active` — domain aktif di registry (TLD tidak butuh KYB docs)
- `pending_docs` — domain **belum** di-register ke registry. Balance ter-debit
  sebagai commitment. Reseller wajib upload semua dokumen yang dibutuhkan
  (lihat `/v1/doc-types` untuk daftar per TLD) via `POST /v1/documents` dengan
  `domain_name` + `order_id` parameter. Setelah admin approve semua docs,
  EPP `<create>` fire otomatis → status flip ke `active`. Kalau admin reject:
  balance auto-refund + domain status `deleted`. Risiko: nama bisa di-grab
  registrar lain selama review window.

**Required scope**: `domain:write`. **Idempotency-Key** recommended.

---

### Get domain detail

`GET /v1/domains/{name}` — detail single domain.

**Response (200):**
```json
{
  "data": {
    "name": "example.id",
    "registry": "PANDI",
    "registry_domain_id": "example.id",
    "registrar_code": "pandi",
    "status_codes": ["ok"],
    "registrant_handle_id": "rsl0001-5643",
    "nameservers": ["ns1.example.id", "ns2.example.id"],
    "dnssec_signed": false,
    "auto_renew": false,
    "registered_at": "2026-05-11T03:00:00Z",
    "expires_at": "2027-05-11T00:00:00Z",
    "transfer_lock_until": null,
    "auth_info_expires_at": null
  }
}
```

**Required scope**: `domain:read`

---

### List domains

`GET /v1/domains?page=1&per_page=50&q=example&status=active&expiring_days=30`

**Query params** (semua optional):
- `q` — search by name (ILIKE %q%)
- `status` — active | active_locked | pending_docs | expired_hold | rgp_redeemable | transfer_pending_in | transfer_pending_out | transferred | abuse_suspended | deleted
- `expiring_days` — domain expire dalam N hari ke depan
- `registry` — pandi | verisign

**Required scope**: `domain:read`

---

### Update domain (nameservers / contacts / DNSSEC)

`PATCH /v1/domains/{name}` — partial update. Fields:

```json
{
  "nameservers": ["ns1.new.id", "ns2.new.id"],
  "registrant_handle_id": "rsl0001-9999",
  "auto_renew": true,
  "dnssec": {
    "enabled": true,
    "ds_records": [{
      "key_tag": 12345,
      "algorithm": 13,
      "digest_type": 2,
      "digest": "ABCDEF..."
    }]
  }
}
```

Backend translate ke EPP `<domain:update>` per RFC 5731 + `<secDNS:update>`
per RFC 5910 untuk DNSSEC. Only changed fields di-push.

> **Change of Registrant (COR) — ICANN Transfer Policy.** Kalau
> `registrant_handle_id` diubah (ganti registrant/pemilik), backend otomatis:
> (1) kunci domain dari transfer keluar **60 hari** (`transfer_lock_until`),
> (2) kirim notice ke registrant **lama** dan **baru**. Ini kepatuhan Transfer
> Policy — perubahan registrant memicu lock + notifikasi.

**Required scope**: `domain:write`

---

### Renew domain

`POST /v1/domains/{name}/renew`

**Request:**
```json
{ "period_years": 2, "premium_price_idr_ack": 0 }
```

**Premium ack** — same rule sebagai POST /v1/domains: kalau domain match
`premium_domains` atau `tld_length_pricing`, set `premium_price_idr_ack` =
`total_price_idr` dari `GET /v1/pricing/quote?domain=…&action=renew&years=…`.
Backend reject `premium_ack_required` kalau premium tapi ack=0, dan
`premium_price_mismatch` kalau ack ≠ actual.

**Response (200):**
```json
{
  "data": {
    "order_id": "ORD-5012",
    "domain": "example.id",
    "new_expires_at": "2029-05-11T00:00:00Z",
    "charged": 390000,
    "balance_after": 99415000
  }
}
```

**Required scope**: `domain:write`. **Idempotency-Key** recommended.

#### Auto-renew period behavior (Phase 2.6h+)

Saat domain status = `expired_hold` (registry sudah auto-renew di expiry date,
RFC 3915), endpoint ini **skip EPP `<renew>` call** dan hanya update DB:
- `new_expires_at` dihitung dari `current_expires_at + period_years`.
- Reseller payment dianggap settle auto-renew bill registrar.
- Order + ledger entry tetap di-record normal.
- Domain status flip kembali ke `active` + NS restore dari `pre_expiry_ns` snapshot.

Caveat: untuk multi-year renew saat `expired_hold`, DB akan record
`new_expires_at = current + period` sementara registry cuma extend 1 tahun
(auto-renew default). **Best practice**: renew 1 tahun dulu untuk sinkron
dengan registry, baru renew sisa periode setelah domain aktif kembali.

Normal renew (status `active`, sebelum expired) tetap kirim EPP `<renew>` ke
registry seperti biasa.

---

### Delete domain

`DELETE /v1/domains/{name}`

Soft-delete: status → `deleted`, EPP `<domain:delete>` ke registry, balance
refund kalau dalam grace period. Backend handle RGP (Redemption Grace Period)
otomatis.

**Required scope**: `domain:write`

---

### Hosts (glue records / nameserver host objects)

Untuk in-bailiwick nameserver (mis. `ns1.example.id` yang dipakai sebagai NS
untuk domain `example.id`), registry minta host object di-create dulu dengan
IP address (RFC 5732 glue record). Endpoint ini manage host object di registry
+ DB lokal.

#### List hosts

`GET /v1/hosts`

Query parameters:
- `q` — substring ILIKE match pada `host_name`
- `parent_domain` — filter hosts yang in-bailiwick (host_name endsWith `.${parent_domain}`).
  Mutually exclusive dengan `q` (parent_domain menang).
- `page`, `per_page` (default 50, max 200)

Response **scope reseller-only**: backend filter `WHERE reseller_id = current_user.reseller_id`.
Reseller tidak bisa lihat host dari reseller lain.

**Response (200):**
```json
{
  "data": [
    {
      "id": "host_01HX...",
      "host_name": "ns1.example.id",
      "registry_name": "pandi",
      "registry_roid": "H-12345-PANDI",
      "ip_addresses": [
        { "type": "v4", "addr": "203.0.113.10" },
        { "type": "v6", "addr": "2001:db8::1" }
      ],
      "status": "active",
      "created_at": "...",
      "updated_at": "..."
    }
  ],
  "meta": { "page": 1, "per_page": 50, "total": 1, "total_pages": 1 }
}
```

#### Create host (Phase 2.6h+)

`POST /v1/hosts`

Register host object baru di registry untuk glue record.

**Request:**
```json
{
  "host_name": "ns1.example.id",
  "ips": [
    { "type": "v4", "addr": "203.0.113.10" },
    { "type": "v6", "addr": "2001:db8::1" }
  ]
}
```

**IP types — fleksibel**: minimal 1 IP. Boleh **cuma v4**, **cuma v6**, atau
**dual-stack** (keduanya). Tidak wajib pasangan v4+v6 bersamaan — sesuai
RFC 5732 yang allow `<host:create>` dengan single address type.

`type` boleh dikosongkan — backend auto-detect (`v6` kalau addr punya `:`,
else `v4`).

FQDN host_name harus subdomain dari domain yang Anda kelola di registrar ini
(in-bailiwick).

**Ownership guard (Phase 2.6h+)**: backend cek `host_name LIKE '%.' || domain.name`
ada match di `domains` table dengan `reseller_id = current_user.reseller_id` dan
status NOT IN ('deleted', 'abuse_suspended'). Reseller tidak bisa create
glue record untuk domain milik orang lain. Error response:

```json
{"error": {"code":"create_failed","message":"parent domain untuk ns1.bukan-milik.id tidak ditemukan di akun Anda..."}}
```

**Response (201):**
```json
{
  "data": {
    "host_name": "ns1.example.id",
    "registry_name": "pandi",
    "ip_addresses": [
      { "type": "v4", "addr": "203.0.113.10" },
      { "type": "v6", "addr": "2001:db8::1" }
    ],
    "status": "active"
  }
}
```

**Error responses**:
- `400` `create_failed` — host_name invalid format atau registry untuk
  parent TLD tidak ter-config
- `400` host sudah ada — pakai `POST /v1/hosts/{name}/update` untuk ubah IPs

**Required scope**: `domain:write`

#### Update host IPs / rename

`POST /v1/hosts/{name}/update`

**Request:**
```json
{
  "add_ips": [{ "type": "v4", "addr": "203.0.113.20" }],
  "rem_ips": [{ "type": "v4", "addr": "203.0.113.10" }],
  "new_name": "ns1-new.example.id"
}
```

**IP types — fleksibel**: add/rem v4 atau v6 individual. Tidak harus pair
v4+v6 sekaligus. Host bisa keep cuma v4, cuma v6, atau dual-stack setelah
update — backend tidak enforce pasangan.

RFC 5732 §3.2.5 reject `add+rem` dalam 1 EPP call — fire 2 sequential calls
kalau both non-empty (handled otomatis di backend). `new_name` rename host
record di registry (mis. `ns1.lama.com` → `ns1.baru.com`).

#### Delete host (Phase 2.6h+)

`DELETE /v1/hosts/{name}`

EPP `<host:delete>` + hard-delete DB row. Hostname yang sama bisa
di-create ulang setelah delete (tidak stuck di UNIQUE constraint). Audit
trail tetap ada di audit log + EPP message log.

Registry akan reject (EPP error 2305 "object association prohibits
operation") kalau host masih ke-link sebagai NS domain — update NS
domain dulu sebelum delete host.

**Response (200):**
```json
{ "data": { "deleted": "ns1.example.id" } }
```

**Error responses**:
- `404` `not_found` — host bukan milik reseller atau tidak ada
- `502` `delete_failed` — registry reject (mis. masih linked di domain)

**Required scope**: `domain:write`

#### Drift resolution

- `POST /v1/hosts/{name}/sync-to-registry` — push DB IPs ke registry (DB ground truth)
- `POST /v1/hosts/{name}/sync-to-db` — pull registry IPs ke DB (registry ground truth)

> **UI lokasi**: reseller portal punya tab "Glue Records" di setiap domain detail
> (`/domains/{name}?tab=glue`) untuk create/edit/delete. Halaman `/hosts` jadi
> read-only cross-domain overview. Update/sync drift tetap available dari sana.

---

### Contacts (WHOIS handles)

Contact handle reusable across multiple domains. Buat dulu via API, baru
bisa pakai sebagai `registrant_handle_id` di register.

#### Registrant email verification (WHOIS Accuracy / WAPS) — Phase 2.7

Saat contact dibuat (`POST /v1/contacts`) atau email-nya diubah
(`PATCH /v1/contacts/{handle_id}` dengan `email` baru), backend otomatis
kirim email ke alamat registrant berisi **link verifikasi sekali-klik**.
Registrant klik → `email_verified_at` ter-set → field `waps_status` contact
jadi `passed` (sebelumnya `pending_email`).

- **Per-email (shared)**: verifikasi melekat ke contact. Semua domain yang
  memakai contact itu sebagai registrant otomatis tercatat terverifikasi —
  registrant cukup klik **sekali**.
- **Re-verify saat email berubah**: ganti email contact → `waps_status`
  reset ke `pending_email` + email verifikasi baru dikirim ke alamat baru.
- **Tracking**: `waps_status` di response `GET /v1/contacts` (+ KPI di portal
  reseller "WAPS Validation: N passed / M perlu verifikasi") menunjukkan
  contact mana yang sudah/belum verified. Domain yang registrant-nya belum
  verified = contact dengan `waps_status=pending_email`.
- **Reminder**: backend resend link berkala (default tiap 72 jam) ke yang
  belum verify. **Track-only — domain TIDAK auto-suspend** kalau belum
  verified (kebijakan saat ini).
- **Verify endpoint** (anonymous, registrant tidak login):
  `POST /v1/contact-verify { token }`. Link mengarah ke halaman publik
  `CONTACT_VERIFY_URL` (mis. `https://auth.<domain>/contact-verify?token=...`).

#### Auto-normalization input

Backend **auto-normalize** field input sebelum push ke registry — Anda tidak
perlu format manual. Idempotent (input yang sudah benar tidak berubah):

| Field | Input bebas (yang Anda kirim) | Tersimpan / di-push ke registry |
|---|---|---|
| `phone` | `081234567890` | `+62.81234567890` |
|  | `+62 812-3456-7890` | `+62.81234567890` |
|  | `+6281234567890` | `+62.81234567890` |
|  | `+44 20 7946 0958` | `+44.2079460958` *(international tetap preserve CC asli)* |
| `email` | `User@Example.COM` | `user@example.com` |
| `name` | `"  John   Doe  "` | `"John Doe"` *(trim + collapse multi-space)* |
| `postal_code` | `12345-` / `AB1 2CD` | `12345` / `AB12CD` *(strip non-alphanumeric)* |
| `country_code` | `id` / `ID` / `  id  ` | `ID` *(ISO-3166 alpha-2 uppercase)* |

Phone format `+CC.SUBSCRIBER` adalah requirement RFC 5733 contact:phone yang
PANDI + most gTLD registry enforce. Postal code digit-only untuk Indonesia,
alphanumeric-strip untuk international (UK/Canada postcode tetap valid).

Reseller via WHMCS / custom integration tidak perlu format manual —
kirim raw field dari customer input, backend yang adapt. EPP error
2003/2005 (syntax) dari registry tidak akan terjadi kecuali field
**substantively** invalid (mis. email tanpa `@`, country code yang
bukan ISO).

#### Create contact

`POST /v1/contacts`

```json
{
  "handle_id": "myhandle-001",
  "type": "organization",
  "name": "Contact Person",
  "organization": "PT Example Indonesia",
  "email": "contact@example.id",
  "phone": "+62.218001234",
  "address": {
    "street": "Jl. Sudirman 123",
    "city": "Jakarta",
    "state": "DKI Jakarta",
    "postal_code": "10110",
    "country_code": "ID"
  }
}
```

**Response (200):**
```json
{
  "data": {
    "handle_id": "myhandle-001",
    "type": "organization",
    "name": "Contact Person",
    "registry_handle_id": "RSL0001-A1B2C3",
    "registry_name": "pandi",
    "registry_status": "synced",
    "created_at": "2026-05-11T03:24:57Z"
  }
}
```

`registry_status` = `synced` artinya contact ter-push ke PANDI registry.
Kalau `failed`, retry via `POST /v1/contacts/{handle}/sync`.

**Required scope**: `contact:write`

#### List / Get / Update / Delete

- `GET /v1/contacts?page=1&per_page=50&q=jakarta` — list
- `GET /v1/contacts/{handle_id}` — detail
- `PATCH /v1/contacts/{handle_id}` — update (push `<contact:update>` ke registry)
- `DELETE /v1/contacts/{handle_id}` — hanya boleh kalau tidak link ke domain aktif

**Required scope**: `contact:read` / `contact:write`

---

### Orders

`GET /v1/orders?page=1&per_page=50&kind=register&state=completed&tld=.id&date_from=2026-05-01&date_to=2026-05-31&domain=foo`

**Query params** (Phase 2.6c):
- `kind` — register | renew | transfer | restore
- `state` — pending_payment | pending_docs | pending_registry | completed | failed | cancelled | refunded
- `domain` — ILIKE substring match
- `tld` — exact suffix match (`.id`, `.my.id`, `.com`)
- `date_from`, `date_to` — ISO date range pada `created_at`

**Response item** (Phase 2.6g — `payment_status` baru):
```json
{
  "id": "ORD-5001",
  "type": "register",
  "domain": "example.id",
  "tld": ".id",
  "registrant_name": "PT Example",
  "registrant_email": "ops@example.id",
  "status": "completed",
  "payment_status": "paid",
  "total_amount": 195000,
  "requires_documents": false,
  "created_at": "2026-05-11T03:24:57Z"
}
```

**`payment_status` enum** (derived dari `state` untuk UI badge):
| Value | Trigger state |
|---|---|
| `paid` | `completed` (sukses, sudah dibayar) |
| `unpaid` | `pending_payment`, `pending_docs`, `pending_registry` |
| `refunded` | `refunded` (delete dalam grace period, balance dikembalikan) |
| `failed` | `failed` (gagal di registry) |
| `cancelled` | `cancelled` (admin batal) |

**CSV export** — `GET /v1/orders/export.csv?<same query params>`. Stream
semua orders match filter sebagai CSV (10k rows tanpa pagination).

**Required scope**: `order:read`

---

> **Beda dengan "klaim intra-registrar" (reseller self-service).** Kalau domain
> SUDAH di registrar ini tapi milik reseller lain, gaining reseller bisa klaim
> sendiri pakai authcode dari owner lama — lihat bagian
> [Intra-registrar transfer](#intra-registrar-transfer-klaim-domain-antar-reseller)
> di bawah. **Tidak +1 tahun, tidak ada biaya.**
>
> **Beda dengan "internal transfer" admin.** Sama-sama pindah antar reseller di
> registrar ini, tapi versi admin (`POST /admin/v1/domains/{name}/transfer-internal`)
> tidak butuh authcode — admin paksa pindah by reseller_id (untuk
> konsolidasi/koreksi). Versi reseller (intra, di bawah) butuh authcode sebagai
> otorisasi.
>
> **Beda lagi dengan "import orphan".** Kalau domain ada di registry atas akun
> registrar kita tapi **belum ada di DB aplikasi** (migrasi sistem lama,
> registrasi out-of-band, DB out of sync), pakai **import**: admin portal →
> Domains → "Import Orphan", atau `POST /admin/v1/domains/import { domain,
> reseller_id }`. Backend EPP `<domain:info>` untuk ambil expiry/status/NS/ROID
> lalu INSERT ke DB dengan reseller tujuan. Tidak ada biaya, tidak +1 tahun —
> expiry diambil apa adanya dari registry. Admin-only.

#### Intra-registrar transfer (klaim domain antar reseller)

`POST /v1/domains/{name}/transfer-intra` — **scope: `domain:write`**

Gaining reseller (caller) klaim domain yang **sudah di registrar ini** tapi
milik reseller lain, pakai authcode dari owner lama. **Bukan** EPP transfer
(registry reject karena gaining = losing registrar) — cuma ganti kepemilikan
di DB.

```json
{ "auth_info": "authcode-dari-owner-lama" }
```

**Flow:**
1. Owner lama generate authcode: `POST /v1/domains/{name}/auth-info` (atau
   tombol "Get auth code" di portal). Backend simpan **sha256 hash** + expiry
   14 hari, kasih authcode plaintext sekali ke owner.
2. Owner lama beri authcode ke gaining reseller (out-of-band).
3. Gaining reseller submit `transfer-intra` dengan authcode itu.
4. Backend verify `sha256(authcode) == auth_info_hash` + belum expired. Cocok →
   pindah owner.

**Yang terjadi (tidak +1 tahun, tidak ada biaya, tanpa EPP):**
- `reseller_id` domain → gaining reseller. Expiry tetap.
- **NS + glue host** (host_objects in-bailiwick spt `ns1.<domain>`) ikut pindah.
- **Kontak** (registrant/admin/tech/billing) di-reset NULL — gaining set sendiri.
- Authcode di-clear (sekali pakai).

**Guard:**
- Domain harus `status=active` + tidak `clientTransferProhibited` (owner lama
  unlock dulu kalau locked).
- `auth_info` harus cocok hash + belum expired → else `403 invalid_auth`.
- Authcode yang di-generate **sebelum** fitur ini deploy belum punya hash →
  owner lama harus generate ulang.

**Error responses:**
- `404 not_found` — domain tidak ada di registrar ini (pakai transfer-request untuk domain registrar lain)
- `403 invalid_auth` — authcode salah/expired
- `400 transfer_failed` — domain locked, status bukan active, atau sudah milik caller

Webhook: emit `domain.intra_transfer` ke gaining reseller (payload: `domain`,
`from_reseller_id`, `hosts_moved`).

### Transfer-in (pindah domain ke kita dari registrar lain)

Reseller initiate transfer-in dengan auth code dari registrar lama. Backend
charge tier-effective price (= renew price, BUKAN register), kirim EPP
`<transfer op="request">` ke registry. Registry verify auth code + send
notification ke registrar lama. Kalau tidak di-reject dalam window (PANDI:
5 hari, Verisign: 5-7 hari), registry auto-approve dan domain pindah.

#### Pricing transfer

| Komponen | Charge |
|---|---|
| **Transfer-in fee** | = harga **renew** per tahun (bukan register). Per ICANN policy: transfer = extension period existing registration, bukan create baru. |
| **Period years** | 1+ tahun (extend expiry domain existing). Default 1. |
| **Premium domain** | Premium domain pakai premium renew price. Pre-flight `GET /v1/pricing/quote?domain=...&action=renew&years=N` untuk dapat exact price, kirim sebagai `premium_price_idr_ack`. |
| **Refund** | Kalau transfer **rejected** registry/admin, backend auto-refund full charge ke balance reseller. |

#### Document requirement (TLD .co.id, .ac.id, dst)

Untuk TLD yang require docs (PANDI: `.co.id`, `.ac.id`, `.or.id`, `.go.id`,
`.sch.id`), transfer-in butuh dokumen identitas baru — registrant transfer-in
kemungkinan beda dari registrant lama, jadi backend tidak bisa reuse dokumen
existing.

**Flow:**

1. **Upload docs dulu** sebelum submit transfer:
   ```
   POST /v1/documents/upload-url → PUT to S3 → POST /v1/documents
   dengan domain_name=<domain-yang-mau-transfer>, doc_type=NPWP/NIB/KTP/...
   ```
2. **Tunggu admin approve** semua required docs untuk TLD itu (status
   `approved`). Cek `/v1/documents?domain_name=...&status=approved`.
3. **Submit transfer-request**. Backend cek `AreDocsApprovedForDomain` —
   kalau approved, lanjut. Kalau belum, return:
   ```json
   {
     "error": {
       "code": "docs_required",
       "message": "TLD .co.id membutuhkan dokumen identitas (KTP/NIB/NPWP)
                   untuk transfer-in. Upload dokumen baru via POST
                   /v1/documents dengan domain_name=\"example.co.id\",
                   tunggu admin approve, lalu retry transfer-request."
     }
   }
   ```

Lihat section **Documents** di bawah untuk detail upload flow.

#### Submit transfer request

`POST /v1/domains/{name}/transfer-request` — **scope: `domain:write`**

```json
{
  "auth_info": "AUTHCODE_DARI_REGISTRAR_LAMA",
  "period_years": 1,
  "premium_price_idr_ack": 0
}
```

| Field | Required | Description |
|---|---|---|
| `auth_info` | yes | EPP authcode dari registrar asal (one-time secret). Reseller minta dulu via support registrar lama. |
| `period_years` | no | Default 1. Extend expiry dengan N tahun. Max 10. |
| `premium_price_idr_ack` | conditional | Wajib untuk premium domain (set = `total_price_idr` dari `/v1/pricing/quote?action=renew`). |

**Response (200):**
```json
{
  "data": {
    "order_id": "ORD-7821",
    "domain": "example.id",
    "tr_status": "pending",
    "requested_by": "RSL-0001",
    "requested_at": "2026-05-15T04:00:00Z",
    "charged": 215000,
    "balance_after": 99785000
  }
}
```

`tr_status` lifecycle:
- `pending` — registry pending, registrar lama belum decide (default 5 hari)
- `clientApproved` — registrar lama approve eksplisit
- `serverApproved` — auto-approved registry setelah window expire
- `clientRejected` / `serverRejected` — failed (refund auto)
- `clientCancelled` — reseller cancel via /transfer-cancel

#### Query transfer status

`GET /v1/domains/{name}/transfer-query` — **scope: `domain:read`**

Polling untuk cek status transfer di registry side. Backend juga punya
worker yang auto-poll setiap 5 menit + emit webhook `domain.transfer.completed`
saat trnData received.

#### Cancel pending transfer

`POST /v1/domains/{name}/transfer-cancel` — **scope: `domain:write`**

Cancel transfer-request yang masih `pending`. Refund full charge ke balance.
Tidak bisa cancel kalau sudah `clientApproved` / `serverApproved` (domain
sudah pindah).

#### Manual approve/reject (admin/registry-level — JARANG dipakai reseller)

`POST /v1/domains/{name}/transfer-approve` dan `POST .../transfer-reject` —
untuk skenario re-poll trnData kalau registry tidak send notif. Reseller
umumnya tidak perlu — auto-poll worker handle.

---

### Transfer-out (incoming transfer request dari registrar lain)

Saat reseller punya domain dan registrar lain initiate `<transfer op="request">`,
backend poll worker detect lewat `<domain:trnData>` dan flip status ke
`transfer_pending_out`. Reseller WAJIB approve atau reject sebelum deadline
(PANDI default 5 hari) — kalau tidak, registry auto-approve.

#### List pending transfer-out

`GET /v1/domains/transfer-out/pending`

```json
{
  "data": [
    {
      "name": "example.id",
      "reseller_id": "RSL-0001",
      "gaining_acid": "OTHER-REG",
      "requested_at": "2026-05-11T03:24:57Z",
      "deadline_at": "2026-05-16T03:24:57Z",
      "current_status": "transfer_pending_out"
    }
  ]
}
```

#### Approve transfer-out

`POST /v1/domains/{name}/transfer-out/approve`

Backend kirim EPP `<transfer op="approve">` ke registry, record decision
di DB. Email notifikasi otomatis ke reseller owner + registrant (kalau
notification rule `domain.transfer_out.approved` aktif).

#### Reject transfer-out

`POST /v1/domains/{name}/transfer-out/reject`

Backend kirim EPP `<transfer op="reject">`. Domain tetap di akun reseller.

**Required scope**: `domain:write`

---

### Documents (KYC upload untuk .co.id, .ac.id, dst)

TLD tertentu (`.sch.id`, `.ac.id`, `.or.id`, `.co.id`, `.go.id`) require
dokumen pendukung registrant sebelum domain bisa di-register di registry.
Saat register domain di TLD itu, response status = `pending_docs` + balance
ter-debit sebagai commitment. Reseller upload semua doc yang dibutuhkan
via endpoint di bawah. Admin verify → EPP `<create>` fire otomatis →
status flip ke `active`. Kalau admin reject: balance auto-refund + domain
status `deleted`.

Daftar lengkap doc types per TLD: `GET /v1/doc-types` (no auth — public catalog).

#### Upload dokumen (2-step flow via S3 presigned URL)

Upload dokumen pakai presigned URL — file di-PUT langsung ke object
storage (S3/MinIO/IDCloudHost), tidak lewat backend. Hemat bandwidth +
support file besar tanpa nge-bottleneck Go server.

**Step 1: Issue presigned PUT URL**

`POST /v1/documents/upload-url` — **scope: `document:write`**

```json
{
  "doc_type": "NPWP",
  "filename": "npwp-pt-idch-2026.pdf",
  "content_type": "application/pdf",
  "size_bytes": 1245678
}
```

**Response (200):**
```json
{
  "data": {
    "key": "RSL-0001/uuid-npwp-pt-idch-2026.pdf",
    "upload_url": "https://is3.cloudhost.id/domain/RSL-0001/...?X-Amz-Signature=...",
    "headers": { "Content-Type": "application/pdf" },
    "expires_at": "2026-05-14T03:15:00Z"
  }
}
```

**Step 2: Upload file via HTTP PUT (langsung ke S3, BUKAN ke backend kami)**

```bash
curl -X PUT "<upload_url>" \
     -H "Content-Type: application/pdf" \
     --data-binary @npwp-pt-idch-2026.pdf
# Expect: 200 OK (no body) — file masuk S3
```

**Step 3: Confirm upload + trigger OCR**

`POST /v1/documents` — **scope: `document:write`**

```json
{
  "key": "RSL-0001/uuid-npwp-pt-idch-2026.pdf",
  "doc_type": "NPWP",
  "filename": "npwp-pt-idch-2026.pdf",
  "size_bytes": 1245678,
  "content_type": "application/pdf",
  "domain_name": "example.co.id",
  "order_id": "ORD-5008",
  "registrant_handle_id": "rsl0001-5643"
}
```

| Field | Description |
|---|---|
| `key` | dari step 1 `data.key` — backend verify file ada di S3 |
| `doc_type` | `code` dari `/v1/doc-types` (mis. `NPWP`, `NIB`, `KTP_REG`, `NPSN`) |
| `domain_name` | Optional. Set kalau doc untuk domain tertentu. Kosong = KYB reseller-level. |
| `order_id` | Optional. Link ke order untuk admin context. |
| `registrant_handle_id` | Optional. Re-use doc untuk multiple domain milik registrant yang sama. |

**Response (201):** — sama dengan single-step lama, dengan `id`, `status`,
`av_scan_status`, dst.

**Verifikasi**: admin registrar verify via backoffice di
`/admin/v1/document-verification` — TIDAK ada endpoint reseller untuk
self-approve. Status lifecycle:

- `pending_verification` — initial upload, di-queue admin review
- `request_info` — admin minta tambahan info (lihat `reject_reason`)
- `approved` — admin verified, doc satisfies requirement
- `rejected` — admin reject (lihat `reject_reason`)
- `superseded` — replaced by newer upload

AV scan + OCR jalan async di worker setelah confirm — `av_scan_status` +
`extracted_data` populated dalam ~30 detik.

#### List dokumen own

`GET /v1/documents` — **scope: `document:read`**.
Query: `domain_name`, `doc_type`, `status`, `page`, `per_page`.

Return paginated list dokumen milik reseller (tidak include reseller lain).

#### Download dokumen own

`GET /v1/documents/{id}/download` — **scope: `document:read`**.

Return `{ "download_url": "https://...presigned..." }` valid 15 menit.
Browser/curl HTTP GET ke URL itu untuk dapat file. Tidak ada raw stream
dari backend — selalu via S3 presigned.

#### Re-upload setelah reject

Pakai flow upload 2-step yang sama dengan `doc_type` + `domain_name` yang
sama. Backend mark dokumen lama `superseded`, version baru jadi
`pending_verification`.

#### Track requirement status untuk domain

`GET /v1/domains/{name}/document-requirements`

```json
{
  "data": {
    "domain": "example.co.id",
    "required": [
      { "doc_type": "KTP_REG", "status": "approved", "uploaded_doc_id": "doc_..." },
      { "doc_type": "SIUP", "status": "pending_review", "uploaded_doc_id": "doc_..." },
      { "doc_type": "AKTA", "status": "missing" }
    ],
    "all_satisfied": false
  }
}
```

`all_satisfied = true` artinya admin sudah approve semua doc → domain
otomatis lanjut ke EPP `<create>` di workerflow background.

#### Webhook events terkait dokumen

Keputusan admin atas dokumen domain dikirim sebagai webhook (subscribe di
`POST /v1/webhooks`, detail payload di [Events available](#events-available)):

| Event | Kapan |
|---|---|
| `domain.docs_required` | Order domain butuh dokumen (dikirim saat order dibuat) |
| `document.approved` | Admin menyetujui satu dokumen |
| `document.rejected` | Admin menolak dokumen; alasan di `reject_reason` |
| `document.info_requested` | Admin meminta dokumen diunggah ulang |
| `domain.activated` | Semua dokumen disetujui, domain terdaftar di registry dan aktif |

Contoh payload `document.rejected`:

```json
{
  "event": "document.rejected",
  "event_id": "8b0d1a52-6a8f-4c1e-9d55-2f1f5e0b9a31",
  "occurred_at": "2026-10-31T06:46:57Z",
  "document_id": "05d1cb1d-b608-449e-a173-3e25eae503d7",
  "domain": "contoh.co.id",
  "order_id": "ORD-1029",
  "doc_type": "NIB_CO_ID",
  "status": "rejected",
  "reject_reason": "NIB tidak terbaca",
  "reviewed_at": "2026-10-31T06:46:57.997+00:00"
}
```

---|---|
| `document.uploaded` | Reseller upload baru |
| `document.approved` | Admin verify pass |
| `document.rejected` | Admin reject, payload include `rejection_reason` |
| `domain.docs_complete` | Semua doc untuk domain approved → EPP create akan fire |
| `domain.activated_after_docs` | EPP create sukses pasca-docs-approved |

---

### Billing & saldo

Reseller wallet kerja pre-paid: top-up dulu → saldo bertambah → tiap
register/renew/transfer **debit otomatis** dari saldo. Top-up manual bank
transfer wajib approval admin (verifikasi bukti transfer). Top-up otomatis
via payment gateway (Phase 2.6+) masuk langsung tanpa manual approval.

#### Buat top-up

`POST /v1/billing/topup` — **scope: `balance:read`**

```json
{
  "amount_idr": 50000000,
  "method": "manual_bank_transfer",
  "bank_code": "BCA",
  "reference": "0123456789-BCA-2026-05-29",
  "note": "Top-up Mei 2026",
  "proof_key": "_topup_proof/RSL-0042/abc...",
  "proof_filename": "transfer-bca.jpg",
  "proof_mime_type": "image/jpeg",
  "proof_size_bytes": 234567
}
```

**Response (201):**
```json
{
  "data": {
    "topup_id": "TOP-2026-05-0042",
    "amount_idr": 50000000,
    "method": "manual_bank_transfer",
    "reference": "0123456789-BCA-2026-05-29",
    "status": "pending_confirm",
    "balance_after": 12500000,
    "created_at": "2026-05-29T10:30:00Z"
  }
}
```

**Status:**
- `pending_confirm` — manual bank transfer, menunggu admin approve. `balance_after` = saldo SAAT INI (belum ditambah). Subscribe webhook `topup.approved` / `topup.rejected` untuk notifikasi.
- `completed` — auto-credit (gateway), `balance_after` = saldo BARU.

**Bukti transfer upload** (sebelum POST topup):
1. `POST /v1/billing/topup/proof-upload` body `{filename, mime_type, size_bytes}` → response `{key, upload_url, headers, max_size_bytes}`
2. PUT file ke `upload_url` (raw bytes, header sesuai response)
3. Pakai `key` di POST topup field `proof_key`

#### List top-up pending (menunggu approval)

`GET /v1/billing/topups/pending` — **scope: `balance:read`**

Top-up dengan status `pending_payment` / `pending_confirm` — belum jadi
ledger entry, belum credit saldo. Pakai untuk tampil "menunggu approval"
di UI reseller (Phase 2.10+).

**Response (200):**
```json
{
  "data": [
    {
      "id": "TOP-2026-05-0042",
      "amount_idr": 50000000,
      "method": "manual_bank_transfer",
      "reference": "0123456789-BCA-2026-05-29",
      "status": "pending_confirm",
      "created_at": "2026-05-29T10:30:00Z"
    }
  ]
}
```

Limit 50 row terbaru. Bukan paginated — kalau >50 pending, admin backlog
(unusual). TIDAK termasuk dalam perhitungan saldo aktif.

#### Saldo + ledger (buku besar)

`GET /v1/account/balance` — **scope: `balance:read`** — `{balance, available, held}` saldo aktif IDR.

`GET /v1/account/ledger?type=&page=&per_page=` — **scope: `balance:read`** — riwayat mutasi paginated. `type` filter: `credit | debit | refund | adjustment | hold | release`.

```json
{
  "data": [
    {
      "id": "ledger_...",
      "timestamp": "2026-05-29T10:35:00Z",
      "type": "credit",
      "description": "Top-up via manual_bank_transfer — approved by Pak Budi",
      "reference_type": "topup",
      "reference_id": "TOP-2026-05-0042",
      "amount": 50000000,
      "balance_after": 62500000
    }
  ],
  "meta": { "page": 1, "per_page": 50, "total": 134, "total_pages": 3 }
}
```

#### Invoice list

`GET /v1/billing/invoices?page=&per_page=&status=&year=` — **scope: `balance:read`**

Phase 2.6+ auto-generate per order (register/renew/transfer/restore) dan
per topup approval. Format `INV-YYYY-MM-NNNN` (per-bulan reset). Invoice
include PPN breakdown otomatis (subtotal + tax = total).

`GET /v1/billing/invoices/{display_id}` — detail dengan payment info kalau
sudah `paid`.

---

### Webhooks (event subscriptions)

Reseller subscribe ke event untuk receive notification real-time saat
state berubah (mis. domain registered, KYB approved, balance topped up).

#### Subscribe

`POST /v1/webhooks`

```json
{
  "url": "https://yourapp.com/webhooks/registrar",
  "events": ["domain.registered", "domain.renewed", "domain.expired"],
  "description": "WHMCS prod hook"
}
```

> **Signing secret di-generate oleh registrar, BUKAN Anda kirim.** Backend
> auto-generate HMAC secret saat create dan mengembalikannya **sekali** di
> response. Simpan saat itu juga — tidak bisa di-lihat lagi (hanya bisa
> di-rotate). Body create **tidak** menerima field `secret` maupun `active`
> (endpoint baru selalu `status=active`; ubah ke `paused` via PATCH).

**Response (201):**
```json
{
  "data": {
    "id": "a1b2c3d4-...",
    "url": "https://yourapp.com/webhooks/registrar",
    "events": ["domain.registered", "domain.renewed", "domain.expired"],
    "status": "active",
    "hmac_secret": "whsec_8f3a...e21c",
    "description": "WHMCS prod hook"
  }
}
```

`hmac_secret` cuma muncul di response create + `GET /v1/webhooks/{id}`
(detail by id). List endpoint (`GET /v1/webhooks`) **tidak** include secret.

Setiap delivery, backend kirim HTTP POST ke `url` dengan header:

| Header | Isi |
|---|---|
| `X-Event-Type` | nama event, mis. `domain.registered` |
| `X-Webhook-Id` | `event_id`; sama di setiap percobaan ulang (pakai untuk membuang duplikat) |
| `X-Webhook-Attempt` | percobaan ke berapa, mis. `2/10` (`test` untuk kirim tes) |
| `X-Signature` | `sha256=<hex>`: HMAC-SHA256(hmac_secret, raw_body) |
| `X-Webhook-Signature` | `t=<unix>,v1=<hex>`: HMAC-SHA256(hmac_secret, `"<unix>.<raw_body>"`). Tolak kalau `t` lebih dari 5 menit dari jam Anda (anti-replay) |

Body adalah JSON berisi field payload event ditambah `event`, `event_id`, dan
`occurred_at`.

**Pengiriman & retry.** Event dikirim minimal sekali (at-least-once). Endpoint
dianggap menerima kalau membalas 2xx dalam 10 detik. Kalau gagal, dicoba ulang
sampai 10 kali dengan jeda 30 detik yang berlipat (maksimal 1 jam per jeda,
total sekitar 3,5 jam). Percobaan ulang hanya dikirim ke endpoint yang gagal.
Simpan `event_id` yang sudah diproses dan abaikan yang berulang.

**Kirim tes.** `POST /v1/webhooks/{id}/test` mengirim event `webhook.test`
sekarang juga ke endpoint itu (tanda tangan sama dengan event sungguhan) dan
mengembalikan `{event_id, status_code, latency_ms, success}`. Tombol
"Kirim tes" di portal memakai endpoint ini.

Verify di endpoint Anda (bandingkan raw body, bukan parsed JSON):

```python
import hmac, hashlib
expected = "sha256=" + hmac.new(
    SECRET.encode(), request.body, hashlib.sha256
).hexdigest()
assert hmac.compare_digest(expected, request.headers["X-Signature"])
```

#### Events available

Hanya event di tabel ini yang benar-benar di-emit. Subscribe ke nama event
**konkret** — wildcard (`domain.*`) tidak didukung (matching exact).

| Event | When |
|---|---|
| `domain.status_changed` | Status domain berubah, dari jalur mana pun. Payload: `domain`, `previous_status`, `status`, `expires_at`, `changed_at` |
| `domain.activated` | Domain yang menunggu dokumen (`pending_docs`) kini `active` di registry. Payload sama dengan `domain.status_changed` |
| `domain.docs_required` | Order domain butuh dokumen. Payload: `domain`, `order_id`, `tld`, `required_docs` |
| `document.approved` | Dokumen domain disetujui admin. Payload: `document_id`, `domain`, `order_id`, `doc_type`, `status`, `reviewed_at` |
| `document.rejected` | Dokumen domain ditolak admin. Payload sama + `reject_reason` |
| `document.info_requested` | Admin minta dokumen diunggah ulang |
| `domain.registered` | Domain create sukses (untuk TLD berdokumen: saat order dibuat, `deferred: true`; aktifnya lewat `domain.activated`) |
| `domain.renewed` | Renew sukses |
| `domain.updated` | NS / registrant / DNSSEC di-update |
| `domain.deleted` | Domain dihapus (DB row + EPP `<domain:delete>`) |
| `domain.restored` | RGP restore sukses |
| `domain.expired` | Lifecycle worker NS-swap ke parking |
| `domain.expiring_soon` | Reminder berkala — 90/30/15/7/1 hari sebelum expiry (configurable) |
| `domain.deleted_after_expired` | Auto-delete pasca grace period |
| `proxy.activated` | Layanan proxy terpasang di registry. Payload: `domain`, `subscription_id`, `alias_email`, `provider_name` |
| `proxy.deactivated` | Layanan proxy berhenti, kontak asli dipasang kembali. Payload: `domain`, `subscription_id`, `reason` (`cancelled`, `not_renewed`, `domain_gone`, `transferred_out`, `revealed`, `abuse`, `admin`), opsional `refunded`, `alias_grace_days` |
| `proxy.provision_failed` | Registry menolak kontak proxy setelah beberapa percobaan; biaya dikembalikan. Payload: `domain`, `subscription_id`, `refunded`, `reason` |
| `proxy.renewed` | Perpanjangan proxy ditagih (mengikuti perpanjangan domain). Payload: `domain`, `subscription_id`, `paid_until`, `total` |
| `proxy.payment_failed` | Saldo kurang saat perpanjangan proxy. Payload: `domain`, `subscription_id`, `paid_until`, `message` |
| `proxy.delivery_failed` | Email yang diteruskan ke alamat asli pelanggan terus ditolak (3 hard bounce dalam 7 hari). Payload: `domain`, `subscription_id`, `message` |
| `domain.glue_setup_failed` | Post-register glue/in-bailiwick NS setup gagal (perlu manual fix) |
| `domain.transfer.requested` | Transfer-in initiate by reseller |
| `domain.transfer.completed` | Transfer-in approved (real expDate dari registry trnData) |
| `domain.transfer_in.cancelled` | Transfer-in dibatalkan atau gagal |
| `domain.entered_redemption` | Domain expired masuk masa tebus (redemption); bisa di-restore |
| `domain.transfer_out.requested` | Registrar lain initiate transfer-out (perlu reseller decide) |
| `domain.transfer_out.approved` | Reseller approve transfer-out |
| `domain.transfer_out.rejected` | Reseller reject transfer-out |
| `domain.transfer_out.completed` | Transfer-out selesai — domain resmi keluar (status `transferred`) |
| `domain.intra_transfer` | Domain di-klaim via intra-registrar transfer (ke gaining reseller) |
| `domain.registrant_changed` | Change of Registrant — registrant diubah (notice ke registrant lama+baru, +60-day lock) |
| `domain.post_expiry_notice` | ERRP — notice setelah expiry (renew sebelum delete + fee disclosure) |
| `domain.wdrp_reminder` | WDRP — reminder tahunan review data WHOIS registrant |
| `autorenew.succeeded` | Auto-renew worker berhasil renew sebelum expiry |
| `autorenew.failed` | Auto-renew gagal (error registry / EPP) |
| `autorenew.insufficient_balance` | Auto-renew skip karena saldo kurang |
| `topup.approved` | Admin approve manual bank transfer top-up — saldo bertambah |
| `topup.rejected` | Admin tolak bukti transfer — saldo TIDAK bertambah, alasan di payload |
| `topup.cancelled_post_approve` | Admin batalkan top-up yang sudah completed — saldo dikurangi balik |
| `balance.adjusted` | Admin manual credit/debit saldo (koreksi data) — `direction` = "credit"/"debit" |
| `reseller.kyb_approved` | Aplikasi reseller di-approve admin pasca-review KYB |
| `reseller.kyb_rejected` | Aplikasi reseller ditolak admin (terminated) |

**Required scope**: `webhook:write`

#### Detail (include secret)

`GET /v1/webhooks/{id}` — **scope: `webhook:write`**. Return endpoint +
`hmac_secret` + `description`. Pakai untuk re-fetch secret kalau hilang.

#### Update

`PATCH /v1/webhooks/{id}` — **scope: `webhook:write`**. Partial update:
`url`, `events`, `status` (`active`|`paused`), `description`. Secret tidak
bisa di-ubah lewat sini (rotate via endpoint terpisah / re-create).

#### Delete

`DELETE /v1/webhooks/{id}` — **scope: `webhook:write`**. Endpoint non-aktif;
delivery log lama tetap tersimpan untuk audit.

#### Stats (KPI agregat)

`GET /v1/webhooks/stats` — **scope: `webhook:write`** (semua endpoint webhook share scope ini)

Aggregate KPI untuk dashboard portal reseller (success rate 7 hari,
failed 24 jam, retry queue). Single query, ringan — bisa di-poll.

**Response (200):**
```json
{
  "data": {
    "success_rate_7d": 98.4,
    "failed_24h": 3,
    "retrying": 1,
    "total_7d": 1280
  }
}
```

- `success_rate_7d` — percentage (0..100), 0 kalau belum ada delivery.
- `failed_24h` — delivery `success=false` dalam 24 jam terakhir (exclude
  status_code 524 yang masih di-retry).
- `retrying` — count delivery dengan status_code 524 (transient timeout
  yang akan di-retry worker).
- `total_7d` — total delivery dalam 7 hari (denominator success rate).

#### Deliveries log

`GET /v1/webhooks/deliveries?filter=&page=&per_page=&endpoint_id=`

Paginated delivery history. Filter: `success | failed | retrying`.

### Layanan proxy (WHOIS/RDAP proxy)

Saat proxy aktif, RDAP/WHOIS menampilkan data penyedia proxy registrar
sebagai registrant/admin/tech/billing, dengan email alias unik per domain
(`<16 karakter>@<domain-alias>`) yang diteruskan ke email asli pelanggan.
Data asli tetap tersimpan di registrar dan hanya dibuka sesuai kebijakan
disclosure (lihat halaman publik `/proxy-service`). Scope API key: `domain:read`
untuk GET, `domain:write` untuk perubahan.

| Method | Path | Keterangan |
|---|---|---|
| GET | `/v1/proxy/pricing` | Harga per tahun per TLD untuk tier Anda, `enabled`, `terms_url`, `refund_window_days` |
| GET | `/v1/proxy/domains/{name}` | `{subscription, charges, eligible, ineligible_reason?, quote?}` |
| POST | `/v1/proxy/domains/{name}/quote` | Body `{voucher_code?}`. Rincian biaya tanpa menagih |
| POST | `/v1/proxy/domains/{name}` | Body `{voucher_code?, auto_renew?}`, header `Idempotency-Key` disarankan. 202 `{subscription, charge}` |
| PATCH | `/v1/proxy/domains/{name}` | Body `{auto_renew}` |
| DELETE | `/v1/proxy/domains/{name}` | Hentikan proxy; kontak asli dipasang kembali oleh worker (status `deprovisioning` lalu `ended`) |
| GET | `/v1/proxy/subscriptions` | Daftar langganan (`status`, `q`, `page`, `per_page`) |

Aturan tagihan:
- Masa layanan mengikuti tanggal kedaluwarsa domain. Aktivasi di tengah masa
  ditagih prorata per bulan kalender (minimal 1 bulan) sampai kedaluwarsa.
- Setelah domain diperpanjang, proxy dengan `auto_renew: true` ditagih untuk
  periode baru secara otomatis. Saldo kurang: event `proxy.payment_failed`,
  dicoba ulang harian, dan proxy berhenti 7 hari setelah masa bayar habis.
- Voucher berlaku kalau `applies_to` voucher memuat `proxy`.
- Pajak (PPN) dihitung sama dengan order domain.

Status langganan: `pending_domain` (dibeli bersama transfer masuk, menunggu
transfer selesai), `provisioning`, `active`, `deprovisioning`, `ended`,
`failed` (registry menolak; biaya dikembalikan).

Kode error: `proxy_disabled`, `tld_not_supported`, `domain_not_found`,
`domain_not_eligible`, `domain_expired`, `registrant_missing`, `proxy_exists`,
`proxy_cleanup_pending`, `price_not_set`, `voucher_rejected` (422),
`insufficient_balance` (402), `proxy_not_found`.

Saat proxy aktif, `GET /v1/domains/{name}` mengembalikan blok `proxy` dan
kontak di detail adalah kontak ASLI pelanggan. `PATCH /v1/domains/{name}`
dengan `new_registrant_handle_id` atau handle peran mengubah data asli
tersebut (tidak dikirim ke registry); perubahan registrant tetap memicu lock
transfer 60 hari dan notifikasi seperti Change of Registrant.

Registrasi dan transfer bisa langsung memesan proxy:

```json
{ "name": "contoh.com", "period_years": 1, "registrant_handle_id": "owner",
  "proxy": true, "proxy_voucher_code": "PROXY50" }
```

Respons berisi `"proxy": {"requested": true, "enabled": true}` atau
`"enabled": false, "error": "..."`. Registrasi tetap berhasil walau proxy gagal.

---

## WHMCS plugin download

`GET /v1/whmcs/latest` — **scope: `domain:read`** (any authenticated reseller)

Metadata module WHMCS terbaru yang tersedia di server untuk di-download.
Backend scan `whmcs/dist/registrar-*.zip` di filesystem (di-build oleh
`deploy/ubuntu/03-app-deploy.sh`).

**Response (200):**
```json
{
  "data": {
    "name": "registrar",
    "display_name": "Registrar (REST API)",
    "version": "1.2.0",
    "released": "2026-05-27",
    "size_bytes": 18560,
    "size_human": "18.1 KB",
    "download_url": "/whmcs/download/1.2.0",
    "versions": ["1.2.0", "1.1.0", "1.0.0"],
    "changelog": "Fix transfer-in premium ack pakai harga renew (bukan register) — match backend pricing.",
    "available": true
  }
}
```

Kalau `available=false`, field `message` menjelaskan kenapa (mis. ZIP
belum di-build di server). Frontend handle ini dengan warning banner.

`GET /v1/whmcs/download` — stream latest ZIP dengan
`Content-Disposition: attachment; filename="registrar-<v>.zip"`.

`GET /v1/whmcs/download/{version}` — pin ke versi spesifik (semver
`MAJOR.MINOR.PATCH[-pre]` only). Pakai untuk rollback ke versi
sebelumnya.

---

## Webhook payload format

Body POST = **payload event langsung** (flat JSON object), BUKAN envelope.
Nama event ada di header `X-Event-Type`, bukan di body. Field per event
beda-beda. Contoh body `domain.registered`:

```http
POST /webhooks/registrar HTTP/1.1
X-Event-Type: domain.registered
X-Signature: sha256=8f3a...e21c
Content-Type: application/json

{
  "order_id": "ORD-5001",
  "domain": "example.id",
  "tld": ".id",
  "period_years": 1,
  "charged_idr": 150000,
  "expires_at": "2027-05-11T00:00:00Z",
  "registered_at": "2026-05-11T03:24:57Z",
  "deferred": false
}
```

Contoh body `domain.renewed`:

```json
{
  "order_id": "ORD-5002",
  "domain": "example.id",
  "period_years": 1,
  "charged_idr": 150000,
  "expires_at": "2028-05-11T00:00:00Z"
}
```

> Routing event di sisi Anda: baca header `X-Event-Type` untuk tahu jenis
> event, lalu parse body sesuai event tersebut. Jangan asumsikan ada field
> `event_type`/`event_id` di dalam body.

**Retry policy**: backend retry maksimal **3x** dengan exponential backoff
**30s → 60s → 120s**. Setelah 3 attempt gagal, event di-mark `failed` dan
tidak di-retry lagi (cek di Delivery log portal). Endpoint Anda HARUS return
HTTP 2xx — non-2xx atau timeout dihitung gagal.

---

## Quick start

### Python (requests)

```python
import requests, os, uuid

API = "https://api.registrar.id/v1"
TOKEN = os.environ["REGISTRAR_API_KEY"]  # rsl_live_...

headers = {
    "Authorization": f"Bearer {TOKEN}",
    "Content-Type": "application/json",
}

# 1. Cek availability
res = requests.post(f"{API}/domains/check", json={
    "names": ["mybiz.id"]
}, headers=headers)
print(res.json())

# 2. Buat contact dulu
contact = requests.post(f"{API}/contacts", json={
    "handle_id": "mybiz-owner",
    "type": "organization",
    "name": "John Doe",
    "organization": "PT My Biz",
    "email": "owner@mybiz.id",
    "phone": "+62.218001234",
    "address": {
        "street": "Jl. Demo 1", "city": "Jakarta",
        "postal_code": "10110", "country_code": "ID",
    },
}, headers=headers).json()
handle = contact["data"]["handle_id"]

# 3. Register domain
register = requests.post(f"{API}/domains",
    headers={**headers, "Idempotency-Key": str(uuid.uuid4())},
    json={
        "name": "mybiz.id",
        "period_years": 1,
        "nameservers": ["ns1.example.id", "ns2.example.id"],
        "registrant_handle_id": handle,
        "auto_renew": True,
    },
).json()
print(register)
```

### Node.js (axios)

```javascript
const axios = require('axios');
const { v4: uuid } = require('uuid');

const api = axios.create({
  baseURL: 'https://api.registrar.id/v1',
  headers: { Authorization: `Bearer ${process.env.REGISTRAR_API_KEY}` },
});

async function registerDomain(name, handleId) {
  // Check first
  const check = await api.post('/domains/check', { names: [name] });
  if (!check.data.data.results[0].available) {
    throw new Error(`Domain ${name} tidak tersedia`);
  }

  // Register
  const order = await api.post('/domains', {
    name,
    period_years: 1,
    nameservers: ['ns1.example.id', 'ns2.example.id'],
    registrant_handle_id: handleId,
  }, { headers: { 'Idempotency-Key': uuid() } });

  console.log('Registered:', order.data.data);
}
```

### PHP (WHMCS-style)

```php
<?php
$ch = curl_init('https://api.registrar.id/v1/domains/check');
curl_setopt($ch, CURLOPT_HTTPHEADER, [
    'Authorization: Bearer ' . getenv('REGISTRAR_API_KEY'),
    'Content-Type: application/json',
]);
curl_setopt($ch, CURLOPT_POST, 1);
curl_setopt($ch, CURLOPT_POSTFIELDS, json_encode([
    'names' => ['example.id']
]));
curl_setopt($ch, CURLOPT_RETURNTRANSFER, true);

$response = json_decode(curl_exec($ch), true);
print_r($response);
```

---

## Sandbox / Testing

⚠ **Currently no separate sandbox endpoint.** Test pakai:

1. **Domain `.my.id` di staging** — TLD subset PANDI tanpa KYB
2. **Bypass real registry**: set `EPP_DRIVER=mock` di backend env (dev only)
3. **Real PANDI test channel**: contact PANDI PANDI registry portal untuk test creds

PANDI charge real money untuk register `.id` di test channel. Recommend
register 1-2 test domain, verify integration, lalu delete dalam grace period
(refundable).

---

## Rate limits

| Endpoint group | Limit | Per |
|---|---|---|
| `/domains/check` | 60 req/min, burst 10 | reseller |
| `/domains` POST/PATCH | 30 req/min, burst 5 | reseller |
| `/contacts` POST | 30 req/min, burst 5 | reseller |
| Read-only GET | 600 req/min | reseller |

Header response: `X-RateLimit-Remaining` + `X-RateLimit-Reset`. Hit limit
return 429 dengan `Retry-After`.

---

## Support + Status

- **Status page**: https://status.registrar.id (uptime + incident history)
- **API changelog**: https://api.registrar.id/changelog (breaking change notices)
- **Email**: developers@registrar.id
- **Docs latest**: https://github.com/shidex/registrar/blob/main/docs/api/reseller-api.md

API ini follow [semver](https://semver.org/). Breaking change minimum 90 hari
deprecation notice via changelog + email ke reseller portal owner.