#!/bin/sh
# Sets up (and updates) orchestra-node on a Linux VPS from a git clone.
#
#   sudo sh start.sh                  build, install and (re)start the service
#   sudo sh start.sh admin [NAME]     create a login user (asks for a password)
#   sudo sh start.sh caddy DOMAIN     HTTPS in front of it (installs Caddy on Debian/Ubuntu)
#   sh start.sh status                is it running?
#   sh start.sh logs                  follow the server's log
#
# To update later:  git pull && sudo sh start.sh
#
# What it puts where (the data folder is the only thing to keep):
#   /usr/local/bin/orchestra-node          the server program (with the web UI inside)
#   /var/lib/orchestra-node/               orchestra-node.db (users, sessions, history) and known_hosts
#   /etc/systemd/system/orchestra-node.service
#
# Safe to run again: it rebuilds, replaces the program atomically and restarts.
# Upgrades from cplane-manager migrate /var/lib/cplane-manager/k3s-manager.db
# automatically and never touch k3s.

BIN=/usr/local/bin/orchestra-node
DATA_DIR=/var/lib/orchestra-node
ADDR=127.0.0.1:8085
# Only needed to start building: Go downloads the exact version go.mod asks for.
GO_BOOTSTRAP=1.23.4

say() { printf '%s\n' "$*"; }
die() { printf 'start: %s\n' "$*" >&2; exit 1; }

need_root() {
    [ "$(id -u)" = "0" ] || die "run this as root: sudo sh start.sh $*"
}

[ -n "${HOME:-}" ] || HOME=/root
export HOME

cd "$(dirname "$0")" || die "cannot enter the project folder"
ROOT=$(pwd)
[ -f go.mod ] && [ -d cmd/orchestra-node ] || die "$ROOT is not the orchestra-node project (no go.mod or cmd/orchestra-node)"

# ---------------------------------------------------------------- go

have_go() {
    command -v go >/dev/null 2>&1 || return 1
    version=$(go env GOVERSION 2>/dev/null) || return 1
    minor=${version#go1.}
    minor=${minor%%.*}
    case "$minor" in ''|*[!0-9]*) return 1 ;; esac
    [ "$minor" -ge 21 ]
}

install_go() {
    case "$(uname -m)" in
        x86_64|amd64) goarch=amd64 ;;
        aarch64|arm64) goarch=arm64 ;;
        *) die "unsupported processor $(uname -m): install Go from go.dev/dl yourself, then run this again" ;;
    esac
    command -v curl >/dev/null 2>&1 || die "curl is needed to download Go: apt-get install -y curl"
    say "Installing Go $GO_BOOTSTRAP into /usr/local/go (it then fetches the exact version this project needs)..."
    tmp=$(mktemp -d) || die "cannot make a temporary folder"
    curl -fsSL "https://go.dev/dl/go$GO_BOOTSTRAP.linux-$goarch.tar.gz" -o "$tmp/go.tgz" || { rm -rf "$tmp"; die "could not download Go"; }
    rm -rf /usr/local/go
    tar -C /usr/local -xzf "$tmp/go.tgz" || { rm -rf "$tmp"; die "could not unpack Go"; }
    rm -rf "$tmp"
}

ensure_go() {
    if ! have_go; then
        [ -x /usr/local/go/bin/go ] || install_go
        PATH="/usr/local/go/bin:$PATH"
        export PATH
        have_go || { install_go; have_go || die "Go is still not usable"; }
    fi
    say "Using $(go version)"
}

# ----------------------------------------------------------- install

install_all() {
    need_root
    command -v systemctl >/dev/null 2>&1 && [ -d /run/systemd/system ] || die "systemd was not found: this script installs a systemd service"
    ensure_go

    CGO_ENABLED=0
    export CGO_ENABLED

    tmp=$(mktemp -d) || die "cannot make a temporary folder"
    say "Building orchestra-node..."
    if ! go build -trimpath -ldflags "-s -w" -o "$tmp/orchestra-node" ./cmd/orchestra-node; then
        rm -rf "$tmp"
        die "the build failed"
    fi

    if ! "$tmp/orchestra-node" -service install -addr "$ADDR" -data "$DATA_DIR"; then
        rm -rf "$tmp"
        journalctl -u orchestra-node -n 20 --no-pager
        die "service install failed (the log is above)"
    fi
    rm -rf "$tmp"

    say ""
    say "Next (the first time):"
    say "  1. sudo sh start.sh admin               create the first login user"
    say "  2. sudo sh start.sh caddy YOUR.DOMAIN   HTTPS, so you can reach it from outside"
    say "  3. log in at https://YOUR.DOMAIN and install k3s from the Cluster page"
}

