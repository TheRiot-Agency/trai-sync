#!/bin/sh
# Builds dist/TRAi-Sync.pkg, signs it for TRA and gets Apple's approval (notarization). It is made
# for GitHub's Macs. It stops when a secret is missing or when Apple does not accept the installer,
# so a release cannot get an installer that the Mac blocks.
#   sh install/mac/sign-and-notarize.sh 0.3.0
#
# It reads these secrets from the environment. The repository settings on GitHub hold them:
#   MAC_CERTIFICATES_P12       one .p12 file with the "Developer ID Application" and the
#                              "Developer ID Installer" certificates and their keys, as base64
#   MAC_CERTIFICATES_PASSWORD  the password of that .p12 file
#   APPLE_API_KEY              the text of the App Store Connect team key (AuthKey_....p8)
#   APPLE_API_KEY_ID           the key ID
#   APPLE_API_ISSUER           the issuer ID
set -eu
umask 077

version="${1:?give the version: sign-and-notarize.sh 0.3.0}"
here="$(cd "$(dirname "$0")" && pwd)"
pkg="$(dirname "$(dirname "$here")")/dist/TRAi-Sync.pkg"

missing=''
for name in MAC_CERTIFICATES_P12 MAC_CERTIFICATES_PASSWORD APPLE_API_KEY APPLE_API_KEY_ID APPLE_API_ISSUER; do
  eval "value=\${$name:-}"
  [ -n "$value" ] || missing="$missing $name"
done
if [ -n "$missing" ]; then
  echo "::error::The Mac installer cannot be signed. These repository secrets are missing:$missing"
  exit 1
fi

work="$(mktemp -d)"
keychain="$work/signing.keychain-db"
before="$(security list-keychains -d user | tr -d '"')"
cleanup() {
  # shellcheck disable=SC2086
  security list-keychains -d user -s $before || true
  security delete-keychain "$keychain" 2>/dev/null || true
  rm -rf "$work"
}
trap cleanup EXIT

# The certificates go in a keychain of their own, which is deleted at the end.
password="$(uuidgen)"
printf '%s' "$MAC_CERTIFICATES_P12" | base64 --decode > "$work/certificates.p12"
security create-keychain -p "$password" "$keychain"
security set-keychain-settings -lut 7200 "$keychain"
security unlock-keychain -p "$password" "$keychain"
security import "$work/certificates.p12" -k "$keychain" -P "$MAC_CERTIFICATES_PASSWORD" \
  -T /usr/bin/codesign -T /usr/bin/productbuild
security set-key-partition-list -S apple-tool:,apple: -s -k "$password" "$keychain" >/dev/null
# shellcheck disable=SC2086
security list-keychains -d user -s "$keychain" $before

identity() {
  security find-identity -v "$keychain" | sed -n "s/.*\"\($1: [^\"]*\)\".*/\1/p" | head -n 1
}
SIGN_APP="$(identity 'Developer ID Application')"
SIGN_PKG="$(identity 'Developer ID Installer')"
if [ -z "$SIGN_APP" ] || [ -z "$SIGN_PKG" ]; then
  echo "::error::MAC_CERTIFICATES_P12 must hold a valid Developer ID Application certificate and a valid Developer ID Installer certificate, each with its key."
  exit 1
fi
export SIGN_APP SIGN_PKG
# The files in the installer need the normal permissions.
(umask 022 && sh "$here/build-pkg.sh" "$version")
pkgutil --check-signature "$pkg"

echo "Apple checks the installer. This can take some minutes."
printf '%s\n' "$APPLE_API_KEY" > "$work/key.p8"
xcrun notarytool submit "$pkg" --key "$work/key.p8" --key-id "$APPLE_API_KEY_ID" --issuer "$APPLE_API_ISSUER" \
  --wait --timeout 45m --output-format json > "$work/result.json" || true
status="$(plutil -extract status raw -o - "$work/result.json" 2>/dev/null || true)"
if [ "$status" != Accepted ]; then
  cat "$work/result.json"
  id="$(plutil -extract id raw -o - "$work/result.json" 2>/dev/null || true)"
  [ -z "$id" ] || xcrun notarytool log "$id" --key "$work/key.p8" --key-id "$APPLE_API_KEY_ID" --issuer "$APPLE_API_ISSUER" || true
  echo "::error::Apple did not accept the Mac installer."
  exit 1
fi

# The approval goes in the file, so the Mac can check it with no internet connection.
xcrun stapler staple "$pkg"
xcrun stapler validate "$pkg"
spctl --assess --type install -vv "$pkg"
echo "Signed and accepted by Apple: $pkg"
