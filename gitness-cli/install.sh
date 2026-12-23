#!/bin/sh
# Installs the gitness binary which is next to this script.
set -e

die() { echo "$1" >&2; exit 1; }

root=/usr/local/gitness-cli
bin=/usr/local/bin
update=no
while [ $# -gt 0 ]; do
  case "$1" in
    -i|--install-dir) [ -n "$2" ] || die "$1 needs a directory"; root="$2"; shift ;;
    -b|--bin-dir) [ -n "$2" ] || die "$1 needs a directory"; bin="$2"; shift ;;
    -u|--update) update=yes ;;
    *) die "Unexpected argument: $1. Usage: install.sh [--install-dir DIR] [--bin-dir DIR] [--update]" ;;
  esac
  shift
done

exe="$(cd "$(dirname "$0")" && pwd)/gitness"
[ -x "$exe" ] || die "$exe isn't there"
version="$("$exe" --version | tail -n 1 | awk '{print $NF}')"
[ "$update" = yes ] || [ ! -e "$root" ] || die "Already installed in $root: use --update"

mkdir -p "$root/$version" "$bin"
cp "$exe" "$root/$version/gitness.new"
mv -f "$root/$version/gitness.new" "$root/$version/gitness"
ln -sfn "$root/$version/gitness" "$root/gitness"
ln -sfn "$root/gitness" "$bin/gitness"
echo "You can now run: $bin/gitness --version"
