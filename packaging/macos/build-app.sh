#!/usr/bin/env bash
# Builds nzblnk-turbo.app, as zip and disk image, on macOS (osacompile, lipo, PlistBuddy,
# codesign and tiffutil are macOS tools; the disk image needs dmgbuild, installed into a
# temporary venv with pip).
#   packaging/macos/build-app.sh <version> <darwin-amd64 binary> <darwin-arm64 binary> <out dir>
set -euo pipefail
version=$1 amd64=$2 arm64=$3 out=$4
here=$(cd "$(dirname "$0")" && pwd)
app="$out/nzblnk-turbo.app"
rm -rf "$app"
mkdir -p "$out"
osacompile -o "$app" "$here/nzblnk-turbo.applescript"
lipo -create -output "$app/Contents/Resources/nzblnk-turbo" "$amd64" "$arm64"
chmod 755 "$app/Contents/Resources/nzblnk-turbo"
cp "$here/../icon/nzblnk-turbo.icns" "$app/Contents/Resources/applet.icns"
# osacompile also writes an asset catalog with the script icon, which macOS prefers
rm -f "$app/Contents/Resources/Assets.car"
plist="$app/Contents/Info.plist"
pb() { /usr/libexec/PlistBuddy -c "$1" "$plist"; }
pb "Delete :CFBundleIdentifier" 2>/dev/null || true
pb "Add :CFBundleIdentifier string io.github.nzblnk-turbo"
pb "Delete :CFBundleShortVersionString" 2>/dev/null || true
pb "Add :CFBundleShortVersionString string $version"
pb "Delete :CFBundleIconName" 2>/dev/null || true
pb "Delete :CFBundleURLTypes" 2>/dev/null || true
pb "Add :CFBundleURLTypes array"
pb "Add :CFBundleURLTypes:0 dict"
pb "Add :CFBundleURLTypes:0:CFBundleURLName string NZBLNK link"
pb "Add :CFBundleURLTypes:0:CFBundleURLSchemes array"
pb "Add :CFBundleURLTypes:0:CFBundleURLSchemes:0 string nzblnk"
# ad-hoc signature: a stable identity for LaunchServices and Gatekeeper prompts
codesign --force --deep --sign - "$app"
(cd "$out" && ditto -c -k --keepParent nzblnk-turbo.app "nzblnk-turbo_${version}_macos-universal.zip")
# disk image: the app beside a link to Applications over a background with an arrow.
# Not signed: a signed image is checked by Gatekeeper on its own and has to be allowed
# separately, before the app.
work=$(mktemp -d)
python3 -m venv "$work/venv"
"$work/venv/bin/pip" install -q --disable-pip-version-check "dmgbuild==1.6.5"
tiffutil -cathidpicheck "$here/dmg-background.png" "$here/dmg-background@2x.png" -out "$work/background.tiff" 2>/dev/null
dmg="$out/nzblnk-turbo_${version}_macos-universal.dmg"
rm -f "$dmg"
log=$("$work/venv/bin/dmgbuild" -s "$here/dmg-settings.py" -D app="$app" -D background="$work/background.tiff" \
	-D icon="$here/../icon/nzblnk-turbo.icns" "nzblnk-turbo" "$dmg" 2>&1) || { echo "$log" >&2; exit 1; }
rm -rf "${work:?}"
echo "$out/nzblnk-turbo_${version}_macos-universal.zip"
echo "$dmg"
