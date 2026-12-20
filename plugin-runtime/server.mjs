import http from 'node:http'
import { chmod, readdir, rm } from 'node:fs/promises'
import { InputError, limited, MiB } from './packages.mjs'
import { Store } from './store.mjs'
import runtime from './package.json' with { type: 'json' }

const socket = '/run/pogo-plugins/runtime.sock'
const root = '/var/lib/pogo-plugins'
const store = new Store(root)
const routes = {
  '/inspect': (body, signal) => store.inspect(body, signal),
  '/dependencies': (body, signal) => store.dependencies(body, signal),
  '/export': (body, signal) => store.export(body, signal),
  '/install': (body, signal) => store.install(body, signal),
  '/call': (body, signal) => store.call(body, signal),
  '/remove': (body) => store.remove(body),
}
let active = 0
let packaging = false
const server = http.createServer(async (request, response) => {
  function reply(status, data) {
    if (response.destroyed) return
    response.writeHead(status, { 'content-type': 'application/json', 'cache-control': 'no-store' })
    response.end(JSON.stringify(data))
  }
  const { url, method } = request
  if (url === '/health' && method === 'GET') return reply(200, { version: runtime.version })
  if (method !== 'POST' || !Object.hasOwn(routes, url)) return reply(404, { error: '接口不存在' })
  if (active >= 4) return reply(429, { error: '插件执行繁忙，请稍后重试' })
  const heavy = url === '/inspect' || url === '/install' || url === '/export'
  if (heavy && packaging) return reply(429, { error: '正在处理其他插件包，请稍后重试' })
  if (heavy) packaging = true
  active++
  const stop = new AbortController()
  response.on('close', () => stop.abort())
  try {
    const bytes = await limited(
      request,
      url === '/call' ? 36 * MiB : url === '/install' || url === '/inspect' ? 65 * MiB : MiB,
    )
    const body = JSON.parse(bytes)
    if (!body || typeof body !== 'object' || Array.isArray(body)) throw new InputError('请求参数无效')
    reply(200, await routes[url](body, stop.signal))
  } catch (err) {
    if (err instanceof InputError) reply(400, { error: err.message })
    else if (err instanceof SyntaxError) reply(400, { error: 'JSON 数据无效' })
    else if (err.code === 'ENOENT') reply(404, { error: '插件版本或运行文件不存在，请重新安装' })
    else reply(500, { error: '插件处理失败，请检查插件兼容性和容器运行环境' })
  } finally {
    if (heavy) packaging = false
    active--
  }
})
process.umask(0o077)
for (const name of await readdir(root)) {
  if (/^\.install-[a-zA-Z0-9]+$/.test(name)) await rm(root + '/' + name, { recursive: true, force: true })
}
await rm(socket, { force: true })
server.requestTimeout = 30000
server.listen(socket, async () => {
  await chmod(socket, 0o600)
})
