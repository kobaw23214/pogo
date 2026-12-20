import { strict as assert } from 'node:assert'
import { test } from 'node:test'
import { createHash } from 'node:crypto'
import { gzipSync } from 'node:zlib'
import { mkdir, mkdtemp, rm, writeFile } from 'node:fs/promises'
import { tmpdir } from 'node:os'
import { join } from 'node:path'
import { pack } from 'tar-stream'
import { zip } from './zip.mjs'
import { acquire, limited, MiB, unpack } from '../packages.mjs'
import { prepare } from '../dependencies.mjs'
import { Store } from '../store.mjs'
import { archive } from '../archive.mjs'
import { digest } from '../npm-deps.mjs'

const signal = new AbortController().signal
const store = new Store('/unused')
function source(extra, js = '') {
  const manifest = { name: 'test-demo', version: '1.0.0', ...extra }
  return {
    source: 'zip',
    zip: zip([
      ['package.json', JSON.stringify(manifest)],
      ['index.js', js],
      ['文档.md', '测试'],
    ]),
  }
}
function prep(request) {
  return acquire(request, signal).then((pkg) => prepare(pkg, request, signal))
}
async function tar(name, version, dependencies, extra = {}) {
  const t = pack()
  const data = limited(t, MiB)
  t.entry({ name: 'package/package.json' }, JSON.stringify({ name, version, dependencies, ...extra }))
  t.entry({ name: 'package/index.js' }, 'module.exports = ' + JSON.stringify(version))
  t.finalize()
  return gzipSync(await data)
}
function mockRegistry(t, packages) {
  const calls = []
  t.mock.method(globalThis, 'fetch', async (url) => {
    calls.push(url)
    assert.equal(new URL(url).origin, 'https://registry.npmjs.org')
    const path = decodeURIComponent(new URL(url).pathname.slice(1))
    const [name, archive] = path.split('/-/')
    const versions = {}
    for (const [version, bytes] of Object.entries(packages[name])) {
      if (archive === name.split('/').at(-1) + '-' + version + '.tgz') return new Response(bytes)
      const integrity = 'sha512-' + createHash('sha512').update(bytes).digest('base64')
      versions[version] = { dist: { integrity, tarball: 'https://ignored.invalid/test.tgz' } }
    }
    return Response.json({ name, versions })
  })
  return calls
}

test('inspection never executes or downloads, supports SDK and legacy commands', async (t) => {
  const calls = mockRegistry(t, {})
  const req = source(
    {
      dependencies: { foo: '^1', '@deepseek-ai/dsh-tools': '>=0.1.0-rc.7' },
      pogo: { systemDependencies: ['unrecognized'] },
    },
    "execFileAsync(\n 'ffprobe', ['-v']); spawn('ffmpeg', [])",
  )
  const info = await store.inspect(req, signal)
  assert(!info.offline)
  assert.deepEqual(
    info.dependencies.map((d) => d.name),
    ['node', 'unrecognized', 'ffprobe', 'ffmpeg', 'foo', '@deepseek-ai/dsh-tools'],
  )
  assert.equal(info.dependencies[1].status, 'missing')
  assert.equal(info.dependencies[4].status, 'download')
  assert.equal(info.dependencies[5].status, 'ready')
  await assert.rejects(prep(req), /unrecognized/)
  await assert.rejects(
    prep(source({ engines: { node: '>=1000' }, pogo: { systemDependencies: ['node'] } })),
    /node/,
  )
  await assert.rejects(prep(source({}, "execFileSync('/usr/bin/python3', [])")), /绝对路径/)
  await assert.rejects(prep(source({ dependencies: { '@deepseek-ai/dsh-tools': '99.x' } })), /SDK/)
  await assert.rejects(prep({ ...source({ dependencies: { foo: '^1' } }), registry: 'offline' }), /缺少依赖/)
  for (const deps of [
    { a: 'file:test' },
    { b: 'https://example.org' },
    { '../a': '1.x' },
    { node_modules: '*' },
  ])
    await assert.rejects(prep(source({ dependencies: deps })), /npm/)
  assert.equal(calls.length, 0)
})

