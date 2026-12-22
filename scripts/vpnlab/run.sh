#!/usr/bin/env bash
# Rootless lab: real RouterOS routers, a VPN hub and a backend, each in its own
# network namespace without a route to the host, the LAN or the internet.
# See README.md.
#
#   run.sh v6 | v7 | v7-openvpn     run the checks of one variant
#   run.sh app                      run API + worker inside the lab
#   run.sh up <routeros version>... start hub and routers, then wait
set -euo pipefail

LAB=$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)
REPO=$(cd "$LAB/../.." && pwd)
CACHE=$LAB/.cache

HUB_WAN=10.99.0.1 BACKEND_WAN=10.99.0.2 # routers: 10.99.0.11, .12, .13
HUB_WG=10.99.1.1 BACKEND_WG=10.99.1.2   # wg0 between hub and backend
API_PORT=3000

die() { echo "vpnlab: $*" >&2; exit 1; }
in_ns() { local ns=$1; shift; nsenter --net="/run/netns/$ns" -- "$@"; }

# Programs extracted from .deb packages find their libraries here.
packaged() {
  local root=$CACHE/root libs
  libs=$(find "$root" -name '*.so*' -printf '%h\n' | sort -u | paste -sd:)
  exec env LD_LIBRARY_PATH="$libs" QEMU_MODULE_DIR="$root/usr/lib/x86_64-linux-gnu/qemu" "$@"
}

# spawn <name> <namespace> <command...>: background process with a log and a pid
# file. Every step execs, so the pid is that of the command itself.
spawn() {
  local name=$1 ns=$2; shift 2
  nsenter --net="/run/netns/$ns" -- "$@" >>"$WORK/log/$name.log" 2>&1 </dev/null &
  echo $! >"$WORK/pid/$name"
}

stop() { # name
  local file=${WORK:?}/pid/${1:?} pid
  [[ -f $file ]] || return 0
  pid=$(cat "$file")
  kill "$pid" 2>/dev/null || true
  for _ in $(seq 50); do kill -0 "$pid" 2>/dev/null || return 0; sleep 0.1; done
  kill -9 "$pid"
}

wait_for() { # seconds, command...
  local end=$((SECONDS + $1)); shift
  until "$@" 2>/dev/null; do ((SECONDS < end)) || return 1; sleep 0.2; done
}

render() { # template output KEY=value...
  local tmpl=$1 out=$2 kv args=(); shift 2
  for kv in "$@"; do args+=(-e "s|@${kv%%=*}@|${kv#*=}|g"); done
  sed "${args[@]}" "$tmpl" >"$out"
  if grep -v '^#' "$out" | grep -nE '@[A-Z_]+@'; then die "unreplaced marker in $out"; fi
}

monitor() { # router command: one command to the QEMU monitor of a router
  python3 -c 'import socket, sys, time
s = socket.socket(socket.AF_UNIX); s.connect(sys.argv[1]); s.sendall(sys.argv[2].encode() + b"\n"); time.sleep(2)' \
    "$WORK/r$1.mon" "$2"
}

