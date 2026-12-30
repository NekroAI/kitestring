#!/bin/bash
# Start the native-architecture package from a read-only DMG with an empty
# profile. The local setup document is sufficient. Never contact a Hub.
set -euo pipefail
work=$(mktemp -d)
mkdir "$work/app" "$work/home"
hdiutil attach -readonly -nobrowse -mountpoint "$work/app" "$1" >/dev/null
pid=''
cleanup() {
  if [[ -n "$pid" ]]; then
    kill "$pid" 2>/dev/null || true
    wait "$pid" || true
  fi
  if hdiutil detach "$work/app" >/dev/null; then rm -rf "$work"; fi
}
trap cleanup EXIT
exe="$work/app/纸鸢.app/Contents/MacOS/Kitestring"
[[ $(lipo -archs "$exe") == "$(uname -m)" ]]
env -i PATH=/usr/bin:/bin HOME="$work/home" CFFIXED_USER_HOME="$work/home" TMPDIR="$work/home" \
  "$exe" --no-proxy-server '--host-resolver-rules=MAP * ~NOTFOUND' \
  --remote-debugging-address=127.0.0.1 --remote-debugging-port=0 >"$work/log" 2>&1 &
pid=$!
node - "$work/log" <<'JS'
const fs = require('node:fs')
const { setTimeout: delay } = require('node:timers/promises')
async function launch() {
  for (let i = 0; i < 120; i++) {
    await delay(250)
    const port = fs.readFileSync(process.argv[2], 'utf8').match(/DevTools listening on ws:\/\/127\.0\.0\.1:(\d+)/)?.[1]
    if (!port) continue
    const response = await fetch('http://127.0.0.1:' + port + '/json/list', { signal: AbortSignal.timeout(2000) })
    const pages = await response.json()
    if (pages.some(page => page.type === 'page' && page.title === '纸鸢' &&
        page.url.startsWith('file:') && page.url.endsWith('/desktop/setup.html'))) {
      console.log('Personal setup ready')
      return
    }
  }
  throw Error('Missing local setup page')
}
launch()
JS
