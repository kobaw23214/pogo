import { execFile, spawn } from 'node:child_process'
import { setTimeout as delay } from 'node:timers/promises'
import { promisify } from 'node:util'
import { InputError, MiB } from './packages.mjs'
import { relay, redact } from './network.mjs'

// Restricted to the Linux runtime image. In particular, do not fall back to
// evaluating the plugin in the service process if bubblewrap fails.
function sandboxArgs(pkg, file, inputPath, system, procMount) {
  const args = [
    '--unshare-all',
    '--new-session',
    '--die-with-parent',
    '--cap-drop',
    'ALL',
    '--clearenv',
    '--setenv',
    'PATH',
    (system ? '/opt/tools/usr/bin:' : '') + '/usr/local/bin:/usr/bin:/bin',
    '--setenv',
    'HOME',
    '/tmp',
    '--setenv',
    'LANG',
    'C.UTF-8',
    '--ro-bind',
    '/usr',
    '/usr',
    '--symlink',
    'usr/bin',
    '/bin',
    '--symlink',
    'usr/lib',
    '/lib',
    '--ro-bind-try',
    '/lib64',
    '/lib64',
    '--ro-bind',
    '/etc/ld.so.cache',
    '/etc/ld.so.cache',
    '--ro-bind',
    '/etc/alternatives',
    '/etc/alternatives',
    ...procMount,
    '--dev',
    '/dev',
    '--size',
    String(192 * MiB),
    '--tmpfs',
    '/tmp',
    '--ro-bind',
    '/app/node_modules',
    '/app/node_modules',
    '--ro-bind',
    '/app/worker.mjs',
    '/app/worker.mjs',
    '--ro-bind',
    pkg,
    '/app/plugin',
  ]
  if (system) {
    const arch = process.arch === 'arm64' ? 'aarch64' : 'x86_64'
    args.push(
      '--ro-bind',
      system,
      '/opt/tools',
      '--setenv',
      'LD_LIBRARY_PATH',
      '/opt/tools/usr/lib/' + arch + '-linux-gnu',
      '--setenv',
      'PYTHONDONTWRITEBYTECODE',
      '1',
    )
  }
  if (file) {
    if (!/^\/input\/file(?:\.[a-zA-Z0-9]{1,12})?$/.test(inputPath)) throw new InputError('插件输入路径无效')
    args.push('--ro-bind', file, inputPath)
  }
  return [...args, '--chdir', '/app/plugin', '--', '/usr/local/bin/node', '--max-old-space-size=192']
}

const bwrap = '/usr/bin/bwrap'
const env = { PATH: '/usr/bin:/bin' }
const exec = promisify(execFile)
const privateProc = ['--proc', '/proc']
const emptyProc = ['--tmpfs', '/proc', '--remount-ro', '/proc']
let verifiedProc

function failure(code, signal) {
  if (code == null && !signal) return '插件进程提前关闭输出，未返回结果'
  if (code === 'ENOENT') return '插件沙箱缺少 bwrap，请核对插件运行时镜像'
  if (code === 'EACCES' || code === 'EPERM') return '无法启动 bwrap，请核对插件容器执行权限'
  if (code === 'EAGAIN' || code === 'ENOMEM') return '无法创建插件进程，请检查容器进程数和内存上限'
  if (signal === 'SIGKILL' || code === 137) return '插件进程被强制终止，请检查容器内存和 OOM 记录'
  if (signal === 'SIGILL' || code === 132) return '插件进程遇到非法指令，请检查镜像与 CPU 的兼容性'
  return '插件进程未返回结果，请检查插件兼容性和容器限制（' + (signal || '退出码 ' + code) + '）'
}

// Only probe with the image's own Node and modules. Never use plugin stderr to
// choose a mount or retry a plugin call, and never expose the outer /proc.
async function probe(mount, signal) {
  const args = sandboxArgs('/app/node_modules', null, null, null, mount)
  const check =
    mount === privateProc
      ? "require('node:fs').statSync('/proc/self/status')"
      : `
      const fs = require('node:fs')
      if (fs.readdirSync('/proc').length) process.exit(1)
      try {
        fs.accessSync('/proc', fs.constants.W_OK)
        process.exit(1)
      } catch (err) {
        if (err.code !== 'EROFS' && err.code !== 'EACCES') throw err
      }
    `
  await exec(bwrap, [...args, '-e', check], {
    env,
    signal,
    timeout: 5000,
    killSignal: 'SIGKILL',
    maxBuffer: 8192,
  })
}

