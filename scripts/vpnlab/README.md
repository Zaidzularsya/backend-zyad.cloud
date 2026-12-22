# Lab VPN router (RouterOS asli, tanpa root)

Menguji script onboarding, `vpnagent`, OpenVPN, WireGuard, dan firewall hub terhadap RouterOS sungguhan di QEMU.
Tidak perlu root, Docker, KVM, atau server. Tidak ada yang dipasang di host.

```bash
scripts/vpnlab/fetch.sh            # sekali: image CHR 6.49.10 dan 7.8, QEMU, OpenVPN -> .cache/ (gitignore)
scripts/vpnlab/run.sh v6           # OpenVPN, RouterOS v6
scripts/vpnlab/run.sh v7           # WireGuard, RouterOS v7
scripts/vpnlab/run.sh v7-openvpn   # OpenVPN, RouterOS v7
```

Kebutuhan: Linux dengan user namespace tanpa root, modul kernel `wireguard`, `tun`, `veth`, dan `nf_tables`; paket `wireguard-tools`,
`nftables`, `iproute2`, `openssl`, `openssh-client`, `python3`, `curl`, `unzip`, `apt`/`dpkg`; Go; RAM bebas ±1 GB per lab.
Satu varian butuh 8-14 menit (emulasi tanpa KVM), jalankan bergantian bila RAM terbatas. Log ada di `.cache/log/<varian>/`. Router yang tidak kembali setelah reboot meninggalkan `r<n>.console.log` dan `r<n>.screen.ppm` di sana;
`VPNLAB_REBOOTS=<n>` mengulang langkah reboot. Argumen tambahan diteruskan ke tes, dan versi RouterOS bisa diganti:

```bash
scripts/vpnlab/fetch.sh 7.24.8
VPNLAB_V7=7.24.8 scripts/vpnlab/run.sh v7
```

## Susunan

```text
r1, r2 (QEMU, di balik NAT) --1194/tcp, 51820/udp--> hub --wg0--> backend (tes Go sebagai API)
```

Setiap kotak punya network namespace sendiri tanpa rute ke host, LAN, atau internet. Semua proses berada di satu PID namespace,
jadi berhenti bersama. Direktori kerja (berisi kunci) dihapus saat selesai.

| File | Isi |
|---|---|
| `hub.nft.tmpl`, `hub.ovpn.tmpl` | Konfigurasi hub, **dipakai juga saat pemasangan hub sungguhan**. `VPNLAB_NFT_TEMPLATE=<file>` menguji template lain |
| `ros.py` | Mengetik ke console serial atau SSH router seperti orang menempel script |
| `bridge.py` | TCP <-> unix socket, penghubung melewati batas namespace |
| `run.sh ctl ...` | Dipakai tes untuk merusak dan memulihkan hub |

Tesnya `internal/modules/mikrotik/service/vpn_lab_test.go` (build tag `mikrotikvpnlab`).

## Mode manual

`run.sh up 6.49.10 7.8` menyalakan hub dan router saja.

`run.sh app` menjalankan API dan worker **di dalam** lab. API tersedia di `http://127.0.0.1:3100` (`VPNLAB_APP_PORT`).
Database harus `zyad_test`, nama lain ditolak: worker berjalan dengan isolir `on` dan mengubah data yang ditemuinya. Migration dijalankan
otomatis, Redis memakai proses sendiri. SMTP, WhatsApp, dan DOKU kosong, dan lab tidak punya jalan keluar.

```bash
set -a; eval "$(grep '^TEST_DB_' .env)"; set +a
SEED_ADMIN_NAME=.. SEED_ADMIN_USERNAME=.. SEED_ADMIN_EMAIL=.. SEED_ADMIN_PASSWORD=.. scripts/vpnlab/run.sh app   # SEED_* opsional
```

## Batas lab

- Tanpa `newuidmap`, namespace hanya punya satu uid, jadi `user`/`group` di `hub.ovpn.tmpl` dilepas. Login dan `ccd` lewat akun tanpa hak
  khusus harus diperiksa saat hub dipasang.
- CHR bukan router fisik: flash lambat, CPU MIPS/ARM, dan terminal Winbox tidak teruji.
