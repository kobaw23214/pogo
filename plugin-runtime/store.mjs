import { mkdir, mkdtemp, readFile, rename, rm, writeFile } from 'node:fs/promises'
import { dirname, join } from 'node:path'
import { acquire, base64, InputError, MiB, videoID } from './packages.mjs'
import { prepareConfig, redact } from './network.mjs'
import { legacySource, prepare } from './dependencies.mjs'
import { digest, sdk } from './npm-deps.mjs'
import { inventory, systemDep, unpackSystem } from './system-tools.mjs'
import { sandbox } from './sandbox.mjs'

function record(value) {
  return value !== null && typeof value === 'object' && !Array.isArray(value)
}

function checkedCatalog(result) {
  const { fields, tools } = result
  if (
    !Array.isArray(fields) ||
    fields.length > 80 ||
    !Array.isArray(tools) ||
    !tools.length ||
    tools.length > 64
  ) {
    throw new InputError('插件没有可用工具或超出工具、配置数量上限')
  }
  const names = new Set()
  function claim(name) {
    if (
      typeof name !== 'string' ||
      !/^[a-zA-Z0-9_.-]{1,128}$/.test(name) ||
      names.has(name) ||
      Object.hasOwn(Object.prototype, name) ||
      name === 'prototype'
    )
      throw new InputError('工具或字段名称重复或无效')
    names.add(name)
  }
  const cleanFields = fields.map((field) => {
    claim(field.name)
    if (!['string', 'secret', 'number', 'boolean'].includes(field.type))
      throw new InputError('插件配置类型不支持')
    const data = {
      name: field.name,
      type: field.type,
      label: String(field.label || field.name).slice(0, 128),
      required: field.required === true,
    }
    if (typeof field.default === field.type) {
      if (
        field.type === 'string' &&
        (Buffer.byteLength(field.default) > 8192 || field.default.includes('\0'))
      ) {
        throw new InputError('插件默认配置过长或包含无效字符')
      }
      data.default = field.default
    }
    return data
  })
  names.clear()
  const cleanTools = tools.map((tool) => {
    claim(tool.name)
    if (!record(tool.inputSchema) || tool.inputSchema.type !== 'object')
      throw new InputError('工具参数需要是对象')
    return {
      name: tool.name,
      description: String(tool.description || tool.name).slice(0, 2048),
      inputSchema: tool.inputSchema,
    }
  })
  return { fields: cleanFields, tools: cleanTools }
}

export class Store {
  constructor(root) {
    this.root = root
  }
  location(ref) {
    if (typeof ref !== 'string' || !/^[a-f0-9]{64}$/.test(ref)) throw new InputError('插件版本标识无效')
    return join(this.root, ref)
  }

  async inspect(request, signal) {
    if (request.source !== 'zip') throw new InputError('请选择 ZIP')
    const input = await acquire(request, signal)
    const { dependencies } = await prepare(input, request, signal, true)
    return { id: input.meta.id, version: input.meta.version, offline: !!input.offline, dependencies }
  }

  async dependencies({ plugins }, signal) {
    if (!Array.isArray(plugins) || plugins.length > 100) throw new InputError('无效插件清单')
    const results = []
    const system = await inventory()
    for (const { ref, id, version } of plugins) {
      signal.throwIfAborted()
      try {
        const dir = this.location(ref)
        const meta = JSON.parse(await readFile(join(dir, 'manifest.json')))
        if (meta.id !== id) throw new InputError('插件标识不符')
        const dependencies =
          meta.dependencies?.map((dep) => {
            if (dep.kind === 'sdk') return sdk(dep.name, dep.range)
            if (dep.kind === 'system' && dep.status === 'ready') return systemDep(dep.name, dep.range)
            return { ...dep, status: 'ready' }
          }) ??
          (await prepare({ files: await legacySource(join(dir, 'pkg')) }, {}, signal, true)).dependencies
        results.push({ id, version: meta.version, dependencies })
      } catch {
        results.push({ id, version, dependencies: [], error: '无法读取依赖，请检查运行容器中的插件文件' })
      }
    }
    return { plugins: results, system }
  }

