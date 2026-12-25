#!/usr/bin/env bash
# Downloads what the lab needs into .cache/ (gitignored). Nothing is installed.
#   fetch.sh [version...]   default: 6.49.10 7.8
set -euo pipefail
cd "$(dirname "${BASH_SOURCE[0]}")"
umask 022
mkdir -p .cache/{img,debs,dl}
cd .cache

# SHA-256 of the unpacked chr-<version>.img. MikroTik publishes no checksums for
# these files, so the values were recorded on first download (over HTTPS).
declare -A IMG_SHA=(
  [6.49.10]=8f53acad5bab86db4d2e1d08f66ae30319e6f4c701af03241ed6d2fbb7a352a3
  [7.8]=8f87c12a3b1668934c4434a7e70d2190599b2742eaed76a2641daafa8b2bd25a
  [7.24.8]=8ecc9b23309e1f8c2324b49912bdb0f45911322a778da4b589abda4291b37633
)
CHUNK=1000000

# The server limits the speed of each connection, so ranges are fetched in parallel.
fetch_ranges() { # url file
  local url=$1 out=$2 size n i
  size=$(curl -fsSI --retry 5 "$url" | tr -d '\r' | awk 'tolower($1)=="content-length:"{print $2}')
  [[ $size =~ ^[0-9]+$ ]] || { echo "no size for $url" >&2; return 1; }
  n=$(((size + CHUNK - 1) / CHUNK))
  rm -rf "$out.parts" && mkdir "$out.parts"
  for ((i = 0; i < n; i++)); do
    printf '%s-%s %05d\n' $((i * CHUNK)) $((i * CHUNK + CHUNK - 1)) "$i"
  done | xargs -P 16 -L 1 sh -c 'curl -fsS --retry 8 --retry-all-errors --max-time 180 -r "$2" -o "$1/$3" "$0"' "$url" "$out.parts"
  cat "$out.parts"/* >"$out"
  rm -rf "$out.parts"
  [[ $(stat -c %s "$out") == "$size" ]] || { echo "incomplete: $url" >&2; return 1; }
}

fetch_image() { # version
  local v=$1 img=img/chr-$1.img sum
  [[ $v =~ ^[67]\.[0-9.]+$ ]] || { echo "bad version: $v" >&2; return 1; }
  if [[ ! -f $img ]]; then
    echo "image $v"
    fetch_ranges "https://download.mikrotik.com/routeros/$v/chr-$v.img.zip" "dl/chr-$v.zip"
    unzip -p "dl/chr-$v.zip" >"$img.tmp"
    mv "$img.tmp" "$img"
    rm "dl/chr-$v.zip"
  fi
  sum=$(sha256sum "$img" | cut -d' ' -f1)
  if [[ $sum != "${IMG_SHA[$v]:-}" ]]; then
    if [[ -n ${IMG_SHA[$v]:-} || ${VPNLAB_ACCEPT_UNKNOWN:-} != 1 ]]; then
      echo "SHA-256 of chr-$v.img is $sum, expected ${IMG_SHA[$v]:-no known value (VPNLAB_ACCEPT_UNKNOWN=1 accepts it)}" >&2
      rm -f "$img"
      return 1
    fi
  fi
}

# Debian packages come through apt-get download: apt checks their SHA-256
# against the signed index, and a pinned URL would vanish with the next update.
PACKAGES=(
  qemu-system-x86 qemu-system-common qemu-system-data seabios ipxe-qemu
  libslirp0 libfdt1 liburing2 libpmem1 libndctl6 libdaxctl1 libibverbs1 librdmacm1t64
  libcacard0 libbrlapi0.8 libusbredirparser1t64
  openvpn libpkcs11-helper1t64 liblzo2-2 libnl-genl-3-200 libnl-3-200 libcap-ng0
)
fetch_packages() {
  [[ -f root/.complete ]] && return
  echo "packages: ${PACKAGES[*]}"
  rm -rf root debs && mkdir debs root
  (cd debs && apt-get download "${PACKAGES[@]}")
  local d
  for d in debs/*.deb; do dpkg-deb -x "$d" root; done
  touch root/.complete
}

fetch_packages
versions=("$@")
[[ $# -gt 0 ]] || versions=(6.49.10 7.8)
for v in "${versions[@]}"; do fetch_image "$v"; done
echo "ready: $PWD"