export async function selectProcMount(signal, run = probe) {
  try {
    await run(privateProc, signal)
    return privateProc
  } catch (err) {
    if (signal.aborted || err.killed) throw new InputError('插件沙箱自检已取消或超时')
    const reason = String(err.stderr || '')
    if (/^bwrap: .*namespace/im.test(reason))
      throw new InputError('插件沙箱无法创建命名空间，请检查宿主机用户命名空间限制和插件容器 seccomp 配置')
    if (!/^bwrap: .*mount proc on \/proc:/im.test(reason))
      throw new InputError('插件沙箱自检失败。' + failure(err.code, err.signal))
  }
  try {
    await run(emptyProc, signal)
    return emptyProc
  } catch (err) {
    if (signal.aborted || err.killed) throw new InputError('插件沙箱自检已取消或超时')
    throw new InputError('插件沙箱无法挂载私有 /proc，且只读空目录自检失败，请检查容器挂载策略')
  }
}

async function* frames(stream) {
  let chunks = [],
    size = 0,
    total = 0
  for await (let block of stream) {
    total += block.length
    if (total > 64 * MiB) throw new InputError('插件通信量超限')
    while (block.length) {
      const pos = block.indexOf(10)
      const part = pos < 0 ? block : block.subarray(0, pos)
      size += part.length
      if (size > 33 * MiB) throw new InputError('插件输出超限')
      chunks.push(part)
      if (pos < 0) break
      const line = Buffer.concat(chunks, size)
      size = 0
      chunks = []
      block = block.subarray(pos + 1)
      yield JSON.parse(line)
    }
  }
}

export async function sandbox({ pkg, file, system, request, hosts = [], secrets = [], signal }) {
  const timeout = request.inspect ? 15000 : 300000
  const controller = new AbortController()
  const stop = AbortSignal.any([controller.signal, signal, AbortSignal.timeout(timeout)])
  stop.throwIfAborted()
  verifiedProc ??= await selectProcMount(stop)
  stop.throwIfAborted()
  const args = sandboxArgs(pkg, file, request.args?.path, system, verifiedProc)
  const proc = spawn(bwrap, [...args, '/app/worker.mjs'], {
    stdio: ['pipe', 'pipe', 'ignore'],
    env,
    signal: stop,
    killSignal: 'SIGKILL',
  })
  let spawnError
  proc.on('error', (err) => {
    spawnError = err.code
  })
  proc.stdin.on('error', () => {})
  const closed = new Promise((resolve) => proc.once('close', resolve))
  const send = (data) => proc.stdin.write(JSON.stringify(data) + '\n')
  let exchanges = 0
  try {
    send({ ...request, timeout })
    for await (const msg of frames(proc.stdout)) {
      if (msg.fetch) {
        if (++exchanges > 16) throw new InputError('插件单次请求数超限')
        if (request.inspect) throw new InputError('安装时不允许联网')
        try {
          send(await relay(msg.fetch, hosts, secrets, stop))
        } catch (err) {
          send({ error: err instanceof InputError ? err.message : '访问上游服务失败' })
        }
      } else if (typeof msg.error === 'string') {
        throw new InputError(redact(msg.error.slice(0, 400), secrets))
      } else if (msg.result) {
        if (Buffer.byteLength(JSON.stringify(msg.result)) > MiB) throw new InputError('插件结果超过限制')
        return msg.result
      } else throw new InputError('插件返回格式不正确')
    }
    // Give bwrap a chance to report its exit status. A worker can close stdout
    // without exiting, so do not wait the entire call timeout for it.
    await Promise.race([closed, delay(150, null, { ref: false })])
    throw new InputError(
      stop.aborted ? '插件已取消或超时' : failure(spawnError ?? proc.exitCode, proc.signalCode),
    )
  } finally {
    controller.abort()
    proc.stdin.destroy()
    await closed
  }
}