# ---------------------------------------------------------------- hub control
# Used by the tests as `run.sh ctl <action>` to break and repair the lab.
ctl() {
  local sock=${WORK:?}/hub/run/ovpn.sock
  case $1 in
    firewall-on)
      render "${VPNLAB_NFT_TEMPLATE:-$LAB/hub.nft.tmpl}" "$WORK/hub/hub.nft" \
        OVPN_IF=tun-routers WG_IF=wg-routers BACKEND_IF=wg0 BACKEND_IP=$BACKEND_WG
      in_ns hub nft -f "$WORK/hub/hub.nft" ;;
    # Control for the isolation checks: routing and SNAT stay, the drops go.
    firewall-open)
      in_ns hub nft flush chain inet zyad_vpn forward
      in_ns hub nft flush chain inet zyad_vpn input ;;
    firewall-list) in_ns hub nft list table inet zyad_vpn ;;

    openvpn-start)
      spawn openvpn hub "$LAB/run.sh" packaged "$CACHE/root/usr/sbin/openvpn" --config "$WORK/hub/hub.ovpn"
      wait_for 10 test -S "$sock" ;;
    openvpn-stop) stop openvpn; rm -f "${sock:?}" ;;

    wireguard-start)
      in_ns hub ip link add wg-routers type wireguard
      in_ns hub wg set wg-routers listen-port 51820 private-key "$WORK/hub/wg-routers.key"
      in_ns hub ip addr add 198.18.64.1/18 dev wg-routers
      in_ns hub ip link set wg-routers up ;;
    wireguard-stop) in_ns hub ip link del wg-routers ;;

    agent-start)
      spawn agent hub env -i PATH="$PATH" VPN_API_URL=http://127.0.0.1:$API_PORT/api/v1 \
        VPN_HUB_TOKEN_FILE="$WORK/hub/token" VPN_STATE_DIR="$WORK/hub/state" \
        VPN_OPENVPN_SOCKET="$sock" "$WORK/bin/vpnagent" run
      wait_for 10 test -d "$WORK/hub/state/ccd" ;;
    agent-stop) stop agent ;;

    # vm-start <n> <version> [qemu option...]: router n, behind the NAT of QEMU
    # user networking, in its own namespace. The image is never written to.
    vm-start)
      local n=$2 version=$3 ip=10.99.0.1$2 q=$CACHE/root/usr/share; shift 3
      rm -f "${WORK:?}/r$n.sock"
      spawn "r$n" "r$n" env TMPDIR="$WORK/tmp" "$LAB/run.sh" packaged \
        "$CACHE/root/usr/bin/qemu-system-x86_64" -L "$q/qemu" -L "$q/seabios" -L "$CACHE/root/usr/lib/ipxe/qemu" \
        -accel tcg -m 256 -display none -snapshot \
        -drive "file=$CACHE/img/chr-$version.img,format=raw,if=ide" \
        -netdev "user,id=wan,hostfwd=tcp:$ip:22-:22,hostfwd=tcp:$ip:8728-:8728" \
        -device e1000,netdev=wan,romfile= \
        -monitor "unix:$WORK/r$n.mon,server,nowait" \
        -chardev "socket,id=console,path=$WORK/r$n.sock,server=on,wait=off,logfile=$WORK/log/r$n.console.log" \
        -serial chardev:console "$@"
      wait_for 10 test -S "$WORK/r$n.sock" ;;
    vm-stop) stop "r$2" ;;
    # vm-screen <n>: save the VGA screen of a router that does not come back.
    # vm-reset <n>: press its reset button; the disk keeps its changes.
    vm-screen) monitor "$2" "screendump $WORK/log/r$2.screen.ppm" ;;
    vm-reset) monitor "$2" system_reset ;;
    link-down) in_ns hub ip link set "v-r$2" down ;;
    *) die "unknown action $1" ;;
  esac
}

# ------------------------------------------------------- inside the namespaces
add_ns() { # name wan-address
  ip netns add "$1"
  in_ns "$1" ip link set lo up
  in_ns hub ip link add "v-$1" type veth peer name eth0 netns "/run/netns/$1"
  in_ns hub ip link set "v-$1" master br0 up
  in_ns "$1" ip addr add "$2/24" dev eth0
  in_ns "$1" ip link set eth0 up
}

make_pki() {
  local d=$WORK/hub/pki; mkdir -p "$d"
  openssl req -x509 -newkey rsa:2048 -nodes -days 3650 -subj "/CN=vpnlab CA" \
    -addext "keyUsage=critical,keyCertSign,cRLSign" -keyout "$d/ca.key" -out "$d/ca.crt" 2>/dev/null
  openssl req -newkey rsa:2048 -nodes -subj "/CN=vpn.lab.test" -keyout "$d/server.key" -out "$d/server.csr" 2>/dev/null
  printf '%s\n' basicConstraints=CA:FALSE keyUsage=digitalSignature,keyEncipherment \
    extendedKeyUsage=serverAuth subjectAltName=DNS:vpn.lab.test >"$d/ext"
  openssl x509 -req -in "$d/server.csr" -CA "$d/ca.crt" -CAkey "$d/ca.key" -CAcreateserial -days 730 \
    -extfile "$d/ext" -out "$d/server.crt" 2>/dev/null
}

