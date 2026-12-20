import assert from 'node:assert/strict'
import { EventEmitter } from 'node:events'
import { mkdtempSync, rmSync, writeFileSync } from 'node:fs'
import http from 'node:http'
import os from 'node:os'
import path from 'node:path'
import { PassThrough } from 'node:stream'
import test from 'node:test'

import { pickKsBin } from '../index.js'
import { DaemonClient } from '../lib/daemon.js'
import { McpClient } from '../lib/mcp.js'
import { normalizeToolSchema } from '../lib/schema.js'

// ---- schema 收敛 ---------------------------------------------------------

test('可空类型收敛成单个 type，未知关键字丢掉，object 补 properties', () => {
  const out = normalizeToolSchema({
    type: 'object',
    $schema: 'x',
    properties: {
      title: { type: ['null', 'string'], description: '标题', format: 'uri' },
      tags: { type: ['null', 'array'], items: { type: 'string' } },
      tuple: { type: 'array', items: [{ type: 'number' }, { type: 'string' }] },
      any: { type: ['null'] },
      obj: { type: 'object' },
    },
    required: ['title', 3],
    additionalProperties: false,
  })
  assert.deepEqual(out, {
    type: 'object',
    properties: {
      title: { type: 'string', description: '标题' },
      tags: { type: 'array', items: { type: 'string' } },
      tuple: { type: 'array', items: { type: 'number' } },
      any: { type: 'string' },
      obj: { type: 'object', properties: {} },
    },
    required: ['title'],
    additionalProperties: false,
  })
})

test('非对象 schema 退化成空对象参数', () => {
  assert.deepEqual(normalizeToolSchema(null), { type: 'object', properties: {} })
  assert.deepEqual(normalizeToolSchema([1]), { type: 'object', properties: {} })
})

// ---- ks mcp 子进程 -------------------------------------------------------

function fakeChild() {
  const child = new EventEmitter()
  child.stdin = new PassThrough()
  child.stdout = new PassThrough()
  child.stderr = new PassThrough()
  child.exitCode = null
  child.signalCode = null
  child.kill = () => true
  // 回应 initialize
  child.stdin.on('data', (buf) => {
    for (const line of String(buf).split('\n')) {
      if (!line.trim()) continue
      const msg = JSON.parse(line)
      if (msg.method === 'initialize') child.stdout.write(`${JSON.stringify({ jsonrpc: '2.0', id: msg.id, result: { instructions: 'hi' } })}\n`)
    }
  })
  return child
}

test('stdin 出错（EPIPE）不抛到进程，挂着的请求失败；进程退出后写入直接报错', async () => {
  const child = fakeChild()
  const client = new McpClient({ command: 'ks', spawnFn: () => child })
  await client.start()
  assert.equal(client.instructions, 'hi')
  const pending = client.request('tools/list', {})
  const epipe = Object.assign(new Error('write EPIPE'), { code: 'EPIPE' })
  child.stdin.emit('error', epipe) // 没有监听的话这里会抛出，带崩 Host
  await assert.rejects(pending, /连接已断开/)
  let exited = false
  client.onExit = () => {
    exited = true
  }
  child.exitCode = 0
  child.emit('exit', 0, null)
  assert.ok(exited, '退出要通知插件去重连')
  await assert.rejects(client.request('tools/list', {}), /连接已关闭/)
  client.notify('notifications/cancelled', {}) // 通知静默失败，不抛
})

test('子进程 error 事件来两次也不会成为未处理的 error', async () => {
  const child = fakeChild()
  const client = new McpClient({ command: 'ks', spawnFn: () => child })
  await client.start()
  child.emit('error', new Error('kill ESRCH'))
  child.emit('error', new Error('again'))
  client.close()
})

test('真实子进程：初始化前就退出，start 报错而不是让 Host 崩溃', async () => {
  const client = new McpClient({ command: process.execPath, args: ['-e', 'process.stdin.destroy(); process.exit(0)'] })
  await assert.rejects(client.start(), /退出|连接/)
  client.close()
})

