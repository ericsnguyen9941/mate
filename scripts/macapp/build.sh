#!/bin/bash
# Builds mate.app: a window (main.swift) with mate and its page inside.
# Usage: build.sh <page dir> <out.app>, the page being what
# scripts/webui/build.sh wrote. Needs Go and Xcode's command line tools. The
# app is signed for this machine only.
set -euo pipefail
here=$(cd "$(dirname "$0")" && pwd)
root=$(cd "$here/../.." && pwd)
[ $# -eq 2 ] || { sed -n 2,5p "$0"; exit 2; }
[ -f "$1/index.html" ] || { echo "build.sh: no page in $1" >&2; exit 1; }
page=$(cd "$1" && pwd)
case $2 in *.app) ;; *) echo "build.sh: $2 is not an .app" >&2; exit 2 ;; esac
mkdir -p "$(dirname "$2")"
out=$(cd "$(dirname "$2")" && pwd)/$(basename "$2")

new=$(mktemp -d "$(dirname "$out")/.mate-app.XXXXXX")
trap 'rm -rf "$new"' EXIT
c=$new/mate.app/Contents
mkdir -p "$c/MacOS" "$c/Resources"
make -s -C "$root" build BIN="$c/Resources/mate"
swiftc -O -swift-version 5 -target "$(uname -m)-apple-macosx14.0" -o "$c/MacOS/mate-app" "$here/main.swift"
cp -R "$page" "$c/Resources/ui"
cp "$here/mate.icns" "$c/Resources/mate.icns"
version=$(git -C "$root" describe --tags --always --dirty)
cat > "$c/Info.plist" <<P
<?xml version="1.0" encoding="UTF-8"?>
<!DOCTYPE plist PUBLIC "-//Apple//DTD PLIST 1.0//EN" "http://www.apple.com/DTDs/PropertyList-1.0.dtd">
<plist version="1.0"><dict>
<key>CFBundleIdentifier</key><string>com.github.nguyenngocanh94.mate</string>
<key>CFBundleName</key><string>mate</string>
<key>CFBundleExecutable</key><string>mate-app</string>
<key>CFBundleIconFile</key><string>mate</string>
<key>CFBundlePackageType</key><string>APPL</string>
<key>CFBundleShortVersionString</key><string>$version</string>
<key>CFBundleVersion</key><string>$(git -C "$root" rev-list --count HEAD)</string>
<key>CFBundleDevelopmentRegion</key><string>vi</string>
<key>LSMinimumSystemVersion</key><string>14.0</string>
<key>LSApplicationCategoryType</key><string>public.app-category.developer-tools</string>
<key>NSHighResolutionCapable</key><true/>
<key>NSAppTransportSecurity</key><dict><key>NSAllowsLocalNetworking</key><true/></dict>
</dict></plist>
P
codesign --force --sign - "$c/Resources/mate"
codesign --force --sign - "$new/mate.app"
codesign --verify --deep --strict "$new/mate.app"
rm -rf "$out"
mv "$new/mate.app" "$out"
du -sh "$out"