setup() {
  umask 077
  mkdir -p "$WORK"/{hub/run,hub/tmp,log,pid,tmp}
  install -d -m 2750 "$WORK/hub/state"
  mount -t tmpfs tmpfs /run
  mkdir -p /run/netns

  ip netns add hub
  in_ns hub ip link set lo up
  in_ns hub ip link add br0 type bridge
  in_ns hub ip addr add $HUB_WAN/24 dev br0
  in_ns hub ip link set br0 up
  add_ns backend $BACKEND_WAN
  add_ns r1 10.99.0.11
  add_ns r2 10.99.0.12
  add_ns r3 10.99.0.13
  in_ns hub sh -c 'echo 1 >/proc/sys/net/ipv4/ip_forward'

  # wg0 joins hub and backend, as on the real hub.
  wg genkey >"$WORK/hub/wg0.key"
  wg genkey >"$WORK/backend.key"
  wg genkey >"$WORK/hub/wg-routers.key"
  wg pubkey <"$WORK/hub/wg-routers.key" >"$WORK/hub/wg-routers.pub"
  openssl rand -hex 32 >"$WORK/hub/token"
  in_ns hub ip link add wg0 type wireguard
  in_ns hub wg set wg0 listen-port 51821 private-key "$WORK/hub/wg0.key" \
    peer "$(wg pubkey <"$WORK/backend.key")" allowed-ips $BACKEND_WG/32
  in_ns hub ip addr add $HUB_WG/24 dev wg0
  in_ns hub ip link set wg0 up
  in_ns backend ip link add wg0 type wireguard
  in_ns backend wg set wg0 listen-port 51821 private-key "$WORK/backend.key" \
    peer "$(wg pubkey <"$WORK/hub/wg0.key")" allowed-ips $HUB_WG/32,198.18.0.0/17 endpoint $HUB_WAN:51821
  in_ns backend ip addr add $BACKEND_WG/24 dev wg0
  in_ns backend ip link set wg0 up
  in_ns backend ip route add 198.18.0.0/17 dev wg0

  make_pki
  # A rootless user namespace without newuidmap has one uid and cannot change
  # groups, so OpenVPN keeps running as the lab's root: `user` and `group` go.
  render "$LAB/hub.ovpn.tmpl" "$WORK/hub/hub.ovpn" PORT=1194 TUN_IF=tun-routers PKI_DIR="$WORK/hub/pki" \
    RUN_DIR="$WORK/hub/run" TMP_DIR="$WORK/hub/tmp" STATE_DIR="$WORK/hub/state" AGENT="$WORK/bin/vpnagent" \
    USER=nobody GROUP=nogroup
  sed -i -E '/^(user|group) /d' "$WORK/hub/hub.ovpn"

  # hub-ssh stands in for sshd. The agent refuses plain HTTP except to
  # 127.0.0.1, so the API is bridged there.
  spawn hub-ssh hub python3 -m http.server --bind 0.0.0.0 --directory "$WORK/tmp" 22
  spawn api-hub hub python3 "$LAB/bridge.py" listen-tcp 127.0.0.1:$API_PORT "$WORK/api.sock"
  spawn api-backend backend python3 "$LAB/bridge.py" listen-unix "$WORK/api.sock" $BACKEND_WG:$API_PORT

  ctl wireguard-start
  ctl agent-start
  ctl openvpn-start
  ctl firewall-on
}

