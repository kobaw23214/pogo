import { readFile, readdir } from 'node:fs/promises'
import { join } from 'node:path'
import { archive } from './archive.mjs'
import { InputError, maxBundle, MiB } from './packages.mjs'
import { digest, fetchData, requirements, resolveNpm } from './npm-deps.mjs'
import { systemArchives, systemRequirements } from './system-tools.mjs'

const format = 'pogo-dsh/1'
const lockFile = 'pogo-offline.json'

function loadLock(offline) {
  const buf = offline.get(lockFile)
  if (!buf || buf.length > 128 * 1024) throw new InputError('离线清单缺失或过大')
  const lock = JSON.parse(buf)
  if (
    lock?.format !== format ||
    lock.plugin !== digest(offline.get('plugin.zip')) ||
    !Array.isArray(lock.npm) ||
    lock.npm.length > 128 ||
    !Array.isArray(lock.system)
  )
    throw new InputError('离线包格式不支持或插件摘要不符')
  if (lock.system.length && lock.platform !== process.platform + '/' + process.arch)
    throw new InputError('系统依赖与运行容器架构不符，请在相同平台导出')
  const artifacts = new Map()
  for (const [path, bytes] of offline) {
    if (path === lockFile || path === 'plugin.zip') continue
    const hash = digest(bytes)
    if (path !== 'artifacts/' + hash) throw new InputError('离线包包含未知文件或依赖摘要不符')
    artifacts.set(hash, bytes)
  }
  return { lock, artifacts }
}

async function makeBundle(plugin, npm, system, artifacts) {
  if (plugin.length > 20 * MiB) throw new InputError('离线包内插件超过 20 MiB')
  const lock = {
    format,
    plugin: digest(plugin),
    npm,
    system,
    platform: system.length ? process.platform + '/' + process.arch : 'any',
  }
  const files = new Map([
    ['plugin.zip', plugin],
    [lockFile, Buffer.from(JSON.stringify(lock))],
  ])
  for (const [hash, data] of artifacts) files.set('artifacts/' + hash, data)
  const bundle = await archive(files)
  if (bundle.length > maxBundle) throw new InputError('完整离线包超过 48 MiB，请精简依赖')
  return bundle
}

// An offline envelope forces replay even if a client submits an online registry.
// Preview performs no downloads, unpacking to disk or plugin execution.
export async function prepare({ files, offline }, request, signal, preview = false) {
  const { lock, artifacts } = offline ? loadLock(offline) : { artifacts: new Map() }
  const manifest = JSON.parse(files.get('package.json'))
  const deps = [...(await systemRequirements(manifest, files)), ...requirements(manifest)]
  const unsupported = deps.find((d) => d.status === 'missing')
  if (preview && (!offline || unsupported)) return { dependencies: deps }
  if (unsupported) throw new InputError(unsupported.name + ' ' + unsupported.detail)
  const system = systemArchives(deps)
  if (system.size && !preview && request.install_system !== true)
    throw new InputError('请管理员先确认安装系统依赖')
  const registry = offline ? 'offline' : request.registry || 'npm'
  if (!['npm', 'npmmirror', 'offline'].includes(registry)) throw new InputError('未知依赖来源')
  const pins = Array.from(system.values(), (item) => item.sha256)
  if (lock && JSON.stringify(pins) !== JSON.stringify(lock.system))
    throw new InputError('离线系统包与当前运行容器的工具清单不一致，请重新导出')
  const used = new Map()
  let total = 0
  function add(bytes) {
    const hash = digest(bytes)
    if (!used.has(hash) && (total += bytes.length) > maxBundle) throw new InputError('依赖压缩后超过 48 MiB')
    used.set(hash, bytes)
    return hash
  }
  const resolved = await resolveNpm(deps, { signal, registry, locked: lock?.npm, artifacts, add })
  for (const [pkg, { file, sha256 }] of system) {
    let bytes = artifacts.get(sha256)
    if (!bytes && registry === 'offline') throw new InputError('离线安装缺少系统依赖 ' + pkg)
    if (!bytes) bytes = await fetchData('https://deb.debian.org/debian/' + file, signal, pkg)
    if (add(bytes) !== sha256) throw new InputError('系统依赖校验失败 ' + pkg)
  }
  if (offline && used.size !== artifacts.size) throw new InputError('离线包包含未引用文件')
  const dependencies = [...deps.filter((d) => d.kind === 'system'), ...resolved.inventory]
  if (preview) return { dependencies }
  const plugin = offline?.get('plugin.zip') ?? (await archive(files, true))
  const bundle = await makeBundle(plugin, resolved.npm, pins, used)
  return { dependencies, bundle, modules: resolved.files, artifacts: used }
}

// Read only regular files from the pre-0.2 plugin subtree. Never include
// configuration, grants, logs, the runtime manifest or other installed plugins.
export async function legacySource(pkg) {
  const files = new Map()
  let size = 0
  async function visit(prefix) {
    for (const item of await readdir(join(pkg, prefix), { withFileTypes: true })) {
      const relative = prefix + item.name
      if (item.isDirectory() && item.name !== 'node_modules') {
        await visit(relative + '/')
      } else if (item.isFile()) {
        const bytes = await readFile(join(pkg, relative))
        if ((size += bytes.length) > 48 * MiB || files.size >= 1024) throw new InputError('插件内容超出限制')
        files.set(relative, bytes)
      } else throw new InputError('已安装插件包含不支持的文件，请重新安装')
    }
  }
  await visit('')
  return files
}
