#!/usr/bin/env bash
# One-time upgrade for older consoles. Never run the installer on top of a
# working service. The verified release handles restart and rollback.
set -euo pipefail
umask 077
[[ $EUID == 0 && $(uname -s) == Linux ]] || { echo "Run with sudo on the Linux server." >&2; exit 1; }
for cmd in systemd-run systemctl curl sha256sum awk mktemp; do
    command -v "$cmd" >/dev/null || { echo "Missing $cmd" >&2; exit 1; }
done
case "$(uname -m)" in
    x86_64|amd64) arch=amd64 ;;
    aarch64|arm64) arch=arm64 ;;
    *) echo "Unsupported CPU" >&2; exit 1 ;;
esac
dir=/opt/JozmozDNS
[[ -x "$dir/JozmozDNS" ]] || { echo "Expected the standard installation in $dir" >&2; exit 1; }
systemctl is-active --quiet JozmozDNS.service || { echo "Start JozmozDNS.service first." >&2; exit 1; }
stage=$(mktemp -d "$dir/.bootstrap-XXXXXXXX")
trap 'rm -f -- "$stage/checksums.txt" "$stage/release"; rmdir -- "$stage"' EXIT
tag=v2.8.2
url="https://github.com/jozmoz/HyperDNS/releases/download/$tag"
asset="JozmozDNS-linux-$arch"
echo "Downloading $tag ($arch)..."
curl --proto '=https' --proto-redir '=https' -fsSL --retry 2 --connect-timeout 10 --max-time 45 -o "$stage/checksums.txt" "$url/checksums.txt"
digest=$(awk -v asset="$asset" '$2 == asset {print $1}' "$stage/checksums.txt")
[[ "$digest" =~ ^[0-9a-f]{64}$ ]] || { echo "Missing SHA-256 for $asset" >&2; exit 1; }
curl --proto '=https' --proto-redir '=https' -fsSL --retry 2 --connect-timeout 10 --max-time 180 --max-filesize 134217728 -o "$stage/release" "$url/$asset"
printf '%s  %s\n' "$digest" "$stage/release" | sha256sum -c -
chmod 755 "$stage/release"
[[ "$("$stage/release" -version)" == "JozmozDNS $tag "* ]] || { echo "Unexpected version" >&2; exit 1; }
systemd-run --quiet --wait --pipe --collect --unit=jozmozdns-update.service --property=Type=exec "$stage/release" bootstrap-update
