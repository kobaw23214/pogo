import { strict as assert } from 'node:assert'
import { test } from 'node:test'
import { acquire, base64, describe, githubURL, npmSpec } from '../packages.mjs'
import { validateURL, checkAddress, prepareConfig, redact } from '../network.mjs'
import { Store } from '../store.mjs'
import { selectProcMount } from '../sandbox.mjs'
import { zip } from './zip.mjs'

test('sandbox prefers private proc and only retries a trusted proc mount failure', async () => {
  const signal = new AbortController().signal
  const normal = ['--proc', '/proc']
  const masked = ['--tmpfs', '/proc', '--remount-ro', '/proc']
  const calls = []
  assert.deepEqual(await selectProcMount(signal, async (args) => calls.push(args)), normal)
  assert.deepEqual(calls, [normal])
  const denied = { stderr: "bwrap: Can't mount proc on /proc: Operation not permitted" }
  const run = async (args) => {
    calls.push(args)
    if (args[0] === '--proc') throw denied
  }
  assert.deepEqual(await selectProcMount(signal, run), masked)
  assert.deepEqual(calls, [normal, normal, masked])
  await assert.rejects(selectProcMount(signal, () => Promise.reject(denied)), /只读空目录自检失败/)
})

test('sandbox fails closed for namespace denial, aborts and unexpected errors without echoing stderr', async () => {
  for (const [error, pattern] of [
    [{ stderr: 'bwrap: No permissions to create a new namespace' }, /命名空间/],
    [{ stderr: 'bwrap: Creating new namespace failed: No space left on device' }, /命名空间/],
    [{ stderr: "bwrap: Can't mount proc on /proc: denied", killed: true }, /超时/],
    [{ stderr: 'bwrap: unknown error', code: 1 }, /退出码 1/],
    [{ signal: 'SIGKILL' }, /OOM/],
    [{ code: 'ENOENT' }, /缺少 bwrap/],
  ]) {
    let count = 0
    const run = async () => {
      count++
      throw { ...error, stderr: (error.stderr || '') + ' PRIVATE' }
    }
    await assert.rejects(selectProcMount(new AbortController().signal, run), (err) => {
      assert.match(err.message, pattern)
      assert.doesNotMatch(err.message, /PRIVATE/)
      return true
    })
    assert.equal(count, 1)
  }
})

const manifest = { name: 'pogo-demo', version: '1.0.0', type: 'module', main: 'index.js' }
const input = [
  ['package.json', JSON.stringify(manifest)],
  ['index.js', 'export function apply() {}'],
]
const install = (entries) => acquire({ source: 'zip', zip: zip(entries) }, AbortSignal.timeout(1000))

test('archives accept only one plugin package at root or one directory down', async () => {
  const root = await install(input)
  assert.equal(root.meta.id, 'pogo-demo')
  assert.match(root.meta.ref, /^[0-9a-f]{64}$/)
  assert.equal((await install(input)).meta.ref, root.meta.ref)
  const sub = await install(input.map(([name, data]) => ['pogo-demo/' + name, data]))
  assert.equal(sub.meta.entry, 'index.js')
  assert.notEqual(sub.meta.ref, root.meta.ref)
  assert.deepEqual([...sub.files.keys()], ['package.json', 'index.js'])
  await assert.rejects(install([['not-a-package', '']]))
})

test('ZIP validation rejects traversal, duplicates, links and bundled node_modules', async () => {
  for (const item of [
    ['../demo', ''],
    ['/abs', ''],
    ['x/../../file', ''],
    ['node_modules/a', ''],
    ['index.js', ''],
    ['link', 'test', 0o120777],
  ]) {
    await assert.rejects(install([...input, item]))
  }
  const corrupt = Buffer.from(zip(input), 'base64')
  corrupt[50] ^= 1
  await assert.rejects(acquire({ source: 'zip', zip: corrupt.toString('base64') }, AbortSignal.timeout(1000)))
  assert.throws(() => base64('YWI=', 1))
  assert.throws(() => base64('!!!', 10))
})

test('rejects UI and non-local entry, leaving dependencies to the resolver', () => {
  const parse = (overrides) =>
    describe(
      new Map([
        ['package.json', JSON.stringify({ ...manifest, ...overrides })],
        ['index.js', ''],
      ]),
    )
  assert.throws(() => parse({ main: '../index.js' }))
  assert.throws(() => parse({ browser: 'main.js' }))
  assert.equal(parse({ dependencies: { example: '^1.0.0' } }).id, manifest.name)
  assert.throws(() => parse({ dsh: { bundle: { patch: 'unavailable.yml' } } }))
  assert.equal(parse({ peerDependencies: { '@deepseek-ai/dsh-tools': '>=0.1.0-rc.7' } }).id, manifest.name)
})

test('only fixed archive sources and well-formed refs', () => {
  assert.deepEqual(npmSpec('@demo/p@1.3.0'), { name: '@demo/p', version: '1.3.0' })
  assert.deepEqual(npmSpec('p'), { name: 'p', version: 'latest' })
  assert.equal(githubURL('https://github.com/owner/repo#v1'), 'https://codeload.github.com/owner/repo/zip/v1')
  for (const bad of ['x@~1.2.3', 'file:demo', 'https://example.com', '@demo/../p'])
    assert.throws(() => npmSpec(bad))
  for (const bad of [
    'http://github.com/u/r',
    'https://github.com/u/r#../abc',
    'https://github.com.invalid/u/r',
  ])
    assert.throws(() => githubURL(bad))
  const store = new Store('/data')
  assert.throws(() => store.location('../etc'))
  assert.throws(() => store.location(['a'.repeat(64)]))
})

test('network targets require exact names, ports and routable IPs', () => {
  const hosts = ['example.org', 'model.intra:8999']
  assert.equal(validateURL('https://example.org/v1', hosts).host, 'example.org')
  assert.equal(validateURL('http://model.intra:8999/v1', hosts).hostname, 'model.intra')
  for (const bad of [
    'file:///etc/passwd',
    'https://example.org:8443',
    'https://a.example.org',
    'https://user@example.org',
  ])
    assert.throws(() => validateURL(bad, hosts))
  assert.throws(() => validateURL('https://example.org', []))
  for (const ip of ['::1', '127.0.0.1', '::ffff:127.0.0.1', '169.254.169.254', '0.0.0.0'])
    assert.throws(() => checkAddress(ip, true))
  assert.throws(() => checkAddress('1.1.1.1', false))
  assert.throws(() => checkAddress('192.168.75.1', true))
  checkAddress('192.168.75.1', false, true)
  checkAddress('1.1.1.1', true)
})

test('secrets stay in the broker and unknown config keys are omitted', () => {
  const fields = [
    { name: 'key', type: 'secret', required: true },
    { name: 'a', type: 'number', default: 5 },
  ]
  assert.throws(() => prepareConfig({ fields }, {}))
  const { safe, secrets } = prepareConfig({ fields }, { key: 'never-show-me', unrelated: 'no' })
  assert.equal(safe.a, 5)
  assert.equal(safe.unrelated, undefined)
  assert.ok(!JSON.stringify(safe).includes('never-show-me'))
  assert.equal(redact(safe.key + ' never-show-me', secrets), '*** ***')
})
