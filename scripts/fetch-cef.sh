#!/bin/sh
# Fetches and verifies the pinned CEF 156 minimal binary distribution from Spotify CDN.
# Prints the extracted SDK directory path on stdout.
set -eu

CEF_VERSION="156.0.35+gee5e2fa+chromium-156.0.8078.149"
CDN_BASE="https://cef-builds.spotifycdn.com"

detect_platform() {
  if [ "${1:-}" != "" ]; then
    printf '%s' "$1"
    return
  fi
  os="$(uname -s)"
  arch="$(uname -m)"
  case "${os}:${arch}" in
    Darwin:arm64)  printf 'macosarm64' ;;
    Linux:x86_64)  printf 'linux64' ;;
    Linux:aarch64|Linux:arm64) printf 'linuxarm64' ;;
    MINGW*:x86_64|MSYS*:x86_64|CYGWIN*:x86_64) printf 'windows64' ;;
    MINGW*:arm64|MINGW*:aarch64|MSYS*:arm64|MSYS*:aarch64) printf 'windowsarm64' ;;
    *)
      echo "fetch-cef: unsupported host platform ${os}/${arch}" >&2
      exit 1
      ;;
  esac
}

PLATFORM="$(detect_platform "${1:-}")"

case "$PLATFORM" in
  macosarm64)
    SHA1="14032aaff696366d738ad54868cb7e52f4c610cb"
    MARKER="Release/Chromium Embedded Framework.framework/Chromium Embedded Framework"
    ;;
  windows64)
    SHA1="637c2ca5b4d0ba851a19dd906517ad4373f8eae6"
    MARKER="Release/libcef.dll"
    ;;
  windowsarm64)
    SHA1="d1dab54342616791468857749e3a247ff0d8689b"
    MARKER="Release/libcef.dll"
    ;;
  linux64)
    SHA1="0a67d621190535e2c959dce5a8d8668cdbbf0fbd"
    MARKER="Release/libcef.so"
    ;;
  linuxarm64)
    SHA1="367ce2e0ef2e4f61068cbe95efbdff3c0a4b2a52"
    MARKER="Release/libcef.so"
    ;;
  *)
    echo "fetch-cef: unknown platform '$PLATFORM' (expected macosarm64, windows64, windowsarm64, linux64, linuxarm64)" >&2
    exit 1
    ;;
esac

if [ "$(uname -s)" = "Darwin" ]; then
  DEFAULT_CACHE="$HOME/Library/Caches/apexcode-cef"
else
  DEFAULT_CACHE="${XDG_CACHE_HOME:-$HOME/.cache}/apexcode-cef"
fi
CACHE_DIR="${APEXCODE_CEF_CACHE:-$DEFAULT_CACHE}"

DIR_NAME="cef_binary_${CEF_VERSION}_${PLATFORM}_minimal"
TARBALL="${DIR_NAME}.tar.xz"
DEST_DIR="${CACHE_DIR}/${DIR_NAME}"

# Fast path: already extracted and intact.
if [ -f "${DEST_DIR}/include/cef_api_hash.h" ] && [ -f "${DEST_DIR}/${MARKER}" ]; then
  printf '%s\n' "$DEST_DIR"
  exit 0
fi

mkdir -p "$CACHE_DIR"
ARCHIVE="${CACHE_DIR}/${TARBALL}"

URL_ENCODED_TARBALL="$(printf '%s' "$TARBALL" | sed 's/+/%2B/g')"
DOWNLOAD_URL="${CDN_BASE}/${URL_ENCODED_TARBALL}"

verify_sha1() {
  file="$1"
  expected="$2"
  if command -v shasum >/dev/null 2>&1; then
    actual="$(shasum -a 1 "$file" | awk '{print $1}')"
  elif command -v sha1sum >/dev/null 2>&1; then
    actual="$(sha1sum "$file" | awk '{print $1}')"
  else
    echo "fetch-cef: neither shasum nor sha1sum found" >&2
    return 1
  fi
  [ "$actual" = "$expected" ]
}

if [ ! -f "$ARCHIVE" ] || ! verify_sha1 "$ARCHIVE" "$SHA1"; then
  echo "fetch-cef: downloading ${TARBALL}..." >&2
  TMP_ARCHIVE="${ARCHIVE}.tmp.$$"
  trap 'rm -f "$TMP_ARCHIVE"' EXIT
  curl -fSL --retry 3 --retry-delay 2 -o "$TMP_ARCHIVE" "$DOWNLOAD_URL"
  if ! verify_sha1 "$TMP_ARCHIVE" "$SHA1"; then
    echo "fetch-cef: SHA-1 mismatch for ${TARBALL} (expected ${SHA1})" >&2
    exit 1
  fi
  mv -f "$TMP_ARCHIVE" "$ARCHIVE"
  trap - EXIT
fi

echo "fetch-cef: extracting ${TARBALL} to ${CACHE_DIR}..." >&2
TMP_EXTRACT="${CACHE_DIR}/.extract.$$"
trap 'rm -rf "$TMP_EXTRACT"' EXIT
mkdir -p "$TMP_EXTRACT"
tar -xJf "$ARCHIVE" -C "$TMP_EXTRACT"
if [ ! -f "${TMP_EXTRACT}/${DIR_NAME}/include/cef_api_hash.h" ] || [ ! -f "${TMP_EXTRACT}/${DIR_NAME}/${MARKER}" ]; then
  echo "fetch-cef: extracted archive missing expected CEF files" >&2
  exit 1
fi
rm -rf "$DEST_DIR"
mv "${TMP_EXTRACT}/${DIR_NAME}" "$DEST_DIR"
trap - EXIT
rm -rf "$TMP_EXTRACT"

printf '%s\n' "$DEST_DIR"
