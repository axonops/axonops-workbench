#!/usr/bin/env bash
# Imports the signing certificates into a temporary keychain on a macOS
# runner. Reads base64 .p12 files and their passwords from the environment
# and never prints them.
#
# usage: scripts/macos-keychain.sh create|delete
# env (create): KEYCHAIN_PATH, KEYCHAIN_PASSWORD, and for each certificate
#   CSC_LINK/CSC_KEY_PASSWORD (Developer ID Application) and
#   CSC_INSTALLER_LINK/CSC_INSTALLER_KEY_PASSWORD (Developer ID Installer; optional).
set -euo pipefail

action=${1:?usage: macos-keychain.sh create|delete}
kc=${KEYCHAIN_PATH:?KEYCHAIN_PATH is not set}

import_p12() { # base64 data, password
  local f
  f=$(mktemp)
  printf '%s' "$1" | base64 --decode > "$f"
  security import "$f" -k "$kc" -P "$2" -T /usr/bin/codesign -T /usr/bin/productbuild -T /usr/bin/security
  rm -f "$f"
}

case "$action" in
  create)
    : "${KEYCHAIN_PASSWORD:?KEYCHAIN_PASSWORD is not set}"
    security create-keychain -p "$KEYCHAIN_PASSWORD" "$kc"
    security set-keychain-settings -lut 3600 "$kc"
    security unlock-keychain -p "$KEYCHAIN_PASSWORD" "$kc"
    import_p12 "${CSC_LINK:?CSC_LINK is not set}" "${CSC_KEY_PASSWORD:?CSC_KEY_PASSWORD is not set}"
    if [ -n "${CSC_INSTALLER_LINK:-}" ]; then
      import_p12 "$CSC_INSTALLER_LINK" "${CSC_INSTALLER_KEY_PASSWORD:?CSC_INSTALLER_KEY_PASSWORD is not set}"
    fi
    security set-key-partition-list -S apple-tool:,apple:,codesign: -s -k "$KEYCHAIN_PASSWORD" "$kc" >/dev/null
    security list-keychains -d user -s "$kc" login.keychain
    ;;
  delete)
    security delete-keychain "$kc" || true
    ;;
  *) echo "usage: macos-keychain.sh create|delete" >&2; exit 1;;
esac
