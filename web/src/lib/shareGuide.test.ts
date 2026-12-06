// 访问地址配置教程（对外地址 / 分享地址）的命令、Hub 系统识别与监听地址解析单测（R-635）。
import { test } from 'node:test'
import assert from 'node:assert/strict'
import {
  DEFAULT_PUBLIC_HOST,
  DEFAULT_SHARE_HOST,
  PUBLIC_TUNNEL_NAME,
  caddyConfigSnippet,
  hubPlatformToOS,
  installCloudflaredCmd,
  nginxConfigSnippet,
  parseHubListenAddr,
  resolvePublicHost,
  resolveShareHost,
  tunnelConfigYml,
  tunnelLoginCreateCmd,
  tunnelRouteCmd,
  tunnelRunCmd,
  tunnelServiceCmd,
} from './shareGuide.ts'

test('hubPlatformToOS 按 Hub 实际系统自动选中，不依赖浏览器 UA；缺省时回退 UA', () => {
  assert.deepEqual(hubPlatformToOS('darwin', 'Mozilla/5.0 (Windows NT 10.0)'), { platform: 'mac', detected: true })
  assert.deepEqual(hubPlatformToOS('linux', 'Mozilla/5.0 (Macintosh; Intel Mac OS X)'), { platform: 'linux', detected: true })
  assert.deepEqual(hubPlatformToOS('windows', 'Mozilla/5.0 (X11; Linux x86_64)'), { platform: 'windows', detected: true })
  assert.deepEqual(hubPlatformToOS('', 'Mozilla/5.0 (Windows NT 10.0)'), { platform: 'windows', detected: false })
  assert.deepEqual(hubPlatformToOS(undefined, 'Mozilla/5.0 (Macintosh)'), { platform: 'mac', detected: false })
})

test('parseHubListenAddr 把通配地址转为本机回环并保留端口、真实标记与仅本机监听标记', () => {
  assert.deepEqual(parseHubListenAddr('0.0.0.0:7310'), {
    raw: '0.0.0.0:7310',
    localUrl: 'http://127.0.0.1:7310',
    port: '7310',
    fromServer: true,
    loopbackOnly: false,
  })
  assert.deepEqual(parseHubListenAddr(':8080'), {
    raw: ':8080',
    localUrl: 'http://127.0.0.1:8080',
    port: '8080',
    fromServer: true,
    loopbackOnly: false,
  })
  assert.deepEqual(parseHubListenAddr('[::]:7310'), {
    raw: '[::]:7310',
    localUrl: 'http://127.0.0.1:7310',
    port: '7310',
    fromServer: true,
    loopbackOnly: false,
  })
  assert.deepEqual(parseHubListenAddr('127.0.0.1:17355'), {
    raw: '127.0.0.1:17355',
    localUrl: 'http://127.0.0.1:17355',
    port: '17355',
    fromServer: true,
    loopbackOnly: true,
  })
  assert.deepEqual(parseHubListenAddr('localhost:7310'), {
    raw: 'localhost:7310',
    localUrl: 'http://localhost:7310',
    port: '7310',
    fromServer: true,
    loopbackOnly: true,
  })
  assert.deepEqual(parseHubListenAddr('[::1]:9100'), {
    raw: '[::1]:9100',
    localUrl: 'http://[::1]:9100',
    port: '9100',
    fromServer: true,
    loopbackOnly: true,
  })
  assert.deepEqual(parseHubListenAddr('192.168.1.5:7310'), {
    raw: '192.168.1.5:7310',
    localUrl: 'http://192.168.1.5:7310',
    port: '7310',
    fromServer: true,
    loopbackOnly: false,
  })
  assert.deepEqual(parseHubListenAddr(''), {
    raw: '0.0.0.0:7310',
    localUrl: 'http://127.0.0.1:7310',
    port: '7310',
    fromServer: false,
    loopbackOnly: false,
  })
})

test('resolveShareHost / resolvePublicHost 优先用已填子域名，空或非法值退回保留示例域名', () => {
  assert.deepEqual(resolveShareHost(''), { host: DEFAULT_SHARE_HOST, isExample: true })
  assert.deepEqual(resolveShareHost('not a url'), { host: DEFAULT_SHARE_HOST, isExample: true })
  assert.deepEqual(resolveShareHost('https://share.example.org/path'), { host: 'share.example.org', isExample: false })
  assert.deepEqual(resolveShareHost('s.example.net'), { host: 's.example.net', isExample: false })

  assert.deepEqual(resolvePublicHost(''), { host: DEFAULT_PUBLIC_HOST, isExample: true })
  assert.deepEqual(resolvePublicHost('https://ks.example.org'), { host: 'ks.example.org', isExample: false })
})

test('Tunnel 命令、反向代理模板带入真实本机地址并区分对外地址与分享地址 Tunnel 名称', () => {
  assert.equal(installCloudflaredCmd('mac'), 'brew install cloudflared')
  assert.match(installCloudflaredCmd('linux'), /pkg\.cloudflare\.com\/cloudflared any main/)
  assert.equal(installCloudflaredCmd('windows'), 'winget install --id Cloudflare.cloudflared')

  assert.match(tunnelLoginCreateCmd(), /cloudflared tunnel login\ncloudflared tunnel create kitestring-share/)
  assert.match(tunnelLoginCreateCmd(PUBLIC_TUNNEL_NAME), /cloudflared tunnel create kitestring-hub/)
  assert.equal(tunnelRouteCmd('share.example.com'), 'cloudflared tunnel route dns kitestring-share share.example.com')
  assert.equal(tunnelRouteCmd('ks.example.com', PUBLIC_TUNNEL_NAME), 'cloudflared tunnel route dns kitestring-hub ks.example.com')

  const yml = tunnelConfigYml('mac', 'share.example.com', 'http://127.0.0.1:8080')
  assert.match(yml, /hostname: share\.example\.com/)
  assert.match(yml, /service: http:\/\/127\.0\.0\.1:8080/)
  assert.match(yml, /service: http_status:404/)

  assert.equal(tunnelRunCmd(), 'cloudflared tunnel run kitestring-share')
  assert.equal(tunnelRunCmd(PUBLIC_TUNNEL_NAME), 'cloudflared tunnel run kitestring-hub')
  assert.equal(tunnelServiceCmd('linux'), 'sudo cloudflared service install')
  assert.equal(tunnelServiceCmd('windows'), 'cloudflared service install')

  const caddy = caddyConfigSnippet('ks.example.com', 'http://127.0.0.1:17355')
  assert.match(caddy, /ks\.example\.com \{/)
  assert.match(caddy, /reverse_proxy http:\/\/127\.0\.0\.1:17355/)

  const nginx = nginxConfigSnippet('ks.example.com', 'http://127.0.0.1:17355')
  assert.match(nginx, /server_name ks\.example\.com;/)
  assert.match(nginx, /proxy_pass http:\/\/127\.0\.0\.1:17355;/)
  assert.match(nginx, /proxy_buffering off;/)
  assert.match(nginx, /client_max_body_size 100m;/)
})
