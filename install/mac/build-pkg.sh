#!/bin/sh
# Builds the Mac installer of TRAi Sync, dist/TRAi-Sync.pkg. It runs only on a Mac.
# Build dist/trai-sync-darwin-arm64 and dist/trai-sync-darwin-amd64 first, then:
#   sh install/mac/build-pkg.sh 0.2.1
#
# The installer is for the current user and needs no administrator password. It uses the same
# folder as install.sh, so it also updates a copy that the Terminal command installed.
#
# The result is not signed. sign-and-notarize.sh makes the signed one: it sets SIGN_APP and SIGN_PKG
# to the names of the two Developer ID certificates and runs this script.
set -eu

version="${1:?give the version: build-pkg.sh 0.2.1}"
numbers="${version%%[-+]*}"
here="$(cd "$(dirname "$0")" && pwd)"
repo="$(dirname "$(dirname "$here")")"
dist="$repo/dist"
work="$(mktemp -d)"
trap 'rm -rf "$work"' EXIT

# One program for Apple silicon and Intel.
root="$work/root"
app="$root/Applications/TRAi Sync.app"
mkdir -p "$root/.local/bin" "$app/Contents/MacOS" "$app/Contents/Resources"
lipo -create -output "$root/.local/bin/trai-sync" "$dist/trai-sync-darwin-arm64" "$dist/trai-sync-darwin-amd64"
chmod 755 "$root/.local/bin/trai-sync"
if [ -n "${SIGN_APP:-}" ]; then
  codesign --force --options runtime --timestamp --identifier agency.theriot.trai-sync.cli \
    --sign "$SIGN_APP" "$root/.local/bin/trai-sync"
fi

# The app in Applications opens a Terminal window that shows the commands.
sed "s/@VERSION@/$numbers/g" "$here/Info.plist" > "$app/Contents/Info.plist"
cp "$here/launch.sh" "$app/Contents/MacOS/TRAi Sync"
cp "$here/TRAi Sync.command" "$app/Contents/Resources/"
chmod 755 "$app/Contents/MacOS/TRAi Sync" "$app/Contents/Resources/TRAi Sync.command"

set="$work/icon.iconset"
mkdir "$set"
for s in 16 32 128 256 512; do
  d=$((s * 2))
  sips -z "$s" "$s" "$here/icon-1024.png" --out "$set/icon_${s}x${s}.png" >/dev/null
  sips -z "$d" "$d" "$here/icon-1024.png" --out "$set/icon_${s}x${s}@2x.png" >/dev/null
done
iconutil -c icns "$set" -o "$app/Contents/Resources/icon.icns"
if [ -n "${SIGN_APP:-}" ]; then
  codesign --force --options runtime --timestamp --sign "$SIGN_APP" "$app"
else
  codesign --force --sign - "$app"
fi

# Keep the app in Applications: do not let the installer follow a copy in a different folder.
pkgbuild --analyze --root "$root" "$work/component.plist" >/dev/null
plutil -replace 0.BundleIsRelocatable -bool NO "$work/component.plist"
mkdir "$work/scripts" "$work/pkgs"
cp "$here/scripts/postinstall" "$work/scripts/"
chmod 755 "$work/scripts/postinstall"
pkgbuild --root "$root" --component-plist "$work/component.plist" --scripts "$work/scripts" \
  --identifier agency.theriot.trai-sync --version "$numbers" --install-location / "$work/pkgs/trai-sync.pkg"

sed "s/@VERSION@/$numbers/g" "$here/distribution.xml" > "$work/distribution.xml"
set --
[ -z "${SIGN_PKG:-}" ] || set -- --sign "$SIGN_PKG" --timestamp
productbuild "$@" --distribution "$work/distribution.xml" --package-path "$work/pkgs" \
  --resources "$here/resources" "$dist/TRAi-Sync.pkg"
echo "Built $dist/TRAi-Sync.pkg"
