import { execFile } from 'node:child_process'
import { mkdir, symlink, writeFile, unlink } from 'node:fs/promises'
import { join } from 'node:path'
import { promisify } from 'node:util'
import semver from 'semver'
import debian from './debian.mjs'
import { InputError } from './packages.mjs'

const run = promisify(execFile)
const tools = {
  python3: [
    '3.13.5',
    'libpython3.13-minimal',
    'python3.13-minimal',
    'libpython3.13-stdlib',
    'libreadline8t64',
  ],
  jq: ['1.7.1', 'jq', 'libjq1', 'libonig5'],
  rg: ['14.1.1', 'ripgrep'],
  zip: ['3.0.0', 'zip'],
  unzip: ['6.0.0', 'unzip'],
}
const builtins = new Map([['node', process.versions.node]])
let probing
export async function inventory() {
  // Never probe a command supplied by a plugin, or use the plugin's PATH.
  probing ??= Promise.all(
    ['ffmpeg', 'ffprobe'].map(async (name) => {
      try {
        const { stdout } = await run('/usr/bin/' + name, ['-version'], { timeout: 3000 })
        const version = semver.coerce(stdout)?.version
        if (version) builtins.set(name, version)
      } catch {
        /* Not provided in this image. */
      }
    }),
  )
  await probing
  return [...new Set([...builtins.keys(), 'ffmpeg', 'ffprobe', ...Object.keys(tools)])].map((name) =>
    systemDep(name, '*'),
  )
}

export function systemDep(name, range) {
  const tool = Object.hasOwn(tools, name) ? tools[name] : undefined
  const version = builtins.get(name) || tool?.[0] || ''
  let status = 'missing'
  if (version && semver.satisfies(version, range)) {
    if (builtins.has(name)) status = 'ready'
    else if (process.platform === 'linux' && debian[process.arch]) status = 'install'
  }
  const detail =
    status !== 'missing' ? '' : version ? '版本或运行平台不兼容' : '运行镜像未提供该工具，当前无法自动安装'
  return { name, kind: 'system', range, version, status, detail }
}

export async function systemRequirements(manifest, files) {
  await inventory()
  const required = new Map([['node', manifest.engines?.node ?? '*']])
  const declared = manifest.pogo?.systemDependencies ?? {}
  if (!declared || typeof declared !== 'object') throw new InputError('请用数组或版本映射声明系统依赖')
  for (const [name, range] of Array.isArray(declared)
    ? declared.map((n) => [n, '*'])
    : Object.entries(declared)) {
    if (typeof name !== 'string' || !/^[a-zA-Z0-9][a-zA-Z0-9_+.-]{0,63}$/.test(name))
      throw new InputError('系统依赖名称无效')
    // engines.node is an independent constraint, even if the tool list also names Node.
    if (name === 'node' && manifest.engines?.node != null) {
      if (range === '*') continue
      if (typeof range !== 'string' || !semver.satisfies(process.versions.node, range))
        throw new InputError('系统依赖要求的 Node 版本与当前运行环境不符')
      continue
    }
    required.set(name, range)
  }
  // Older DSH plugins do not declare external programs. Only recognize literal
  // executable names for known tools. Dynamic command names need a declaration.
  for (const [path, data] of files) {
    if (!/\.[cm]?[jt]s$/i.test(path)) continue
    const calls = /\b(?:execFile|spawn)(?:Sync|Async)?\s*\(\s*['"`](\/usr\/(?:local\/)?bin\/)?([\w.-]+)['"`]/g
    for (const [, absolute, name] of data.toString().matchAll(calls)) {
      if (absolute && Object.hasOwn(tools, name))
        throw new InputError('按需安装的工具请直接使用命令名 ' + name + '，不要指定系统绝对路径')
      if (!required.has(name) && (Object.hasOwn(tools, name) || ['ffmpeg', 'ffprobe'].includes(name)))
        required.set(name, '*')
    }
  }
  if (required.size > 32) throw new InputError('系统依赖数量超限')
  return Array.from(required, ([name, range]) => {
    if (typeof range !== 'string' || range.length > 128 || !semver.validRange(range))
      throw new InputError('系统依赖版本范围无效 ' + name)
    return systemDep(name, range)
  })
}

export function systemArchives(deps) {
  const result = new Map()
  for (const dep of deps) {
    if (dep.kind !== 'system' || dep.status !== 'install') continue
    for (const pkg of tools[dep.name].slice(1)) result.set(pkg, debian[process.arch][pkg])
  }
  return result
}

// Called only after the pinned SHA-256 of every archive has been verified.
// Extract data files as uid 1000. No dpkg registration or maintainer hooks.
export async function unpackSystem(temp, deps, artifacts, signal) {
  const dir = join(temp, 'system')
  const file = join(temp, 'tool.deb')
  const archives = systemArchives(deps)
  if (!archives.size) return false
  await mkdir(dir)
  for (const { sha256 } of archives.values()) {
    await writeFile(file, artifacts.get(sha256), { flag: 'wx', mode: 0o400 })
    try {
      await run('/usr/bin/dpkg-deb', ['-x', file, dir], { signal, timeout: 15000 })
    } catch {
      throw new InputError('无法展开已校验的系统依赖，请检查运行容器')
    }
    await unlink(file)
  }
  if (archives.has('python3.13-minimal')) await symlink('python3.13', join(dir, 'usr/bin/python3'))
  return true
}
