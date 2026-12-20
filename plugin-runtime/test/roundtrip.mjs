// Run in disposable Docker containers only. The second container has neither
// network access nor the first container's package store or npm cache.
import { strict as assert } from 'node:assert'
import { readFile } from 'node:fs/promises'
import { Store } from '/app/store.mjs'
import { unpack } from '/app/packages.mjs'
import { zip } from './zip.mjs'

const signal = AbortSignal.timeout(120000)
const store = new Store('/var/lib/pogo-plugins')
const offline = process.argv[2] === 'offline'
const meta = {
  name: 'roundtrip',
  version: '1.0.0',
  type: 'module',
  dependencies: { 'is-odd': '^3.0.0', '@deepseek-ai/dsh-tools': '>=0.1.0-rc.7' },
  pogo: { systemDependencies: { python3: '>=3', jq: '*', rg: '*', zip: '*', unzip: '*' } },
  scripts: { install: 'exit 1' },
}
const code = `
import {defineTool} from '@deepseek-ai/dsh-tools'
import {execFileSync} from 'node:child_process'
import isOdd from 'is-odd'
export const name='roundtrip'
export const inject=['tools']
export function apply(ctx) {
  ctx.tools.register(defineTool({
    name:'check_odd', description:'test',
    parameters:{}, output:{schema:{type:'string'},render:(_,value)=>[{type:'text',text:value}]},
    async execute() {
      const exec = (cmd, ...args) => execFileSync(cmd, args, {encoding:'utf8'}).trim()
      const number = exec('python3', '-c', 'import json, sqlite3, hashlib, ssl; print(json.dumps(17))')
      const value = exec('jq', '-n', number)
      exec('rg', '--version')
      exec('zip', '-v')
      exec('unzip', '-v')
      return value + ' ' + isOdd(value)
    }
  }))
}`
const input = {
  source: 'zip',
  registry: offline ? 'offline' : process.argv[2] || 'npm',
  zip: offline
    ? (await readFile('/tmp/import.zip')).toString('base64')
    : zip([
        ['package.json', JSON.stringify(meta)],
        ['index.js', code],
      ]),
}
const preview = await store.inspect(input, signal)
assert.equal(preview.offline, offline)
assert(
  preview.dependencies.some((d) => d.name === 'is-odd' && d.status === (offline ? 'bundled' : 'download')),
)
assert(preview.dependencies.some((d) => d.name === 'jq' && d.status === 'install'))
await assert.rejects(store.install(input, signal), /确认安装系统依赖/)
const plugin = await store.install({ ...input, install_system: true }, signal)
const inventory = await store.dependencies({ plugins: [{ id: plugin.id, ref: plugin.ref }] }, signal)
const deps = inventory.plugins[0].dependencies
console.error(deps.map((d) => d.name + '@' + d.version).join(', '))
assert(deps.every((d) => d.status === 'ready'))
assert(deps.some((d) => d.name === 'is-number' && d.version === '6.0.0'))
const output = await store.call({ ref: plugin.ref, tool: 'check_odd' }, signal)
assert.equal(output.text, '17 true', JSON.stringify(output))
const exported = await store.export({ ref: plugin.ref }, signal)
if (offline) {
  assert.equal(exported.zip === input.zip, true)
  const files = await unpack(Buffer.from(exported.zip, 'base64'), false)
  const lock = JSON.parse(files.get('pogo-offline.json'))
  for (const bad of [
    { ...lock, platform: 'other' },
    { ...lock, system: ['0'.repeat(64)] },
  ]) {
    files.set('pogo-offline.json', JSON.stringify(bad))
    await assert.rejects(store.inspect({ ...input, zip: zip([...files]) }, signal), /架构|清单/)
  }
} else process.stdout.write(Buffer.from(exported.zip, 'base64'))
console.error('PASS', input.registry, plugin.ref, output.text)
