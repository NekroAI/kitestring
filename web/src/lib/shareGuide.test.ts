// 分享地址 Cloudflare 配置教程的命令与监听地址解析单测（R-635）。
import { test } from 'node:test'
import assert from 'node:assert/strict'
import {
  DEFAULT_SHARE_HOST,
  installCloudflaredCmd,
  parseHubListenAddr,
  resolveShareHost,
  tunnelConfigYml,
  tunnelLoginCreateCmd,
  tunnelRouteCmd,
  tunnelRunCmd,
  tunnelServiceCmd,
} from './shareGuide.ts'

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

test('resolveShareHost 优先用已填子域名，空或非法值退回保留示例域名', () => {
  assert.deepEqual(resolveShareHost(''), { host: DEFAULT_SHARE_HOST, isExample: true })
  assert.deepEqual(resolveShareHost('not a url'), { host: DEFAULT_SHARE_HOST, isExample: true })
  assert.deepEqual(resolveShareHost('https://share.example.org/path'), { host: 'share.example.org', isExample: false })
  assert.deepEqual(resolveShareHost('s.example.net'), { host: 's.example.net', isExample: false })
})

test('Tunnel 命令与 config.yml 带入真实本机地址并覆盖三个平台', () => {
  assert.equal(installCloudflaredCmd('mac'), 'brew install cloudflared')
  assert.match(installCloudflaredCmd('linux'), /pkg\.cloudflare\.com\/cloudflared any main/)
  assert.equal(installCloudflaredCmd('windows'), 'winget install --id Cloudflare.cloudflared')

  assert.match(tunnelLoginCreateCmd(), /cloudflared tunnel login\ncloudflared tunnel create kitestring-share/)
  assert.equal(tunnelRouteCmd('share.example.com'), 'cloudflared tunnel route dns kitestring-share share.example.com')

  const yml = tunnelConfigYml('mac', 'share.example.com', 'http://127.0.0.1:8080')
  assert.match(yml, /hostname: share\.example\.com/)
  assert.match(yml, /service: http:\/\/127\.0\.0\.1:8080/)
  assert.match(yml, /service: http_status:404/)

  assert.equal(tunnelRunCmd(), 'cloudflared tunnel run kitestring-share')
  assert.equal(tunnelServiceCmd('linux'), 'sudo cloudflared service install')
  assert.equal(tunnelServiceCmd('windows'), 'cloudflared service install')
})
