// Fetch data only from known registries. No package-manager config, git,
// lifecycle scripts, dependency-provided URLs or source builds are evaluated.
import { createHash } from 'node:crypto'
import semver from 'semver'
import { InputError, limited, MiB, packageName, unpack } from './packages.mjs'
import runtime from './package.json' with { type: 'json' }

const registries = { npm: 'https://registry.npmjs.org', npmmirror: 'https://registry.npmmirror.com' }
const mirrorCDN = 'https://cdn.npmmirror.com'
export const digest = (bytes) => createHash('sha256').update(bytes).digest('hex')

export async function fetchData(url, signal, name, max = 16 * MiB, metadata = false) {
  const options = {
    redirect: 'manual',
    signal: AbortSignal.any([signal, AbortSignal.timeout(30000)]),
    headers: metadata ? { accept: 'application/vnd.npm.install-v1+json' } : {},
  }
  try {
    let res = await fetch(url, options)
    if (res.status >= 300 && res.status < 400 && url.startsWith(registries.npmmirror + '/')) {
      await res.body?.cancel()
      const next = new URL(res.headers.get('location'), url)
      if (
        next.origin !== mirrorCDN ||
        next.username ||
        next.password ||
        !next.pathname.startsWith('/packages/')
      )
        throw new InputError('依赖下载地址不受支持 ' + name)
      res = await fetch(next, options)
    }
    if (!res.ok || !res.body || Number(res.headers.get('content-length')) > max) {
      await res.body?.cancel()
      throw new InputError('下载依赖失败或超出限制 ' + name + ' (HTTP ' + res.status + ')，可改用离线包')
    }
    return await limited(res.body, max)
  } catch (err) {
    if (err instanceof InputError) throw err
    throw new InputError('无法下载依赖 ' + name + '，请检查网络或改用离线包')
  }
}

export function sdk(name, range) {
  const version = runtime.dependencies[name] ?? ''
  const ok = version && semver.satisfies(version, range, { includePrerelease: true })
  return {
    name,
    kind: 'sdk',
    range,
    version,
    status: ok ? 'ready' : 'missing',
    detail: ok ? '' : '运行时 SDK 缺失或版本不兼容',
  }
}

function supports(spec, actual) {
  if (spec == null) return true
  const selectors = Array.isArray(spec) ? spec : [spec]
  return (
    selectors.every((s) => typeof s === 'string' && s !== '!' + actual) &&
    (selectors.includes(actual) || selectors.every((s) => s.startsWith('!')))
  )
}

export function requirements(manifest) {
  if (!supports(manifest.os, process.platform) || !supports(manifest.cpu, process.arch))
    throw new InputError('包不兼容当前运行平台 ' + process.platform + '/' + process.arch)
  const deps = new Map()
  for (const [key, values] of [
    ['peerDependencies', manifest.peerDependencies],
    ['dependencies', manifest.dependencies],
  ]) {
    if (values == null) continue
    if (typeof values !== 'object' || Array.isArray(values)) throw new InputError('依赖声明无效')
    for (const [name, range] of Object.entries(values)) {
      if (
        name.length > 214 ||
        !packageName.test(name) ||
        name.split('/').includes('node_modules') ||
        typeof range !== 'string' ||
        range.length > 256 ||
        (!semver.validRange(range) && range !== 'latest')
      )
        throw new InputError('仅支持 npm 包名和语义版本范围 ' + name.slice(0, 120))
      if (name.startsWith('@deepseek-ai/')) deps.set(name, sdk(name, range))
      else if (key !== 'peerDependencies' || !manifest.peerDependenciesMeta?.[name]?.optional)
        deps.set(name, { name, kind: 'npm', range, version: '', status: 'download' })
      if (deps.size > 128) throw new InputError('单个包声明的依赖数量超过 128')
    }
  }
  return [...deps.values()]
}

const satisfies = (version, range) => semver.satisfies(version, range === 'latest' ? '*' : range)

