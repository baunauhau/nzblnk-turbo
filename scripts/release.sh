#!/usr/bin/env bash
# Builds the release archives into dist/:
#   nzblnk-turbo_<version>_linux-{amd64,arm64}.tar.gz
#   nzblnk-turbo_<version>_windows-{amd64,arm64}.zip
#   nzblnk-turbo_<version>_darwin-{amd64,arm64}  (bare programs: the macOS app is built
#                                                 from them on a Mac, packaging/macos)
#   SHA256SUMS
# Usage: scripts/release.sh [version]   (default: git describe)
set -euo pipefail
cd "$(dirname "$0")/.."
version=${1:-$(git describe --tags --always --dirty)}
dist=dist
rm -rf "${dist:?}"
mkdir -p "$dist"
build() { # os arch out
	CGO_ENABLED=0 GOOS=$1 GOARCH=$2 go build -trimpath -ldflags "-s -w -X main.version=$version" -o "$3" ./cmd/nzblnk-turbo
}
for arch in amd64 arm64; do
	d=$(mktemp -d)
	n="nzblnk-turbo_${version}_linux-$arch"
	mkdir "$d/$n"
	build linux $arch "$d/$n/nzblnk-turbo"
	cp LICENSE docs/INSTALL.md "$d/$n/"
	tar -C "$d" -czf "$dist/$n.tar.gz" "$n"
	rm -rf "${d:?}"

	d=$(mktemp -d)
	n="nzblnk-turbo_${version}_windows-$arch"
	mkdir "$d/$n"
	build windows $arch "$d/$n/nzblnk-turbo.exe"
	cp LICENSE docs/INSTALL.md "$d/$n/"
	(cd "$d" && zip -qr - "$n") >"$dist/$n.zip"
	rm -rf "${d:?}"

	build darwin $arch "$dist/nzblnk-turbo_${version}_darwin-$arch"
done
(cd "$dist" && sha256sum -- * >SHA256SUMS)
ls -l "$dist"
