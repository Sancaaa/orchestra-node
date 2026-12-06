#!/usr/bin/env bash
# Builds the dashboard for the machines it can run on. The web files are inside
# the program, so each result is one file to copy.
set -e
cd "$(dirname "$0")/.."

mkdir -p bin
rm -f bin/*

build() {
  echo ">>> $1/$2"
  CGO_ENABLED=0 GOOS="$1" GOARCH="$2" go build -ldflags="-s -w" -o "bin/orchestra-node-$1-$2" ./cmd/orchestra-node
}

build linux amd64   # Proxmox, Debian, Ubuntu on x86-64
build linux arm64   # Raspberry Pi and other ARM servers
build darwin amd64  # Mac with an Intel chip (for trying the UI only: k3s does not run there)
build darwin arm64  # Mac with Apple silicon (same)

echo
ls -lh bin/
