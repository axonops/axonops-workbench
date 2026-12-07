#!/usr/bin/env bash
# Imports the signing certificates into a temporary keychain on a macOS
# runner. Reads the .p12 certificates (base64, a data: URI or an https URL)
# and their passwords from the environment and never prints them.
#
# usage: scripts/macos-keychain.sh create|delete
# env (create): KEYCHAIN_PATH, KEYCHAIN_PASSWORD, and for each certificate
#   CSC_LINK/CSC_KEY_PASSWORD (Developer ID Application) and
#   CSC_INSTALLER_LINK/CSC_INSTALLER_KEY_PASSWORD (Developer ID Installer; optional).
set -euo pipefail

action=${1:?usage: macos-keychain.sh create|delete}
kc=${KEYCHAIN_PATH:?KEYCHAIN_PATH is not set}

import_p12() { # secret name, certificate (as electron-builder takes CSC_LINK), password
  local d f data=$2
  d=$(mktemp -d)
  f=$d/cert.p12
  case "$data" in
    https://*) curl -fsSL --proto '=https' "$data" -o "$f" ;;
    *)
      case "$data" in data:*) data=${data#*,} ;; esac
      printf '%s' "$data" | tr -d ' \t\r\n' | base64 --decode > "$f" || true ;;
  esac
  # A PKCS#12 file starts with a DER sequence (0x30).
  if [ "$(head -c 1 "$f" | od -An -tx1 | tr -d ' \n')" != 30 ]; then
    rm -rf "$d"
    echo "$1 is not a base64 or https .p12 certificate" >&2; exit 1
  fi
  # -f pkcs12: security cannot guess the format of every file
  security import "$f" -f pkcs12 -k "$kc" -P "$3" -T /usr/bin/codesign -T /usr/bin/productbuild -T /usr/bin/security
  rm -rf "$d"
}

# A .p12 often holds the certificate and key but not Apple's intermediate, and
# a runner may lack it too: the identity is then there but not "valid", and
# find-identity -v does not list it. electron-builder brought its own copies.
import_apple_intermediates() {
  local d name
  d=$(mktemp -d)
  for name in DeveloperIDG2CA DeveloperIDCA; do
    if curl -fsSL --proto '=https' --retry 3 "https://www.apple.com/certificateauthority/$name.cer" -o "$d/$name.cer"; then
      security import "$d/$name.cer" -k "$kc" || echo "$name was not imported (already present?)" >&2
    else
      echo "$name could not be downloaded" >&2
    fi
  done
  rm -rf "$d"
}

case "$action" in
  create)
    : "${KEYCHAIN_PASSWORD:?KEYCHAIN_PASSWORD is not set}"
    security create-keychain -p "$KEYCHAIN_PASSWORD" "$kc"
    security set-keychain-settings -lut 3600 "$kc"
    security unlock-keychain -p "$KEYCHAIN_PASSWORD" "$kc"
    import_apple_intermediates
    import_p12 CSC_LINK "${CSC_LINK:?CSC_LINK is not set}" "${CSC_KEY_PASSWORD:?CSC_KEY_PASSWORD is not set}"
    if [ -n "${CSC_INSTALLER_LINK:-}" ]; then
      import_p12 CSC_INSTALLER_LINK "$CSC_INSTALLER_LINK" "${CSC_INSTALLER_KEY_PASSWORD:?CSC_INSTALLER_KEY_PASSWORD is not set}"
    fi
    security set-key-partition-list -S apple-tool:,apple:,codesign: -s -k "$KEYCHAIN_PASSWORD" "$kc" >/dev/null
    security list-keychains -d user -s "$kc" login.keychain
    ;;
  delete)
    security delete-keychain "$kc" || true
    ;;
  *) echo "usage: macos-keychain.sh create|delete" >&2; exit 1;;
esac