# app: API and worker with their own Redis inside the lab. PostgreSQL comes in,
# and the API goes out, through unix sockets. The programs start with an empty
# environment and read this .env only; mail, WhatsApp and payment stay unset.
app() {
  local run=$WORK/app k clean
  mkdir -p "$run/storage" "$CACHE/app"
  # Kept between runs: the database holds values encrypted with them.
  for k in APP_SECRET ENCRYPTION_KEY JWT_SECRET JWT_REFRESH_SECRET; do
    [[ -f $CACHE/app/$k ]] || openssl rand -hex 16 >"$CACHE/app/$k"
    echo "$k=$(cat "$CACHE/app/$k")"
  done >"$run/.env"
  cat >>"$run/.env" <<ENV
NODE_ENV=development
APP_PORT=$API_PORT
APP_URL=http://127.0.0.1:$APP_PORT
APP_FRONTEND_URL=${VPNLAB_FRONTEND_URL:-http://localhost:5173}
DB_HOST=127.0.0.1
DB_PORT=5432
DB_NAME=$TEST_DB_NAME
DB_USERNAME=$TEST_DB_USERNAME
DB_PASSWORD='$TEST_DB_PASSWORD'
DB_SCHEMA=${TEST_DB_SCHEMA:-public}
DB_SSL=${TEST_DB_SSL:-disable}
REDIS_HOST=127.0.0.1
REDIS_PORT=6379
STORAGE_DRIVER=local
STORAGE_LOCAL_PATH=$run/storage
MAIL_HOST=
WHATSAPP_PROVIDER=noop
WHATSAPP_API_URL=
DISCORD_PROVIDER=noop
DOKU_BASE_URL=http://127.0.0.1:9
DOKU_CLIENT_ID=
DOKU_SECRET_KEY=
DOKU_API_KEY=
MIKROTIK_ISOLATION_MODE=on
MIKROTIK_SETUP_PLATFORM_HOST=app.lab.test
MIKROTIK_SETUP_PAY_HOST=pay.lab.test
MIKROTIK_VPN_ENABLED=true
MIKROTIK_VPN_ENDPOINT=vpn.lab.test
MIKROTIK_VPN_OPENVPN_CA_FILE=$WORK/hub/pki/ca.crt
MIKROTIK_VPN_WIREGUARD_PUBLIC_KEY=$(cat "$WORK/hub/wg-routers.pub")
MIKROTIK_VPN_HUB_TOKEN=$(cat "$WORK/hub/token")
SEED_ADMIN_NAME='${SEED_ADMIN_NAME:-}'
SEED_ADMIN_USERNAME='${SEED_ADMIN_USERNAME:-}'
SEED_ADMIN_EMAIL='${SEED_ADMIN_EMAIL:-}'
SEED_ADMIN_PASSWORD='${SEED_ADMIN_PASSWORD:-}'
ENV
  clean=(env -i -C "$run" PATH="$PATH" HOME="$run")
  spawn pg-inside backend python3 "$LAB/bridge.py" listen-tcp 127.0.0.1:5432 "$WORK/pg.sock"
  spawn redis backend redis-server --bind 127.0.0.1 --port 6379 --save '' --dir "$run"
  wait_for 10 in_ns backend python3 -c 'import socket; [socket.create_connection(("127.0.0.1", p)) for p in (5432, 6379)]'
  in_ns backend "${clean[@]}" "$WORK/bin/migrate" -direction up -dir "$REPO/migrations" -steps 0
  if [[ -n ${SEED_ADMIN_PASSWORD:-} ]]; then in_ns backend "${clean[@]}" "$WORK/bin/seed" -name super-admin; fi
  spawn api backend "${clean[@]}" "$WORK/bin/api"
  wait_for 20 in_ns backend python3 -c "import socket; socket.create_connection(('$BACKEND_WG', $API_PORT))" ||
    die "the API did not start: $(tail -n 5 "$WORK/log/api.log")"
  spawn worker backend "${clean[@]}" "$WORK/bin/worker"
  ctl vm-start 1 "$VPNLAB_V6"
  ctl vm-start 2 "$VPNLAB_V7"
  cat <<TEXT
API       http://127.0.0.1:$APP_PORT/api/v1 (database $TEST_DB_NAME, isolir mode on)
router 1  RouterOS $VPNLAB_V6   python3 $LAB/ros.py $WORK/r1.sock run|paste
router 2  RouterOS $VPNLAB_V7   python3 $LAB/ros.py $WORK/r2.sock run|paste
          first: ros.py ... run "/ip dns static add name=vpn.lab.test address=$HUB_WAN"
logs      $WORK/log
Ctrl-C stops everything.
TEXT
  sleep infinity
}

inside() {
  local variant=$1 n=0 v; shift
  setup
  case $variant in
    up)
      for v in "$@"; do n=$((n + 1)); ctl vm-start $n "$v"; echo "router $n: RouterOS $v, console $WORK/r$n.sock"; done
      echo "lab is up, WORK=$WORK. Ctrl-C stops it."
      sleep infinity ;;
    app) app ;;
    *)
      in_ns backend env VPNLAB_CTL="$LAB/run.sh" VPNLAB_VARIANT="$variant" VPNLAB_ROS="$LAB/ros.py" \
        VPNLAB_BACKEND_IP=$BACKEND_WG VPNLAB_HUB_WAN_IP=$HUB_WAN \
        "$WORK/bin/lab.test" -test.run '^TestVPNLab$' -test.v -test.timeout 40m "$@" ;;
  esac
}

