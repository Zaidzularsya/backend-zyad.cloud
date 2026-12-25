# IDCloudHost Reseller — DNS Terkelola (DNSCloud.ID)

Dokumen ini mendokumentasikan fitur **DNS Terkelola (DNSCloud.ID)** yang tersedia pada portal reseller IDCloudHost (`Dashboard > DNS Terkelola`) serta implikasinya terhadap arsitektur **Auto-DNS + Caddy On-Demand TLS** di Zyad Cloud.

![DNS Terkelola DNSCloud.ID](./assets/managed-dns-dnscloud.png)

---

## 1. Cara Kerja di Portal IDCloudHost

IDCloudHost SRS tidak mengelola record DNS (`A`, `AAAA`, `CNAME`, `TXT`, `MX`) secara native di dalam Reseller API `v1` (API `v1` hanya mengelola **nameservers**, **glue/host objects**, dan **DNSSEC** via `/v1/domains/{name}` dan `/v1/hosts`). Sebagai gantinya, portal menyediakan integrasi opsional ke **DNSCloud.ID**:

1. **Hubungkan Token API DNSCloud:**
   - Buat token API di panel DNSCloud (`Pengaturan > Token`), format berawalan **`dcid_...`**.
   - Tempelkan token di halaman `Dashboard > DNS Terkelola` lalu klik **Hubungkan**.
   - Token divalidasi langsung ke DNSCloud sebelum disimpan, lalu disimpan terenkripsi dan tidak pernah ditampilkan kembali (jika hilang, buat token baru di DNSCloud).
2. **Aktifkan Zona per Domain:**
   - Buka detail salah satu domain → tab **DNS** → tekan *Kelola DNS di DNSCloud* agar zona DNS dibuatkan pada akun DNSCloud.
3. **Delegasikan Nameserver:**
   - Salin nameserver yang dihasilkan oleh DNSCloud lalu pasang pada tab **Nameservers & DNSSEC** di portal domain.
   - *Penting:* Selama nameserver domain belum diarahkan ke nameserver DNSCloud, record DNS yang dibuat belum berpengaruh pada resolusi publik.
4. **Kelola DNS Records:**
   - Tambahkan atau ubah record DNS (`A`, `CNAME`, `TXT`, `MX`, dll.) pada tab **DNS**.

---

## 2. Implikasi Arsitektur untuk Auto-DNS di Zyad Cloud

Karena API reseller IDCloudHost (`API-Docs-Reseller.md`) menerima parameter `nameservers` saat registrasi (`POST /v1/domains`) dan pembaruan (`PATCH /v1/domains/{name}`), Zyad Cloud memerlukan **Authoritative DNS Provider** tersendiri agar tenant yang membeli domain tidak perlu mengatur record `A`/`CNAME` secara manual.

Dua opsi yang bersih untuk dipasangkan dengan backend Go Zyad Cloud:

| Opsi | Cara Kerja Otomatis di Backend Go | Kelebihan | Catatan |
|---|---|---|---|
| **Opsi A — Cloudflare DNS API** *(Direkomendasikan jika zona Cloudflare sudah dipakai infra Zyad)* | 1. Buat zone di Cloudflare via API → dapatkan pasangan `ns1/ns2.cloudflare.com`.<br>2. Buat record `A` (`@` dan `www`) mengarah ke IP server Zyad (DNS-only agar Caddy On-Demand TLS menangani HTTPS langsung).<br>3. Kirim `nameservers` tersebut pada `POST /v1/domains` di IDCloudHost. | API sangat matang & terdokumentasi jelas, Anycast global cepat, gratis untuk DNS-only, serta konsisten dengan stack Cloudflare yang sudah dipakai di `zyad.cloud`. | Cek kuota pending zone di akun Cloudflare saat volume tumbuh besar. |
| **Opsi B — DNSCloud.ID API** *(Integrasi bawaan portal IDCloudHost)* | Hubungkan akun DNSCloud (`dcid_...`), buat zona & record `A`/`CNAME` melalui API DNSCloud.ID, lalu delegasikan nameserver DNSCloud ke domain yang didaftarkan di IDCloudHost. | Terlihat langsung di tab **DNS** portal IDCloudHost sehingga memudahkan tim ops memeriksa record dari satu portal. | Perlu verifikasi dokumentasi REST API DNSCloud.ID secara terpisah serta limit zona per akun. |

> [!NOTE]
> Apa pun penyedia DNS yang dipilih, alur akhir ke Zyad Cloud tetap identik: setelah `A` record apex domain (`@`) dan `www` mengarah ke server produksi Zyad dan record aktif ditulis ke tabel `organization_domains` (`type=custom`, `status=active`), **Caddy On-Demand TLS** akan memvalidasi domain melalui `GET /api/v1/internal/domains/allow` dan menerbitkan sertifikat SSL secara otomatis.
