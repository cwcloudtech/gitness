#!/bin/sh
# Builds the programs of the terminal of the Web IDE: web.sh <directory> [version]
set -e
to="$(mkdir -p "$1" && cd "$1" && pwd)"
cd "$(dirname "$0")"
mod="$(./web-mod.sh)"
trap 'rm -rf "$(dirname "$mod")"' EXIT
export GOOS=js GOARCH=wasm
go build -modfile="$mod" -trimpath -ldflags "-s -w -X main.Version=${2:-dev}" -o "$to/gitness.wasm" .
go build -trimpath -ldflags "-s -w" -o "$to/awk.wasm" ./awk
gzip -9 -n -f "$to/gitness.wasm" "$to/awk.wasm"
cp "$(go env GOROOT)/lib/wasm/wasm_exec.js" "$to/"
chmod 644 "$to"/*