async function online(dep, registry, signal) {
  const { name, range } = dep
  if (!Object.hasOwn(registries, registry)) throw new InputError('离线安装缺少依赖 ' + name)
  const base = registries[registry]
  const doc = JSON.parse(await fetchData(base + '/' + name.replace('/', '%2f'), signal, name, 12 * MiB, true))
  const version =
    range === 'latest'
      ? doc['dist-tags']?.latest
      : semver.maxSatisfying(Object.keys(doc.versions ?? {}), range)
  const info = doc.versions?.[version]
  if (
    !info ||
    !version ||
    doc.name !== name ||
    semver.valid(version) !== version ||
    !satisfies(version, range)
  )
    throw new InputError('找不到兼容的 npm 版本 ' + name + '@' + range)
  const integrity = info.dist?.integrity
  if (typeof integrity !== 'string' || !integrity.startsWith('sha512-'))
    throw new InputError('npm 来源未提供 SHA-512 ' + name)
  const url = base + '/' + name + '/-/' + name.split('/').at(-1) + '-' + version + '.tgz'
  const bytes = await fetchData(url, signal, name)
  if ('sha512-' + createHash('sha512').update(bytes).digest('base64') !== integrity)
    throw new InputError('npm 依赖完整性校验失败 ' + name)
  return { version, bytes }
}

async function openPackage(name, version, bytes) {
  try {
    const files = await unpack(bytes, true, true)
    const manifest = JSON.parse(files.get('package.json'))
    if (
      manifest.name !== name ||
      manifest.version !== version ||
      files.has('binding.gyp') ||
      [...files.keys()].some((k) => k.endsWith('.node'))
    )
      throw new InputError('依赖名称或版本不符，或包含原生扩展 ' + name)
    if (manifest.engines?.node && !semver.satisfies(process.versions.node, manifest.engines.node))
      throw new InputError('依赖需要其他 Node 版本 ' + name)
    return { files, manifest }
  } catch (err) {
    if (err instanceof InputError) throw err
    throw new InputError('无法解析依赖包 ' + name)
  }
}

// Place compatible versions once at the root, nesting conflicts according
// to Node resolution. Replay the same graph from the tarballs when offline.
export async function resolveNpm(deps, { registry, signal, locked, artifacts, add }) {
  const queue = [{ dirs: [''], deps, peers: {} }]
  const locations = new Map()
  const selected = new Map()
  const npm = [],
    files = new Map(),
    inventory = new Map()
  let size = 0
  for (const item of queue) {
    for (const dep of item.deps) {
      signal.throwIfAborted()
      const { name, range } = dep
      if (dep.kind === 'system') continue
      if (dep.kind === 'sdk') {
        if (dep.status === 'missing') throw new InputError('运行时 SDK 不兼容 ' + name)
        inventory.set(name, dep)
        continue
      }
      const candidates = item.dirs.map((dir) => dir + 'node_modules/' + name + '/')
      const nearest = candidates.find((path) => locations.has(path))
      if (nearest && satisfies(locations.get(nearest), range)) continue
      if (nearest && Object.hasOwn(item.peers, name)) throw new InputError('必需的 peer 依赖版本冲突 ' + name)
      const path = nearest ? candidates[0] : candidates.at(-1)
      if (locations.has(path) || locations.size >= 128 || item.dirs.length > 12 || path.length > 1600)
        throw new InputError('npm 依赖冲突或超过 128 个包、12 层限制 ' + name)
      const key = name + '@' + range
      let choice = selected.get(key)
      if (!choice) {
        if (locked) {
          const pin = locked[npm.length]
          if (
            !pin ||
            pin.name !== name ||
            pin.range !== range ||
            typeof pin.version !== 'string' ||
            semver.valid(pin.version) !== pin.version ||
            !satisfies(pin.version, range) ||
            !artifacts.has(pin.sha256)
          )
            throw new InputError('离线依赖缺失或版本不符 ' + name)
          choice = { version: pin.version, bytes: artifacts.get(pin.sha256) }
        } else choice = await online(dep, registry, signal)
        selected.set(key, choice)
        const sha256 = add(choice.bytes)
        npm.push({ name, range, version: choice.version, sha256 })
      }
      const { version, bytes } = choice
      const pkg = await openPackage(name, version, bytes)
      locations.set(path, version)
      inventory.set(name + '@' + version, { ...dep, version, status: 'bundled' })
      for (const [relative, data] of pkg.files) {
        if (files.size >= 16000 || (size += data.length) > 96 * MiB)
          throw new InputError('依赖展开后超过 96 MiB 或 16000 个文件')
        files.set(path + relative, data)
      }
      queue.push({
        dirs: [path, ...(nearest ? item.dirs : [''])],
        deps: requirements(pkg.manifest),
        peers: pkg.manifest.peerDependencies ?? {},
      })
    }
  }
  if (locked && locked.length !== npm.length) throw new InputError('离线包包含未引用的依赖记录')
  return { npm, files, inventory: [...inventory.values()] }
}