test('roundtrip resolves transitive dependencies, nested conflicts, cycles and exact versions without network', async (t) => {
  const packages = {
    '@demo/foo': { '1.0.0': await tar('@demo/foo', '1.0.0', { bar: '1.x' }) },
    bar: { '1.2.0': await tar('bar', '1.2.0', { '@demo/foo': '1.x' }), '2.1.0': await tar('bar', '2.1.0') },
  }
  const calls = mockRegistry(t, packages)
  const out = await prep(source({ dependencies: { '@demo/foo': '^1', bar: '2.x' } }))
  assert.equal(calls.length, 6)
  assert(out.modules.has('node_modules/bar/index.js'))
  assert(out.modules.has('node_modules/@demo/foo/node_modules/bar/index.js'))
  const request = { source: 'zip', registry: 'npmmirror', zip: out.bundle.toString('base64') }
  const info = await store.inspect(request, signal)
  assert(info.offline)
  assert.equal(info.dependencies.filter((d) => d.status === 'bundled').length, 3)
  const replay = await prep(request)
  assert.deepEqual(replay.bundle, out.bundle)
  assert.deepEqual(replay.modules, out.modules)
  const files = await unpack(out.bundle, false)
  assert.equal((await unpack(files.get('plugin.zip'), false)).get('文档.md').toString(), '测试')
  const path = [...files.keys()].find((k) => k.startsWith('artifacts/'))
  for (const mutate of [
    (m) => m.delete(path),
    (m) => m.set(path, Buffer.from('corrupt')),
    (m) => m.set('plugin.zip', source({}).zip),
    (m) => m.set('extra', 'data'),
    (m) => m.set('artifacts/' + digest('extra'), 'extra'),
    (m) => m.set('pogo-offline.json', '{}'),
    (m) => {
      const lock = JSON.parse(m.get('pogo-offline.json'))
      lock.npm[0].version = '8.0.0'
      m.set('pogo-offline.json', JSON.stringify(lock))
    },
  ]) {
    const copy = new Map(files)
    mutate(copy)
    await assert.rejects(prep({ ...request, zip: (await archive(copy)).toString('base64') }))
  }
  assert.equal(calls.length, 6)
})

test('rejects unsupported source, integrity failure, incompatible plugin dependencies and mismatched tarballs', async (t) => {
  const req = source({ dependencies: { demo: '^1' } })
  await assert.rejects(prep({ ...req, registry: 'http://test.invalid' }), /来源/)
  const packages = { demo: { '1.0.0': await tar('other', '1.0.0') } }
  mockRegistry(t, packages)
  await assert.rejects(prep(req), /不符/)
  packages.demo['1.0.0'] = await tar('demo', '1.0.0', { sub: 'git+ssh://repo' })
  await assert.rejects(prep(req), /npm/)
  packages.demo['1.0.0'] = await tar('demo', '1.0.0', {}, { engines: { node: '<1' } })
  await assert.rejects(prep(req), /Node/)
  globalThis.fetch.mock.mockImplementation(async (url) =>
    url.endsWith('tgz')
      ? new Response('bad')
      : Response.json({ name: 'demo', versions: { '1.0.0': { dist: { integrity: 'sha512-bad' } } } }),
  )
  await assert.rejects(prep(req), /完整性/)
})

test('incompatible peer requirements and platform selectors fail before execution', async (t) => {
  mockRegistry(t, {
    wrapper: { '1.0.0': await tar('wrapper', '1.0.0', {}, { peerDependencies: { shared: '2.x' } }) },
    shared: { '1.0.0': await tar('shared', '1.0.0') },
  })
  await assert.rejects(prep(source({ dependencies: { wrapper: '1', shared: '1' } })), /peer/)
  await assert.rejects(prep(source({ cpu: ['!' + process.arch] })), /运行平台/)
})

test('exports only legacy package files without private runtime metadata', async (t) => {
  const root = await mkdtemp(join(tmpdir(), 'legacy-plugins-'))
  t.after(() => rm(root, { recursive: true, force: true }))
  const legacy = new Store(root)
  const ref = '1'.repeat(64),
    dir = legacy.location(ref)
  const pkg = await acquire(source({}), signal)
  await mkdir(join(dir, 'pkg'), { recursive: true })
  await writeFile(join(dir, 'manifest.json'), JSON.stringify({ ...pkg.meta, privateValue: 'test-only' }))
  for (const [path, buf] of pkg.files) await writeFile(join(dir, 'pkg', path), buf)
  const info = await legacy.dependencies({ plugins: [{ id: pkg.meta.id, ref }] }, signal)
  assert.equal(info.plugins[0].dependencies[0].name, 'node')
  const exported = await legacy.export({ ref }, signal)
  const input = await acquire({ source: 'zip', ...exported }, signal)
  assert.deepEqual(input.files, pkg.files)
  assert.deepEqual([...input.offline.keys()], ['plugin.zip', 'pogo-offline.json'])
  await prep({ source: 'zip', ...exported, registry: 'offline' })
})
