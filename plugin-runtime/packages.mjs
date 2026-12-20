// Resolve a single published package without invoking npm, git or lifecycle
// scripts. Nothing touches disk until the entire archive passes validation.
import { createHash } from 'node:crypto'
import { readFile } from 'node:fs/promises'
import { promisify } from 'node:util'
import { crc32, gunzip } from 'node:zlib'
import { fromBufferPromise } from 'yauzl'
import { extract } from 'tar-stream'
import { parse as parseYaml } from 'yaml'
import semver from 'semver'

export const MiB = 1 << 20
const maxArchive = 20 * MiB
export const maxBundle = 48 * MiB
const maxFiles = 1024
const maxExpanded = 48 * MiB
export const packageName = /^(?:@[a-z0-9][a-z0-9._-]*\/)?[a-z0-9][a-z0-9._-]*$/
export const videoID = 'dsh-video-lens'
export const videoSHA = '2118585b5d8b239ddcd055392a5d0ed675a0321a2e8806a30aa78ef7d8f5ad72'

export class InputError extends Error {}

export function base64(value, max) {
  if (
    typeof value !== 'string' ||
    value.length === 0 ||
    value.length > 4 * Math.ceil(max / 3) ||
    value.length % 4 ||
    !/^[A-Za-z0-9+/]+=*$/.test(value)
  )
    throw new InputError('文件为空、过大或编码无效')
  const bytes = Buffer.from(value, 'base64')
  if (bytes.length > max || bytes.toString('base64') !== value) throw new InputError('文件过大或编码无效')
  return bytes
}

export async function limited(stream, max) {
  const chunks = []
  let size = 0
  for await (const chunk of stream) {
    size += chunk.length
    if (size > max) throw new InputError('数据超过大小限制')
    chunks.push(chunk)
  }
  return Buffer.concat(chunks, size)
}

async function download(url, max, signal) {
  try {
    const res = await fetch(url, {
      redirect: 'error',
      signal: AbortSignal.any([signal, AbortSignal.timeout(30000)]),
      headers: { 'User-Agent': 'pogo-plugin-runtime' },
    })
    if (!res.ok || !res.body || Number(res.headers.get('content-length')) > max) {
      await res.body?.cancel()
      throw new InputError('下载插件失败，请检查来源、版本和包大小')
    }
    return await limited(res.body, max)
  } catch (err) {
    if (err instanceof InputError) throw err
    throw new InputError('无法下载插件，请检查网络或改用 ZIP')
  }
}

