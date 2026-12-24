#!/usr/bin/env bash
# Builds nzblnk-turbo.app, as zip and disk image, on macOS (osacompile, lipo, PlistBuddy and codesign are macOS tools).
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
plist="$app/Contents/Info.plist"
pb() { /usr/libexec/PlistBuddy -c "$1" "$plist"; }
pb "Delete :CFBundleIdentifier" 2>/dev/null || true
pb "Add :CFBundleIdentifier string io.github.nzblnk-turbo"
pb "Delete :CFBundleShortVersionString" 2>/dev/null || true
pb "Add :CFBundleShortVersionString string $version"
pb "Delete :CFBundleURLTypes" 2>/dev/null || true
pb "Add :CFBundleURLTypes array"
pb "Add :CFBundleURLTypes:0 dict"
pb "Add :CFBundleURLTypes:0:CFBundleURLName string NZBLNK link"
pb "Add :CFBundleURLTypes:0:CFBundleURLSchemes array"
pb "Add :CFBundleURLTypes:0:CFBundleURLSchemes:0 string nzblnk"
# ad-hoc signature: a stable identity for LaunchServices and Gatekeeper prompts
codesign --force --deep --sign - "$app"
(cd "$out" && ditto -c -k --keepParent nzblnk-turbo.app "nzblnk-turbo_${version}_macos-universal.zip")
# disk image: the app next to a link to Applications, to drag it there
src=$(mktemp -d)
cp -R "$app" "$src/"
ln -s /Applications "$src/Applications"
dmg="$out/nzblnk-turbo_${version}_macos-universal.dmg"
rm -f "$dmg"
hdiutil create -quiet -volname "nzblnk-turbo" -srcfolder "$src" -format UDZO -ov "$dmg"
rm -rf "${src:?}"
codesign --force --sign - "$dmg"
echo "$out/nzblnk-turbo_${version}_macos-universal.zip"
echo "$dmg"
