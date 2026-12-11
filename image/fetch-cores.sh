#!/usr/bin/env bash
# Fetch the pinned third-party cores bundled into the MoyeOS image
# (Mihomo + AdGuard Home) from their upstream GitHub releases.
#
# Both the downloaded archive and the extracted binary are verified
# against pinned SHA256 values below. A mismatch is a hard failure:
# nothing is installed. The pins match the binaries that shipped in
# MoyeOS 1.0.x (verified 2026-12-10 against ~/workspace/moyeos/cores
# and a fresh upstream download of each asset).
#
# Usage:
#   image/fetch-cores.sh [--force] [DEST_DIR]
#   image/fetch-cores.sh --verify [DEST_DIR]
#
# DEST_DIR defaults to $MOYEOS_CORES_DIR or <repo>/../cores, which is
# where build-disk-image.sh looks. --verify only checks that both
# pinned binaries are present and intact (no network); the disk image
# builder runs it before building so a missing/wrong core fails the
# build instead of silently shipping an image without it.
set -euo pipefail

BASE="$(cd "$(dirname "$0")/.." && pwd)"
DEST="${MOYEOS_CORES_DIR:-$BASE/../cores}"
MODE="fetch"
FORCE=0
for arg in "$@"; do
  case "$arg" in
    --verify) MODE="verify" ;;
    --force) FORCE=1 ;;
    -h|--help)
      echo "usage: $0 [--verify] [--force] [DEST_DIR]" >&2
      exit 0
      ;;
    --*) echo "[fetch-cores] ERROR: unknown option: $arg" >&2; exit 1 ;;
    *) DEST="$arg" ;;
  esac
done

# --- Pinned cores: bump version + BOTH hashes together, then re-test. ---
MIHOMO_VERSION="v1.19.34"
MIHOMO_ASSET="mihomo-linux-amd64-compatible-$MIHOMO_VERSION.gz"
MIHOMO_URL="https://github.com/MetaCubeX/mihomo/releases/download/$MIHOMO_VERSION/$MIHOMO_ASSET"
MIHOMO_ARCHIVE_SHA256="2763f5b414527f7baf6dc57e3f82f3ab561eedf34bfd7c2f2cde1f7e592efe06"
MIHOMO_BINARY_SHA256="5b6644c487e5dffae86b0e0e9bb5cec445579a3a9d03977c09576fee2aeefc01"

ADGUARD_VERSION="v1.0.2"
ADGUARD_ASSET="AdGuardHome_linux_amd64.tar.gz"
ADGUARD_URL="https://github.com/AdguardTeam/AdGuardHome/releases/download/$ADGUARD_VERSION/$ADGUARD_ASSET"
ADGUARD_ARCHIVE_SHA256="65272303eebdbf85f12a752e3c6e779c2761aa77f98ee03f9ff20134314fec2c"
ADGUARD_BINARY_SHA256="0efd9ef6ab5e87568ce9d52553cb827d83361a287e82b43376efdd84a81f1ab2"

log() { echo "[fetch-cores] $*"; }
die() { echo "[fetch-cores] ERROR: $*" >&2; exit 1; }

for t in sha256sum awk; do
  command -v "$t" >/dev/null || die "missing host tool: $t"
done

sha256_of() { sha256sum "$1" | awk '{print $1}'; }

# verify_one <path> <expected-sha256> <label>: 0 iff present + intact.
verify_one() {
  [ -f "$1" ] || return 1
  [ "$(sha256_of "$1")" = "$2" ]
}

if [ "$MODE" = "verify" ]; then
  ok=1
  if verify_one "$DEST/mihomo" "$MIHOMO_BINARY_SHA256"; then
    log "ok: mihomo $MIHOMO_VERSION ($DEST/mihomo)"
  else
    echo "[fetch-cores] ERROR: mihomo $MIHOMO_VERSION missing or SHA256 mismatch: $DEST/mihomo" >&2
    ok=0
  fi
  if verify_one "$DEST/AdGuardHome" "$ADGUARD_BINARY_SHA256"; then
    log "ok: AdGuardHome $ADGUARD_VERSION ($DEST/AdGuardHome)"
  else
    echo "[fetch-cores] ERROR: AdGuardHome $ADGUARD_VERSION missing or SHA256 mismatch: $DEST/AdGuardHome" >&2
    ok=0
  fi
  [ "$ok" = 1 ] || die "cores verification failed; run image/fetch-cores.sh to fetch the pinned cores"
  exit 0
fi

for t in curl tar gzip install mktemp; do
  command -v "$t" >/dev/null || die "missing host tool: $t"
done
mkdir -p "$DEST"
TMP="$(mktemp -d)"
trap 'rm -rf "$TMP"' EXIT

# fetch_one <label> <url> <archive-sha256> <binary-sha256> <dest-name> <extract-cmd...>
# The extract command runs in $TMP with the archive at $TMP/archive and
# must leave the binary at $TMP/binary.
fetch_one() {
  local label="$1" url="$2" archive_sha="$3" binary_sha="$4" dest_name="$5"
  shift 5
  if [ "$FORCE" != 1 ] && verify_one "$DEST/$dest_name" "$binary_sha"; then
    log "already present and verified, skipping: $label ($DEST/$dest_name)"
    return 0
  fi
  log "downloading $label: $url"
  curl -fL --retry 3 --connect-timeout 30 -o "$TMP/archive" "$url" \
    || die "download failed: $url"
  local actual_archive
  actual_archive="$(sha256_of "$TMP/archive")"
  [ "$actual_archive" = "$archive_sha" ] \
    || die "$label archive SHA256 mismatch: got $actual_archive, pinned $archive_sha (not installing)"
  rm -f "$TMP/binary"
  "$@" || die "$label archive extraction failed"
  [ -f "$TMP/binary" ] || die "$label extraction produced no binary"
  local actual_binary
  actual_binary="$(sha256_of "$TMP/binary")"
  [ "$actual_binary" = "$binary_sha" ] \
    || die "$label binary SHA256 mismatch: got $actual_binary, pinned $binary_sha (not installing)"
  install -m 0755 "$TMP/binary" "$DEST/$dest_name.tmp"
  mv "$DEST/$dest_name.tmp" "$DEST/$dest_name"
  log "installed $label -> $DEST/$dest_name (SHA256 verified)"
}

extract_mihomo() { gzip -dc "$TMP/archive" > "$TMP/binary"; }
extract_adguard() {
  mkdir -p "$TMP/agh"
  tar -xzf "$TMP/archive" -C "$TMP/agh" \
    && cp "$TMP/agh/AdGuardHome/AdGuardHome" "$TMP/binary"
}

fetch_one "mihomo $MIHOMO_VERSION" "$MIHOMO_URL" \
  "$MIHOMO_ARCHIVE_SHA256" "$MIHOMO_BINARY_SHA256" "mihomo" extract_mihomo
fetch_one "AdGuardHome $ADGUARD_VERSION" "$ADGUARD_URL" \
  "$ADGUARD_ARCHIVE_SHA256" "$ADGUARD_BINARY_SHA256" "AdGuardHome" extract_adguard

log "done: pinned cores in $DEST"
