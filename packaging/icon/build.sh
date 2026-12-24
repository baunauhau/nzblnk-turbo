#!/usr/bin/env bash
# Rebuilds the icon files from make-svg.py. They are committed, so a release needs none
# of these tools.
#   Linux: inkscape and ImageMagick (convert) -> nzblnk-turbo.ico, nzblnk-turbo.iconset/
#   macOS: iconutil -c icns nzblnk-turbo.iconset -> nzblnk-turbo.icns
# 16 px (and 16 px @1x on macOS) uses icon-small.svg: the gauge without letters.
set -euo pipefail
cd "$(dirname "$0")"
python3 make-svg.py
png() { inkscape "$1" -w "$2" -h "$2" -o "$3" 2>/dev/null; }
tmp=$(mktemp -d)
png icon-small.svg 16 "$tmp/16.png"
for s in 32 48 64 128 256 512 1024; do png icon.svg $s "$tmp/$s.png"; done
convert "$tmp/16.png" "$tmp/32.png" "$tmp/48.png" "$tmp/256.png" nzblnk-turbo.ico
set_=nzblnk-turbo.iconset
rm -rf "${set_:?}" && mkdir "$set_"
cp "$tmp/16.png" "$set_/icon_16x16.png"
cp "$tmp/32.png" "$set_/icon_16x16@2x.png"
cp "$tmp/32.png" "$set_/icon_32x32.png"
cp "$tmp/64.png" "$set_/icon_32x32@2x.png"
for s in 128 256 512; do
	cp "$tmp/$s.png" "$set_/icon_${s}x${s}.png"
	cp "$tmp/$((s * 2)).png" "$set_/icon_${s}x${s}@2x.png"
done
cp "$tmp/256.png" nzblnk-turbo-256.png
rm -rf "${tmp:?}"
if command -v iconutil >/dev/null; then iconutil -c icns "$set_" -o nzblnk-turbo.icns; fi