test('McpClient 启动子进程带 windowsHide: true，pickKsBin 按平台找 ks / ks.exe', async () => {
  let seenOpts = null
  const child = fakeChild()
  const client = new McpClient({
    command: 'ks.exe',
    spawnFn: (_cmd, _args, opts) => {
      seenOpts = opts
      return child
    },
  })
  await client.start()
  assert.equal(seenOpts?.windowsHide, true)
  client.close()

  assert.equal(pickKsBin('', 'win32', 'C:\\Users\\alice', (p) => p.endsWith('ks.exe')), path.join('C:\\Users\\alice', '.local', 'bin', 'ks.exe'))
  assert.equal(pickKsBin('', 'win32', 'C:\\Users\\alice', () => false), 'ks.exe')
  assert.equal(pickKsBin('', 'darwin', '/Users/alice', () => false), 'ks')
  assert.equal(pickKsBin('/custom/ks', 'win32', 'C:\\Users\\alice', () => true), '/custom/ks')
})

// ---- Windows 回环 HTTP 通道 ---------------------------------------------

function listenBridge(token) {
  const seen = []
  const srv = http.createServer((req, res) => {
    if (req.headers.authorization !== `Bearer ${token}`) {
      res.writeHead(401)
      res.end('unauthorized')
      return
    }
    let body = ''
    req.setEncoding('utf8')
    req.on('data', (c) => (body += c))
    req.on('end', () => {
      seen.push({ method: req.method, url: req.url, body: body ? JSON.parse(body) : null })
      res.writeHead(200, { 'content-type': 'application/json' })
      if (req.url === '/status') res.end(JSON.stringify({ connected: true }))
      else if (req.url.startsWith('/instance?')) res.end(JSON.stringify({ instance: '1234@Mon Dec 21 00:00:00 2026' }))
      else if (req.url === '/hook') res.end(JSON.stringify({ context: 'ok-ctx' }))
      else res.end(JSON.stringify({ ok: true }))
    })
  })
  return new Promise((resolve) => {
    srv.listen(0, '127.0.0.1', () => {
      const { port } = srv.address()
      resolve({ srv, url: `http://127.0.0.1:${port}`, seen })
    })
  })
}

test('Windows HTTP 通道：带 Bearer 令牌通信，拒绝非回环地址，daemon 重启换端口与令牌后自动重读恢复', async () => {
  const dir = mkdtempSync(path.join(os.tmpdir(), 'ks-dsh-bridge-'))
  const bridgeFile = path.join(dir, 'daemon.http.json')
  const first = await listenBridge('tok-1')
  const second = await listenBridge('tok-2')
  try {
    // 非回环地址必须拒绝
    writeFileSync(bridgeFile, JSON.stringify({ url: 'http://example.com:7310', token: 'tok-x', pid: 1 }))
    const badClient = new DaemonClient({ platform: 'win32', httpBridgePath: bridgeFile })
    await assert.rejects(badClient.status(), /本机回环地址/)

    // 正常访问 /status、/instance、/hook
    writeFileSync(bridgeFile, JSON.stringify({ url: first.url, token: 'tok-1', pid: 1 }))
    const client = new DaemonClient({ platform: 'win32', httpBridgePath: bridgeFile })
    assert.equal(client.useHttpBridge(), true)
    assert.deepEqual(await client.status(), { connected: true })
    assert.equal(await client.instance(1234), '1234@Mon Dec 21 00:00:00 2026')
    assert.equal(await client.hook({ hook_event_name: 'SessionStart', session_id: 's1' }), 'ok-ctx')
    assert.equal(first.seen.length, 3)

    // 模拟 daemon 重启：旧端口关闭，新端口和新令牌写入 daemon.http.json -> 自动重读恢复
    await new Promise((r) => first.srv.close(r))
    writeFileSync(bridgeFile, JSON.stringify({ url: second.url, token: 'tok-2', pid: 2 }))
    assert.deepEqual(await client.status(), { connected: true })
    assert.equal(second.seen.length, 1)

    // 模拟令牌轮换导致 401 -> 自动重读新令牌并重试
    const third = await listenBridge('tok-3')
    try {
      // client 仍缓存 tok-2，把文件换成 tok-3，同时 second 改成拒绝 tok-2（模拟同端口或令牌过期场景：直接关 second 前先验证 401）
      client._bridge = { origin: third.url, token: 'stale-tok' }
      writeFileSync(bridgeFile, JSON.stringify({ url: third.url, token: 'tok-3', pid: 3 }))
      assert.deepEqual(await client.status(), { connected: true })
      assert.equal(third.seen.length, 1)
    } finally {
      await new Promise((r) => third.srv.close(r))
    }
  } finally {
    await new Promise((r) => first.srv.close(() => r()))
    await new Promise((r) => second.srv.close(() => r()))
    rmSync(dir, { recursive: true, force: true })
  }
})
