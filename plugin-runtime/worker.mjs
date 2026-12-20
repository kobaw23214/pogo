// Runs once in a fresh, offline namespace. All messages from here (including
// network requests) are untrusted and checked again by the parent process.
import { createInterface } from 'node:readline'
import { pathToFileURL } from 'node:url'
import { Console } from 'node:console'
import { Context } from '@deepseek-ai/cordis'

const input = createInterface({ input: process.stdin, crlfDelay: Infinity })[Symbol.asyncIterator]()
const send = (message) =>
  new Promise((resolve, reject) => {
    process.stdout.write(JSON.stringify(message) + '\n', (err) => (err ? reject(err) : resolve()))
  })
globalThis.console = new Console(process.stderr)
const read = async () => JSON.parse((await input.next()).value)
const req = await read()
const video = req.id === 'dsh-video-lens'

// Serialize fetch exchanges. Sending a Request as bytes also works for ASR
// multipart form data. Raw sockets in this namespace cannot reach any hosts.
let pending = Promise.resolve()
globalThis.fetch = (url, init) => {
  const request = new Request(url, init)
  const task = pending.then(async () => {
    request.signal.throwIfAborted()
    const body = Buffer.from(await request.arrayBuffer()).toString('base64')
    await send({
      fetch: { url: request.url, method: request.method, headers: Object.fromEntries(request.headers), body },
    })
    const reply = await read()
    request.signal.throwIfAborted()
    if (reply.error) throw new Error(reply.error)
    return new Response(reply.body ? Buffer.from(reply.body, 'base64') : null, reply)
  })
  pending = task.catch(() => {})
  return task
}

const labels = {
  visionBaseUrl: '视觉模型 API 地址',
  visionModel: '视觉模型',
  VIDEO_LENS_API_KEY: '视觉模型密钥',
  asrBaseUrl: '语音转写 API 地址',
  asrModel: '语音转写模型',
  VIDEO_LENS_ASR_KEY: '语音转写密钥（选填）',
  maxFrames: '最大抽帧数',
  frameMaxWidth: '抽帧最大宽度',
  frameQuality: 'JPEG 质量参数',
  sceneThreshold: '转场阈值',
  askPaddingSec: '问答窗口扩展秒数',
  vlmMaxTokens: '视觉输出最大 Token 数',
  vlmTimeoutMs: '视觉超时（毫秒）',
  asrTimeoutMs: '转写超时（毫秒）',
}

function configFields(schema) {
  if (schema && schema.type !== 'object') throw new Error('仅支持扁平的 Schemastery Config')
  return Object.entries(schema?.dict || {}).map(([name, field]) => {
    if (video && ['visionApiKeyEnv', 'asrApiKeyEnv'].includes(name)) {
      const key = field.meta.default
      return { name: key, label: labels[key], type: 'secret' }
    }
    const meta = field.meta || {}
    if (!['string', 'boolean', 'number'].includes(field.type))
      throw new Error('暂不支持嵌套配置或特殊字段：' + name)
    const secret =
      field.type === 'string' &&
      (['secret', 'password'].includes(meta.role) || /(?:secret|password|token|api[_-]?key)$/i.test(name))
    const label = (video && labels[name]) || (typeof meta.description === 'string' ? meta.description : name)
    const result = { name, label, type: secret ? 'secret' : field.type, required: !!meta.required }
    if (!secret && typeof meta.default === field.type) result.default = meta.default
    return result
  })
}

function checkServices(inject = []) {
  const required = Array.isArray(inject) ? inject : (inject.required ?? Object.keys(inject))
  if (!Array.isArray(required) || required.some((dep) => dep !== 'tools')) {
    throw new Error('该插件需要界面或额外宿主服务，仅支持 tools')
  }
}

async function run() {
  const module = await import(pathToFileURL('/app/plugin/' + req.entry))
  const plugin = module.apply ? module : module.default
  if (!plugin || typeof plugin.apply !== 'function') throw new Error('缺少插件 apply(ctx) 入口')
  checkServices(plugin.inject)
  const fields = configFields(plugin.Config)
  const config = { ...req.config }
  for (const field of fields) {
    if (req.inspect && field.required && field.default === undefined) {
      config[field.name] = { string: 'preview', secret: 'preview', boolean: false, number: 1 }[field.type]
    }
    if (video && field.type === 'secret') {
      if (config[field.name]) process.env[field.name] = config[field.name]
      delete config[field.name]
    }
  }
  const tools = new Map()
  const host = new Context()
  host.provide('tools', {
    register(tool) {
      if (!tool?.name || tools.has(tool.name) || typeof tool.execute !== 'function')
        throw new Error('无效或重复的工具')
      tools.set(tool.name, tool)
      return () => tools.delete(tool.name)
    },
  })
  await host.plugin(plugin, config)
  if (!tools.size) throw new Error('插件未注册工具，请检查界面或宿主依赖')
  if (req.inspect) {
    return {
      fields,
      tools: [...tools.values()].map((t) => ({
        name: t.name,
        description: t.description || t.name,
        inputSchema: t.parameters,
      })),
    }
  }
  const tool = tools.get(req.tool)
  if (!tool) throw new Error('当前配置下工具不可用')
  const value = await tool.execute(req.args, { signal: AbortSignal.timeout(req.timeout) })
  const rendered = await tool.output?.render?.(req.args, value)
  const parts = Array.isArray(rendered) ? rendered.filter((v) => v.type === 'text').map((v) => v.text) : []
  const text = parts.length ? parts.join('\n') : typeof value === 'string' ? value : JSON.stringify(value)
  return { text: text ?? '', isError: video && /^ERROR:/.test(text) }
}

try {
  await send({ result: await run() })
} catch (err) {
  await send({ error: String(err?.message || '无法加载插件').slice(0, 400) })
}
process.exit(0)