# ------------------------------------------------------------- admin

make_admin() {
    need_root admin
    [ -x "$BIN" ] || die "the server is not installed yet: run  sudo sh start.sh  first"
    name=${1:-admin}
    case "$name" in *[!A-Za-z0-9._-]*|'') die "use letters, digits, dot, dash or underscore in the user name" ;; esac
    say "Creating admin user \"$name\"..."
    "$BIN" user create --admin -data "$DATA_DIR" "$name"
}

# ------------------------------------------------------------- caddy

install_caddy() {
    command -v caddy >/dev/null 2>&1 && return 0
    command -v apt-get >/dev/null 2>&1 || die "Caddy is not installed, and this is not Debian or Ubuntu: install it from caddyserver.com/docs/install, then run this again"
    say "Installing Caddy from its official package repository..."
    apt-get update -y >/dev/null
    apt-get install -y debian-keyring debian-archive-keyring apt-transport-https curl gpg >/dev/null || die "could not install Caddy's prerequisites"
    curl -1sLf 'https://dl.cloudsmith.io/public/caddy/stable/gpg.key' | gpg --dearmor --yes -o /usr/share/keyrings/caddy-stable-archive-keyring.gpg || die "could not fetch Caddy's signing key"
    curl -1sLf 'https://dl.cloudsmith.io/public/caddy/stable/debian.deb.txt' -o /etc/apt/sources.list.d/caddy-stable.list || die "could not add Caddy's repository"
    chmod o+r /usr/share/keyrings/caddy-stable-archive-keyring.gpg /etc/apt/sources.list.d/caddy-stable.list
    apt-get update -y >/dev/null
    apt-get install -y caddy >/dev/null || die "could not install Caddy"
}

caddy_block() {
    cat <<EOF
$1 {
	reverse_proxy $ADDR

	header Strict-Transport-Security "max-age=31536000"
}
EOF
}

setup_caddy() {
    need_root caddy
    domain=${1:-}
    [ -n "$domain" ] || die "give your domain name: sudo sh start.sh caddy k3s.example.com"
    case "$domain" in
        *[!A-Za-z0-9.-]*|.*|-*|*..*|*.) die "\"$domain\" is not a plain domain name" ;;
        *.*) ;;
        *) die "\"$domain\" is not a domain name with a dot in it" ;;
    esac

    install_caddy
    mkdir -p /etc/caddy

    if [ ! -f /etc/caddy/Caddyfile ] || grep -q '^:80 {' /etc/caddy/Caddyfile; then
        [ -f /etc/caddy/Caddyfile ] && cp /etc/caddy/Caddyfile "/etc/caddy/Caddyfile.bak.$(date +%Y%m%d%H%M%S)"
        caddy_block "$domain" > /etc/caddy/Caddyfile
    elif grep -q "reverse_proxy $ADDR" /etc/caddy/Caddyfile; then
        say "/etc/caddy/Caddyfile already has a block for $ADDR; keeping it as is."
    else
        cp /etc/caddy/Caddyfile "/etc/caddy/Caddyfile.bak.$(date +%Y%m%d%H%M%S)"
        say "Keeping existing sites in /etc/caddy/Caddyfile (backup saved) and adding $domain..."
        printf '\n' >> /etc/caddy/Caddyfile
        caddy_block "$domain" >> /etc/caddy/Caddyfile
    fi

    caddy validate --config /etc/caddy/Caddyfile >/dev/null || die "/etc/caddy/Caddyfile is not valid (check it before reloading Caddy)"
    systemctl enable caddy >/dev/null 2>&1
    systemctl reload caddy 2>/dev/null || systemctl restart caddy || { journalctl -u caddy -n 20 --no-pager; die "Caddy did not start (the log is above)"; }
    say ""
    say "Caddy is serving https://$domain and getting its certificate."
    say "That needs the domain's DNS record to point at this machine, and ports 80 and 443 open."
    say "If you use ufw:  ufw allow 80,443/tcp"
}

# ------------------------------------------------------------- the rest

case "${1:-install}" in
    install|update) install_all ;;
    admin)          shift; make_admin "$@" ;;
    caddy)          shift; setup_caddy "$@" ;;
    status)
        systemctl status orchestra-node --no-pager || true
        say ""
        if command -v curl >/dev/null 2>&1; then
            curl -fsS -o /dev/null -w "http://$ADDR answers with HTTP %{http_code}\n" "http://$ADDR/" || say "nothing answers on $ADDR"
        fi
        ;;
    logs)           exec journalctl -u orchestra-node -f ;;
    -h|--help|help) sed -n '2,18p' "$0" ;;
    *)              die "unknown command \"$1\" (try: install, admin, caddy, status, logs)" ;;
esac