export function githubURL(spec) {
  const match = /^https:\/\/github\.com\/([\w.-]+)\/([\w.-]+)\/?(?:#([\w./-]+))?$/.exec(spec)
  if (!match || match.slice(1).some((v) => v?.split('/').some((s) => !s || s.startsWith('.')))) {
    throw new InputError('请输入公开仓库地址 https://github.com/owner/repo ，可在末尾加 #分支 或 #标签')
  }
  return (
    'https://codeload.github.com/' +
    match[1] +
    '/' +
    match[2].replace(/\.git$/, '') +
    '/zip/' +
    (match[3] || 'HEAD')
  )
}

export function npmSpec(spec) {
  const sep = spec.lastIndexOf('@')
  const name = sep > 0 ? spec.slice(0, sep) : spec
  const version = sep > 0 ? spec.slice(sep + 1) : 'latest'
  if (!packageName.test(name) || (version !== 'latest' && semver.valid(version) !== version)) {
    throw new InputError('请输入 npm 包名，可附带明确版本，例如 dsh-video-lens@0.3.2')
  }
  return { name, version }
}

async function npmArchive(spec, signal) {
  const { name, version } = npmSpec(spec)
  const url = 'https://registry.npmjs.org/' + encodeURIComponent(name) + '/' + version
  const meta = JSON.parse(await download(url, 2 * MiB, signal))
  const tarball = new URL(meta.dist.tarball)
  if (
    tarball.origin !== 'https://registry.npmjs.org' ||
    tarball.username ||
    tarball.password ||
    meta.name !== name ||
    (version !== 'latest' && meta.version !== version)
  )
    throw new InputError('npm 包来源或版本不符')
  const bytes = await download(tarball, maxArchive, signal)
  if (meta.dist.integrity !== 'sha512-' + createHash('sha512').update(bytes).digest('base64')) {
    throw new InputError('npm 插件完整性校验失败')
  }
  return { bytes, name, version: meta.version }
}

function validatePath(name) {
  if (
    !name ||
    name.length > 512 ||
    /[\x00-\x1f\x7f\\:]/.test(name) ||
    name.split('/').some((s) => !s || s === '.' || s === '..' || s === 'node_modules' || s === '.git')
  ) {
    throw new InputError('插件路径不合法，不能包含 node_modules、.git 或相对跳转')
  }
}

export async function unpack(bytes, tar, dependency = false) {
  let count = 0,
    total = 0
  const files = new Map()
  function check(name, size) {
    validatePath(name.replace(/\/$/, ''))
    if (
      ++count > (dependency ? 5000 : maxFiles) ||
      !Number.isSafeInteger(size) ||
      size < 0 ||
      (total += size) > maxExpanded
    ) {
      throw new InputError('插件文件数量或解压大小超限')
    }
    if (files.has(name)) throw new InputError('插件文件名重复')
  }

  if (tar) {
    const archive = extract()
    archive.end(await promisify(gunzip)(bytes, { maxOutputLength: maxExpanded + 2 * MiB }))
    for await (const file of archive) {
      const { name, size, type } = file.header
      check(name, size)
      if (type === 'directory') {
        file.resume()
        continue
      }
      if (type !== 'file' || name.endsWith('/')) throw new InputError('插件不能包含链接或特殊文件')
      files.set(name, await limited(file, size))
    }
  } else {
    const zip = await fromBufferPromise(bytes, { strictFileNames: true })
    try {
      for await (const entry of zip.eachEntry()) {
        const name = entry.fileName
        check(name, entry.uncompressedSize)
        const kind = (entry.externalFileAttributes >>> 16) & 0o170000
        if (entry.isEncrypted() || (kind && kind !== 0o100000 && kind !== 0o040000)) {
          throw new InputError('不能使用加密文件、链接或特殊文件')
        }
        if (name.endsWith('/')) continue
        const buf = await limited(await zip.openReadStreamPromise(entry), entry.uncompressedSize)
        if (crc32(buf) !== entry.crc32) throw new InputError('ZIP 文件校验失败')
        if (!name.startsWith('__MACOSX/')) files.set(name, buf)
      }
    } finally {
      zip.close()
    }
  }

  if (files.has('package.json') || (!tar && files.has('pogo-offline.json'))) return files
  const prefix = [...files.keys()].find((k) => /^[^/]+\/package\.json$/.test(k))?.split('/')[0]
  if (!prefix || [...files.keys()].some((k) => !k.startsWith(prefix + '/'))) {
    throw new InputError('请上传包含 package.json 的单个插件包')
  }
  return new Map([...files].map(([path, buf]) => [path.slice(prefix.length + 1), buf]))
}

export function describe(files) {
  const manifest = JSON.parse(files.get('package.json'))
  const { name, version, description, main = 'index.js' } = manifest
  if (
    typeof name !== 'string' ||
    name.length > 214 ||
    !packageName.test(name) ||
    typeof version !== 'string' ||
    version.length > 96 ||
    semver.valid(version) !== version
  )
    throw new InputError('插件名称或版本无效')
  const entry = main.replace(/^\.\//, '')
  validatePath(entry)
  if (!/\.(?:[cm]?js|[cm]?ts)$/.test(entry) || !files.has(entry))
    throw new InputError('缺少可执行的 JS 或 TS 入口，请提供已构建的插件')
  if (manifest.browser || manifest.dsh?.client || manifest.dsh?.profile)
    throw new InputError('仅支持工具插件，不支持界面插件或完整配置集')
  const patch = manifest.dsh?.bundle?.patch
  if (patch) {
    if (typeof patch !== 'string') throw new InputError('暂不支持多层插件包')
    const data = files.get(patch.replace(/^\.\//, ''))
    if (!data || data.length > 64 * 1024) throw new InputError('缺失或过大的 Cordis 清单')
    const rows = parseYaml(data.toString(), { maxAliasCount: 0 })
    const row = rows?.[0]?.insert?.[0]
    if (
      !Array.isArray(rows) ||
      rows.length !== 1 ||
      Object.keys(rows[0]).length !== 1 ||
      !Array.isArray(rows[0].insert) ||
      rows[0].insert.length !== 1 ||
      row?.name !== name ||
      Object.keys(row).some((key) => !['id', 'name', 'config'].includes(key))
    ) {
      throw new InputError('仅支持声明单个同名工具插件的 Cordis 清单，不允许修改宿主或插入其他插件')
    }
    if (row.config && Object.keys(row.config).length)
      throw new InputError('暂不支持在 Cordis 清单中注入配置，请使用插件自身的 Config')
  }
  return {
    id: name,
    version,
    entry,
    description: typeof description === 'string' ? description.slice(0, 2048) : '',
  }
}

export async function acquire({ source, spec = '', zip }, signal) {
  if (typeof spec !== 'string' || spec.length > 512) throw new InputError('无效插件来源')
  let bytes,
    tar = false,
    expected
  switch (source) {
    case 'video':
      bytes = await readFile(new URL('./video.tgz', import.meta.url))
      tar = true
      break
    case 'github':
      bytes = await download(githubURL(spec), maxArchive, signal)
      break
    case 'zip':
      bytes = base64(zip, maxBundle)
      break
    case 'npm':
      expected = await npmArchive(spec, signal)
      bytes = expected.bytes
      tar = true
      break
    default:
      throw new InputError('不支持的插件来源')
  }
  const ref = createHash('sha256').update(bytes).digest('hex')
  if (source === 'video' && ref !== videoSHA) throw new InputError('内置视频插件完整性校验失败')
  try {
    let files = await unpack(bytes, tar)
    let offline
    if (source === 'zip' && files.has('pogo-offline.json')) {
      offline = files
      const inner = files.get('plugin.zip')
      if (!inner || inner.length > maxArchive) throw new InputError('离线包缺少插件或插件超过 20 MiB')
      files = await unpack(inner, false)
    } else if (bytes.length > maxArchive) throw new InputError('普通插件 ZIP 上限为 20 MiB')
    if (files.has('pogo-offline.json')) throw new InputError('不能嵌套离线包')
    const meta = describe(files)
    if (expected && (meta.id !== expected.name || meta.version !== expected.version))
      throw new InputError('npm 包内容与清单不一致')
    return { files, meta: { ...meta, ref }, offline }
  } catch (err) {
    if (err instanceof InputError) throw err
    throw new InputError('无法解析插件包，请检查压缩格式和插件清单')
  }
}