  async export({ ref }, signal) {
    const dir = this.location(ref)
    const meta = JSON.parse(await readFile(join(dir, 'manifest.json')))
    const bytes = meta.bundle
      ? await readFile(join(dir, 'bundle.zip'))
      : (await prepare({ files: await legacySource(join(dir, 'pkg')) }, { registry: 'offline' }, signal))
          .bundle
    if (meta.bundle && digest(bytes) !== meta.bundle) throw new InputError('离线包摘要不符，请重新安装')
    return { zip: bytes.toString('base64') }
  }

  async install(request, signal) {
    const input = await acquire(request, signal)
    const { files, meta } = input
    const { dependencies, bundle, modules, artifacts } = await prepare(input, request, signal)
    const bundleHash = digest(bundle)
    meta.ref = bundleHash
    const dest = this.location(meta.ref)
    const temp = await mkdtemp(join(this.root, '.install-'))
    try {
      const pkg = join(temp, 'pkg')
      for (const [path, bytes] of [...files, ...modules]) {
        signal.throwIfAborted()
        const target = join(pkg, path)
        await mkdir(dirname(target), { recursive: true })
        await writeFile(target, bytes, { flag: 'wx', mode: 0o400 })
      }
      await writeFile(join(temp, 'bundle.zip'), bundle, { mode: 0o400 })
      const system = await unpackSystem(temp, dependencies, artifacts, signal)
      const catalog = await sandbox({
        system: system ? join(temp, 'system') : undefined,
        pkg,
        request: { id: meta.id, entry: meta.entry, inspect: true },
        signal,
      })
      const manifest = { ...meta, ...checkedCatalog(catalog) }
      const stored = { ...manifest, system, bundle: bundleHash, dependencies }
      await writeFile(join(temp, 'manifest.json'), JSON.stringify(stored), { mode: 0o400 })
      signal.throwIfAborted()
      try {
        await rename(temp, dest)
      } catch (err) {
        if (err.code !== 'ENOTEMPTY' && err.code !== 'EEXIST') throw err
      }
      const { id, ref, description, version, fields, tools } = JSON.parse(
        await readFile(join(dest, 'manifest.json'), 'utf8'),
      )
      return { id, ref, description, version, fields, tools }
    } finally {
      await rm(temp, { recursive: true, force: true })
    }
  }

  async call({ ref, tool, args = {}, config = {}, hosts = [], file }, signal) {
    config ??= {}
    hosts ??= []
    const dir = this.location(ref)
    const meta = JSON.parse(await readFile(join(dir, 'manifest.json'), 'utf8'))
    if (!meta.tools.some((t) => t.name === tool)) throw new InputError('该版本没有指定工具')
    if (
      !record(args) ||
      !record(config) ||
      !Array.isArray(hosts) ||
      hosts.length > 64 ||
      hosts.some((h) => typeof h !== 'string' || h.length > 255)
    )
      throw new InputError('插件调用参数无效')
    if (meta.id === videoID && !file) {
      throw new InputError('请先选择可访问的视频文件')
    }
    const { safe, secrets } = prepareConfig(meta, config)
    const work = await mkdtemp('/tmp/pogo-call-')
    try {
      let input
      if (file) {
        input = join(work, 'input')
        await writeFile(input, base64(file.data, 25 * MiB), { mode: 0o400 })
        // Avoid disclosing the original filename or permitting user paths.
        // A bounded suffix still lets readers select the correct file format.
        const ext = String(file.name).match(/\.[a-zA-Z0-9]{1,12}$/)?.[0] ?? ''
        args = { ...args, path: '/input/file' + ext }
      }
      const request = { id: meta.id, entry: meta.entry, tool, config: safe, args }
      const result = await sandbox({
        pkg: join(dir, 'pkg'),
        system: meta.system ? join(dir, 'system') : undefined,
        file: input,
        request,
        hosts,
        secrets,
        signal,
      })
      if (typeof result.text !== 'string') throw new InputError('工具未返回文本')
      return { text: redact(result.text, secrets), isError: result.isError === true }
    } finally {
      await rm(work, { recursive: true, force: true })
    }
  }

  async remove({ ref }) {
    await rm(this.location(ref), { recursive: true, force: true })
    return { ok: true }
  }
}
