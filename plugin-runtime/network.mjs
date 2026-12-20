// The worker has no network namespace routes. Only this parent process can
// turn an untrusted fetch frame into an outbound HTTP request.
import http from 'node:http'
import https from 'node:https'
import { lookup } from 'node:dns/promises'
import { randomUUID } from 'node:crypto'
import ipaddr from 'ipaddr.js'
import { InputError, MiB, base64, limited } from './packages.mjs'

export function validateURL(raw, hosts) {
  const url = new URL(raw)
  const tls = url.protocol === 'https:'
  const port = url.port || (tls ? '443' : '80')
  if (
    (!tls && url.protocol !== 'http:') ||
    url.username ||
    url.password ||
    url.hash ||
    !hosts.some((h) => h === url.hostname + ':' + port || (!url.port && h === url.hostname))
  ) {
    throw new InputError('未放行此地址或端口，请检查插件的网络权限')
  }
  return url
}

export function checkAddress(address, tls, explicitPort = false) {
  const range = ipaddr.process(address).range()
  if (range === 'private' || range === 'uniqueLocal') {
    if (!explicitPort) throw new InputError('请为内网目标明确授权主机和端口')
    return
  }
  if (range !== 'unicast') throw new InputError('禁止访问回环、链路本地或保留地址')
  if (!tls) throw new InputError('公网地址需要 HTTPS')
}

export function prepareConfig(meta, config) {
  const safe = Object.create(null)
  const secrets = []
  for (const field of meta.fields) {
    const value = Object.hasOwn(config, field.name) ? config[field.name] : field.default
    if (value === undefined || value === null || value === '') {
      if (field.required) throw new InputError('请先填写必填配置：' + field.name)
      continue
    }
    if (
      typeof value !== (field.type === 'secret' ? 'string' : field.type) ||
      (typeof value === 'string' && value.length > 8192)
    )
      throw new InputError('插件配置类型或长度无效：' + field.name)
    if (field.type === 'secret') {
      // Only opaque placeholders enter the plugin, not the server's key.
      const token = 'pogo-' + randomUUID()
      safe[field.name] = token
      secrets.push({ token, value })
    } else {
      safe[field.name] = value
    }
  }
  return { safe, secrets }
}

export function redact(text, secrets) {
  for (const { value, token } of secrets) text = text.replaceAll(value, '***').replaceAll(token, '***')
  return text
}

export async function relay(frame, hosts, secrets, signal) {
  const { method, headers, body } = frame
  if (
    !['GET', 'POST', 'PUT', 'PATCH', 'DELETE', 'HEAD'].includes(method) ||
    typeof frame.url !== 'string' ||
    frame.url.length > 8192 ||
    Object.keys(headers).length > 64
  )
    throw new InputError('请求格式无效')
  const url = validateURL(frame.url, hosts)
  const tls = url.protocol === 'https:'
  // Resolve once and use this same result for the actual connection.
  const { address, family } = await lookup(url.hostname.replace(/^\[|\]$/g, ''), { order: 'ipv4first' })
  checkAddress(address, tls, hosts.includes(url.hostname + ':' + (url.port || (tls ? '443' : '80'))))
  const outbound = Object.create(null)
  for (const [name, raw] of Object.entries(headers)) {
    if (
      !/^(accept|content-type|authorization|x-api-key|user-agent|accept-language)$/i.test(name) ||
      typeof raw !== 'string' ||
      raw.length > 16384
    )
      continue
    let value = raw
    if (/^(authorization|x-api-key)$/i.test(name)) {
      for (const secret of secrets) value = value.replaceAll(secret.token, () => secret.value)
    }
    outbound[name] = value
  }
  const data = body ? base64(body, 24 * MiB) : undefined
  const response = await new Promise((resolve, reject) => {
    const req = (tls ? https : http).request(
      url,
      {
        method,
        headers: outbound,
        signal,
        agent: false,
        autoSelectFamily: false,
        lookup: (_host, _opts, done) => done(null, address, family),
      },
      resolve,
    )
    req.on('error', reject)
    req.end(data)
  })
  if (response.statusCode >= 300 && response.statusCode < 400) {
    response.destroy()
    throw new InputError('插件地址不可重定向，请填写最终地址')
  }
  const bytes = await limited(response, 4 * MiB)
  if (secrets.some((s) => bytes.includes(s.value))) throw new InputError('接口响应包含敏感配置，已拦截')
  return {
    status: response.statusCode,
    headers: { 'content-type': response.headers['content-type'] || 'application/octet-stream' },
    body: bytes.toString('base64'),
  }
}
