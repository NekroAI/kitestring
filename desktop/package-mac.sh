#!/bin/bash
# Personal, ad-hoc signed builds only. No workspace, profiles or site configuration.
set -euo pipefail
cd "$(dirname "$0")"
version=1.0.2
runtime=44.7.0
mkdir -p .local dist
work=$(mktemp -d "$PWD/.local/build.XXXXXX")
trap 'rm -rf "$work"' EXIT

icon="$work/Kite.iconset"
mkdir "$icon"
# Keep the existing kite artwork on a light tile in both menu themes.
node - "$work/icon.svg" <<'JS'
const fs = require('node:fs')
const logo = fs.readFileSync('../web/public/kite.svg', 'utf8').match(/<g [\s\S]*<\/g>/)[0]
fs.writeFileSync(process.argv[2], `<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 100 100">
<defs><linearGradient id="sky" x2="0" y2="1"><stop stop-color="white"/><stop offset="1" stop-color="#dcebff"/></linearGradient></defs>
<rect x="8" y="8" width="84" height="84" rx="19" fill="url(#sky)"/>
<g transform="translate(16 15) scale(.68)">${logo}</g></svg>`)
JS
for n in 16 32 128 256 512; do
  for scale in 1 2; do
    size=$((n * scale))
    suffix=""
    if [[ $scale == 2 ]]; then suffix="@2x"; fi
    sips -s format png -z "$size" "$size" "$work/icon.svg" --out "$icon/icon_${n}x${n}${suffix}.png" >/dev/null
  done
done
iconutil -c icns "$icon" -o "$work/Kite.icns"
if [[ ! -x .local/dmg-env/bin/dmgbuild ]]; then
  python3 -m venv .local/dmg-env
  .local/dmg-env/bin/python -m pip install --disable-pip-version-check dmgbuild==1.6.5 ds-store==1.3.1 mac-alias==2.2.2
fi
sips -s format png -z 414 660 install.svg --out "$work/install.png" >/dev/null
sips -s format png -z 828 1320 install.svg --out "$work/install@2x.png" >/dev/null
if [[ $# == 0 ]]; then set -- arm64 x64; fi
for arch in "$@"; do
  case "$arch" in
    arm64) sha=e04e411b58a0a14375dd21b0ab4a378fd38930a702e4e20e322fee4849404c0b; cpu=arm64 ;;
    x64) sha=4fe494a7159b10a81e2098dab388719582065e99e604c4510bb117e282213566; cpu=x86_64 ;;
    *) exit 2 ;;
  esac
  zip=electron-v$runtime-darwin-$arch.zip
  if [[ ! -f .local/$zip ]]; then
    curl -fLSs --retry 2 "https://github.com/electron/electron/releases/download/v$runtime/$zip" -o "$work/$zip"
    echo "$sha  $work/$zip" | shasum -a 256 -c -
    mv "$work/$zip" .local/
  fi
  echo "$sha  .local/$zip" | shasum -a 256 -c -
  src="$work/$arch"
  stage="$src/image"
  mkdir -p "$stage"
  ditto -x -k ".local/$zip" "$src"
  app="$stage/纸鸢.app"
  mv "$src/Electron.app" "$app"
  res="$app/Contents/Resources"
  plist="$app/Contents/Info.plist"
  [[ $(lipo -archs "$app/Contents/MacOS/Electron") == "$cpu" ]]
  mv "$app/Contents/MacOS/Electron" "$app/Contents/MacOS/Kitestring"
  for key in CFBundleDisplayName CFBundleName; do plutil -replace "$key" -string 纸鸢 "$plist"; done
  for key in CFBundleShortVersionString CFBundleVersion; do plutil -replace "$key" -string "$version" "$plist"; done
  plutil -replace CFBundleExecutable -string Kitestring "$plist"
  plutil -replace CFBundleIdentifier -string app.kitestring.desktop.personal "$plist"
  plutil -insert NSLocalNetworkUsageDescription -string '连接你指定的局域网纸鸢工作区。' "$plist"
  plutil -remove ElectronAsarIntegrity "$plist"
  rm "$res/default_app.asar"
  cp "$work/Kite.icns" "$res/electron.icns"
  cp "$src/LICENSE" "$res/Electron-LICENSE"
  cp "$src/LICENSES.chromium.html" "$res/"
  cp ../LICENSE "$res/Kitestring-LICENSE"
  mkdir -p "$res/app/desktop" "$res/app/web/src" "$res/app/web/public"
  cp ../web/src/tokens.css "$res/app/web/src/"
  cp ../web/public/kite.svg "$res/app/web/public/"
  cp personal.cjs browser-login.{cjs,html} setup.{cjs,css,html,js} lan.cjs shell.cjs policy.cjs preload.cjs offline.{css,cjs} "$res/app/desktop/"
  printf '{"name":"kitestring","productName":"纸鸢","version":"%s","main":"desktop/personal.cjs"}\n' "$version" > "$res/app/package.json"
  codesign --force --deep --sign - "$app"
  codesign --verify --deep --strict "$app"
  target="Kitestring-$version-mac-$arch.dmg"
  .local/dmg-env/bin/dmgbuild -s dmg-settings.py -D "app=$app" -D "assets=$work" "纸鸢 $version ($arch)" "$work/$target"
  hdiutil verify -quiet "$work/$target"
  # Finder metadata is written after signing. Validate the mounted copy too.
  mount="$src/mounted"
  mkdir "$mount"
  hdiutil attach -readonly -nobrowse -mountpoint "$mount" "$work/$target" >/dev/null
  if ! (codesign --verify --deep --strict "$mount/纸鸢.app" &&
        [[ -f "$mount/.DS_Store" && -e "$mount/.background.tiff" && -L "$mount/Applications" ]]); then
    hdiutil detach "$mount" >/dev/null
    exit 1
  fi
  hdiutil detach "$mount" >/dev/null
  mv "$work/$target" dist/
  shasum -a 256 "dist/$target"
done