# ----------------------------------------------------------------------- entry
case ${1:-} in
  packaged) shift; packaged "$@" ;;
  ctl) shift; [[ -n ${WORK:-} ]] || die "ctl works only inside the lab"; ctl "$@"; exit ;;
  inside) shift; inside "$@"; exit ;;
esac

variant=${1:-}
export VPNLAB_V6=${VPNLAB_V6:-6.49.10} VPNLAB_V7=${VPNLAB_V7:-7.8}
case $variant in
  v6 | v7 | v7-openvpn | app) images=("$VPNLAB_V6" "$VPNLAB_V7") ;;
  up) images=("${@:2}") ;;
  *) sed -n '2,/^set/{/^#/p}' "$0"; exit 2 ;;
esac
shift
export APP_PORT=${VPNLAB_APP_PORT:-3100}
if [[ $variant == app ]]; then
  # The worker acts on what it finds, so only the disposable test database will do.
  [[ ${TEST_DB_NAME:-} == zyad_test ]] || die "app needs TEST_DB_NAME=zyad_test and refuses any other database"
  [[ -n ${TEST_DB_USERNAME:-} && -n ${TEST_DB_PASSWORD:-} ]] || die "app needs TEST_DB_USERNAME and TEST_DB_PASSWORD"
  command -v redis-server >/dev/null || die "app needs redis-server"
fi
[[ -f $CACHE/root/.complete ]] || die "run fetch.sh first"
for v in "${images[@]}"; do [[ -f $CACHE/img/chr-$v.img ]] || die "image $v is missing, run: fetch.sh $v"; done

WORK=$(mktemp -d /tmp/vpnlab.XXXXXX)
export WORK
finish() {
  trap '' INT TERM # a second signal must not interrupt the cleanup
  # unshare --kill-child takes the whole lab with it.
  if [[ -n ${child:-} ]]; then kill -9 "$child" 2>/dev/null || true; wait "$child" 2>/dev/null || true; fi
  [[ -z $(jobs -p) ]] || kill $(jobs -p) 2>/dev/null || true
  # The working directory holds keys; only the logs are kept.
  mkdir -p "$CACHE/log/${variant:?}"
  cp "$WORK"/log/* "$CACHE/log/${variant:?}/" 2>/dev/null || true
  rm -rf "${WORK:?}"
}
trap finish EXIT
trap 'exit 130' INT TERM
mkdir -p "$WORK/bin"
cd "$REPO"
go build -o "$WORK/bin/vpnagent" ./cmd/vpnagent
if [[ $variant == v* ]]; then
  go test -c -tags mikrotikvpnlab -o "$WORK/bin/lab.test" ./internal/modules/mikrotik/service
fi
if [[ $variant == app ]]; then
  for c in api worker migrate seed; do go build -o "$WORK/bin/$c" "./cmd/$c"; done
  export TEST_DB_NAME TEST_DB_USERNAME TEST_DB_PASSWORD
  # The host side of the two bridges.
  python3 "$LAB/bridge.py" listen-unix "$WORK/pg.sock" "${TEST_DB_HOST:-127.0.0.1}:${TEST_DB_PORT:-5432}" &
  python3 "$LAB/bridge.py" listen-tcp "127.0.0.1:$APP_PORT" "$WORK/api.sock" &
fi

# Every process of the lab ends with its pid namespace.
unshare -Urnm --pid --fork --kill-child --mount-proc "$LAB/run.sh" inside "$variant" "$@" &
child=$!
wait "$child"
