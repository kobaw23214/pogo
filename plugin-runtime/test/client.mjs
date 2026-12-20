import http from 'node:http'
import { zip } from './zip.mjs'
import { strict as assert } from 'node:assert'
import { execFileSync } from 'node:child_process'
import { readFileSync } from 'node:fs'

const socketPath = '/run/pogo-plugins/runtime.sock'
async function api(path, body, expected = 200) {
  return new Promise((resolve, reject) => {
    const req = http.request({ socketPath, path, method: body ? 'POST' : 'GET' }, async (res) => {
      try {
        const chunks = []
        for await (const part of res) chunks.push(part)
        const data = JSON.parse(Buffer.concat(chunks))
        assert.equal(res.statusCode, expected, data.error || 'unexpected status')
        resolve(data)
      } catch (err) {
        reject(err)
      }
    })
    req.on('error', reject)
    req.end(JSON.stringify(body))
  })
}
console.log(await api('/health'))
const plugin = await api('/install', { source: 'video' })
assert.equal(plugin.version, '0.3.2')
assert.deepEqual(
  plugin.tools.map((t) => t.name),
  ['video_probe', 'video_analyze', 'video_ask'],
)
assert.deepEqual(
  plugin.fields.filter((v) => v.type === 'secret').map((v) => v.name),
  ['VIDEO_LENS_API_KEY', 'VIDEO_LENS_ASR_KEY'],
)
const { ref } = plugin
assert.equal((await api('/install', { source: 'video' })).ref, ref)
const offline = { source: 'zip', ...(await api('/export', { ref })), registry: 'offline' }
const inventory = await api('/inspect', offline)
assert(inventory.offline)
assert(inventory.dependencies.some((d) => d.name === 'ffmpeg' && d.status === 'ready'))
assert(inventory.dependencies.some((d) => d.name === 'ffprobe' && d.status === 'ready'))
assert.equal((await api('/install', offline)).ref, ref)
execFileSync('ffmpeg', [
  '-v',
  'error',
  '-f',
  'lavfi',
  '-i',
  'testsrc2=size=320x180:rate=10:duration=3',
  '-f',
  'lavfi',
  '-i',
  'sine=frequency=500:duration=3',
  '-c:a',
  'aac',
  '-c:v',
  'mpeg4',
  '-y',
  '/tmp/sample.mp4',
])
const file = { name: 'sample.mp4', data: readFileSync('/tmp/sample.mp4').toString('base64') }
const args = { path: '/etc/passwd' }
await api('/call', { ref, tool: 'video_probe', args }, 400)
const probe = await api('/call', { ref, tool: 'video_probe', file, args })
assert.equal(probe.isError, false, probe.text)
const metadata = JSON.parse(probe.text)
assert.equal(metadata.durationSec, 3)
assert.equal(metadata.hasAudio, true)
console.log('probe', metadata.durationSec, metadata.videoStreams[0].width, metadata.videoStreams[0].height)
const config = {
  VIDEO_LENS_API_KEY: 'dummy-vision-authorization',
  VIDEO_LENS_ASR_KEY: 'dummy-asr-authorization',
  visionBaseUrl: 'http://pogo-runtime-mock-arli:8999/v1',
  asrBaseUrl: 'http://pogo-runtime-mock-arli:8999/v1',
}
const denied = await api('/call', { ref, tool: 'video_analyze', args, file, config, hosts: [] })
assert.equal(denied.isError, true)
assert.match(denied.text, /未放行/)
const hosts = ['pogo-runtime-mock-arli:8999']
for (const tool of ['video_analyze', 'video_ask']) {
  const result = await api('/call', {
    ref,
    tool,
    args: { ...args, question: 'what is shown at 00:01?' },
    file,
    config,
    hosts,
  })
  assert.equal(result.isError, false, result.text)
  assert.match(result.text, /mock vision accepted frames/)
  assert.match(result.text, /mock transcript/)
  const evidence = JSON.parse(result.text)
  assert.ok(evidence.framesSampled.every((f) => f.jpegBytes > 0))
  console.log(tool, evidence.framesSampled.length, 'frames')
}
await api('/remove', { ref })
await api('/call', { ref, tool: 'video_probe', args, file }, 404)
// Arbitrary tool-only ZIP, with a real DSH SDK entrypoint. It can read its
// own package, not the private manager socket, database or other packages.
function toolZip(deps) {
  const meta = {
    name: 'pogo-demo',
    version: '1.0.1',
    type: 'module',
    main: 'index.js',
    scripts: { install: 'exit 1' },
  }
  const body = `
import {defineTool} from '@deepseek-ai/dsh-tools'
import Schema from '@deepseek-ai/schemastery'
import {existsSync} from 'node:fs'
export const name='demo-plugin'
export const inject=${JSON.stringify(deps)}
export const Config=Schema.object({suffix:Schema.string().default('!')})
export function apply(ctx, config) {
  if (existsSync('/run/pogo-plugins/runtime.sock') || existsSync('/var/lib/pogo-plugins') || existsSync('/app/server.mjs')) {
    throw new Error('unexpected host files')
  }
  ctx.tools.register(defineTool({
    name:'greet', description:'test',
    parameters:{name:{type:'string',required:true}},
    output:{schema:{type:'string'},render:(_,value)=>[{type:'text',text:value}]},
    async execute({name}) { return 'Hello '+name+config.suffix }
  }))
}`
  return {
    source: 'zip',
    zip: zip([
      ['package.json', JSON.stringify(meta)],
      ['index.js', body],
    ]),
  }
}
await api('/install', toolZip(['tools', 'session']), 400)
const demo = await api('/install', toolZip(['tools']))
assert.equal(demo.fields[0].default, '!')
assert.equal(demo.tools[0].name, 'greet')
const greeting = await api('/call', {
  ref: demo.ref,
  tool: 'greet',
  args: { name: '小王' },
  config: { suffix: '！' },
})
assert.equal(greeting.text, 'Hello 小王！')
await api('/remove', { ref: demo.ref })
console.log('ZIP plugin: OK')
console.log('PASS')
