import http from 'node:http'
import crypto from 'node:crypto'
import dns from 'node:dns/promises'
import fs from 'node:fs/promises'
import fsc from 'node:fs'
import net from 'node:net'
import path from 'node:path'
import { createFzyAssetQueue } from './fzy-asset-queue.mjs'
import { requestPinnedPublic } from './public-fetch.mjs'
import { createVideoCache, videoCacheOptions } from './video-cache.mjs'
import { requestLifetime, serveCachedVideo, fetchVideoHead } from './video-delivery.mjs'

const PORT = Number(process.env.PORT || 3102)
const SUB2API_URL = (process.env.SUB2API_URL || 'http://sub2api:8080').replace(/\/$/, '')
const PUBLIC_BASE_URL = (process.env.MCP_PUBLIC_BASE_URL || 'https://api.meteor21c.fun').replace(/\/$/, '')
const FZYINGHE_BASE_URL = (process.env.FZYINGHE_BASE_URL || 'https://api-aigc.fzyinghe.com').replace(/\/$/, '')
const FZY_AUTO_ASSETS_ENABLED = process.env.FZY_AUTO_ASSETS_ENABLED !== 'false'
const ASSET_SECRET = process.env.MCP_ASSET_SIGNING_SECRET || ''
const DATA_DIR = process.env.MCP_DATA_DIR || '/data'
const MATERIAL_DIR = path.join(DATA_DIR, 'materials')
const ASSET_DIR = path.join(DATA_DIR, 'assets')
const TASK_DIR = path.join(DATA_DIR, 'tasks')
const MAX_BODY = 8 * 1024 * 1024
const MAX_MATERIAL = 10 * 1024 * 1024
const MAX_OUTPUT = 32 * 1024 * 1024
const MAX_REMOTE_VIDEO = 256 * 1024 * 1024
const boundedBytes = (value, fallback, maximum) => Number.isSafeInteger(Number(value)) && Number(value) > 0 ? Math.min(Number(value), maximum) : fallback
const MAX_OWNER_STORAGE = boundedBytes(process.env.MCP_OWNER_STORAGE_BYTES, 256 * 1024 * 1024, 256 * 1024 * 1024)
const MAX_GLOBAL_STORAGE = boundedBytes(process.env.MCP_GLOBAL_STORAGE_BYTES, 2 * 1024 * 1024 * 1024, 2 * 1024 * 1024 * 1024)
const MAX_IMAGE_JSON = 48 * 1024 * 1024
const MAX_CONTROL_JSON = 2 * 1024 * 1024
const DELIVERY_URL_TTL = 30 * 60
const DELIVERY_RENEW_WINDOW = 5 * 60
const MATERIAL_TTL = 24 * 60 * 60
const UPLOAD_TTL = 15 * 60
const OUTPUT_TTL = 24 * 60 * 60
const STORAGE_CLEANUP_INTERVAL_MS = 10 * 1000
const IMAGE_UPSTREAM_TIMEOUT_MS = 5 * 60 * 1000
const uploadLocks = new Set()
let storageQueue = Promise.resolve()
let activeImageRequests = 0
let activeUploads = 0
let activeVideoDownloads = 0
let activeVideoHeads = 0

const imageModels = new Set([
  'gpt-image-1', 'gpt-image-1-mini', 'gpt-image-2', 'gpt-image-2-pro',
  'gpt-image-2-plus', 'grok-imagine-image', 'grok-imagine-image-quality',
])
const fzyDoubaoModels = new Set([
  'doubao-seedance-2.0', 'doubao-seedance-2.0-fast',
  'doubao-seedance-2.0-mini', 'doubao-seedance-2.5',
  'doubao-seedance-2.5-flash', 'doubao-seedance-2.6',
  'doubao-seedance-2.6-flash', 'doubao-seedance-1.5-pro',
])
const fzyKlingModels = new Set(['kling-v3', 'kling-v3-omni'])
const fzyAdditionalModels = new Set(['MiniMax-H3', 'tencent-mps-superres'])
const fzySupportedModel = model => fzyDoubaoModels.has(model) || fzyKlingModels.has(model) || fzyAdditionalModels.has(model)

await Promise.all([
  fs.mkdir(MATERIAL_DIR, { recursive: true }),
  fs.mkdir(ASSET_DIR, { recursive: true }),
  fs.mkdir(TASK_DIR, { recursive: true }),
])

// Keep asset preparation outside the video-create HTTP request. The gateway
// binds this durable task ID to its existing reservation and later settles (or
// refunds) it through the normal authenticated status endpoint.
const fzyAssetQueue = FZY_AUTO_ASSETS_ENABLED && ASSET_SECRET ? await createFzyAssetQueue({
  dataDir: path.join(DATA_DIR, 'fzy-asset-queue'),
  secret: ASSET_SECRET,
  baseURL: FZYINGHE_BASE_URL,
  fingerprint: fzyReferenceFingerprint,
  intervalMs: process.env.NODE_ENV === 'test' ? Number(process.env.FZY_ASSET_TEST_INTERVAL_MS) || 5000 : 5000,
  concurrency: Number(process.env.FZY_ASSET_CONCURRENCY || 2),
  log,
}) : null
fzyAssetQueue?.start()
const videoCache = await createVideoCache({
  directory: process.env.MCP_VIDEO_CACHE_DIR || path.join(DATA_DIR, 'video-cache'),
  ...videoCacheOptions(), fetchRemote: fetchPublic, log,
})

function log(message, extra = {}) {
  // Never log Authorization headers, request bodies, or provider URLs.
  process.stdout.write(`${JSON.stringify({
    time: new Date().toISOString(), service: 'meteor-mcp-bridge', message, ...extra,
  })}\n`)
}

function json(res, status, value, headers = {}) {
  const body = Buffer.from(JSON.stringify(value))
  res.writeHead(status, {
    'Content-Type': 'application/json; charset=utf-8',
    'Content-Length': body.length,
    'Cache-Control': 'no-store',
    ...headers,
  })
  res.end(body)
}

function text(res, status, value, headers = {}) {
  const body = Buffer.from(String(value))
  res.writeHead(status, {
    'Content-Type': 'text/plain; charset=utf-8',
    'Content-Length': body.length,
    'Cache-Control': 'no-store',
    ...headers,
  })
  res.end(body)
}

function bearer(req) {
  const raw = String(req.headers.authorization || '')
  const match = raw.match(/^Bearer\s+(.+)$/i)
  return match ? match[1].trim() : ''
}

function requireBearer(req, res) {
  const token = bearer(req)
  if (!token) {
    json(res, 401, { error: { type: 'authentication_error', message: 'Bearer token is required' } })
    return ''
  }
  return token
}

function canonicalSub2APIToken(token) {
  const value = String(token || '').trim()
  if (!value) return ''
  return value.startsWith('sk-') ? value : `sk-${value}`
}

function ownerHash(token) {
  return crypto.createHash('sha256').update(token).digest('hex')
}

function fzyRequestOwner(req) {
  const owner = String(req.headers['x-meteor-fzy-owner'] || '')
  return /^user-[1-9]\d{0,18}$/.test(owner) ? owner : ''
}

function fzyAssetTask(id) {
  return /^meteorasset-[A-Za-z0-9_-]+$/.test(String(id || ''))
}

function fzyAssetProgress(job) {
  return {
    stage: job.stage,
    ...(job.assetProgress ? { asset_progress: job.assetProgress } : {}),
  }
}

async function fzyReferenceFingerprint(rawURL, type) {
  const url = new URL(rawURL)
  // Local uploads get a content hash, so uploading the same file again under
  // a fresh signed URL still reuses its approved upstream asset. Remote URLs
  // are keyed by URL, avoiding an extra video download on this small server.
  if (url.origin === new URL(PUBLIC_BASE_URL).origin && url.pathname.startsWith('/mcp/assets/')) {
    const id = decodeURIComponent(url.pathname.slice('/mcp/assets/'.length))
    if (!safeId(id) || !verifyAssetQuery(id, url.searchParams, 'read')) throw new Error('参考素材链接无效或已过期')
    const meta = await readMeta(id)
    if (!meta || meta.kind !== 'material' || !meta.uploaded || meta.id !== id || meta.expiresAt <= Math.floor(Date.now() / 1000)) throw new Error('参考素材已过期，请重新上传')
    const file = dataPath(meta)
    const info = await fs.stat(file)
    if (!info.isFile() || info.size <= 0 || info.size > MAX_MATERIAL || info.size !== meta.sizeBytes) throw new Error('参考素材文件无效')
    const hash = crypto.createHash('sha256').update(type).update('\0')
    for await (const chunk of fsc.createReadStream(file)) hash.update(chunk)
    return hash.digest('hex')
  }
  return crypto.createHash('sha256').update(type).update('\0').update(url.toString()).digest('hex')
}

function randomId() {
  return crypto.randomBytes(18).toString('base64url')
}

function hmac(value) {
  if (!ASSET_SECRET) throw new Error('MCP_ASSET_SIGNING_SECRET is not configured')
  return crypto.createHmac('sha256', ASSET_SECRET).update(value).digest('base64url')
}

function assetSignature(id, exp, op) {
  return hmac(`${op}:${id}:${exp}`)
}

function assetURL(id, exp, op = 'read', fileName = '') {
  const sig = assetSignature(id, exp, op)
  const name = fileName ? `&name=${encodeURIComponent(path.basename(fileName))}` : ''
  return `${PUBLIC_BASE_URL}/mcp/assets/${encodeURIComponent(id)}?exp=${exp}&op=${op}&sig=${encodeURIComponent(sig)}${name}`
}

function safeId(value) {
  return /^[A-Za-z0-9_-]{12,80}$/.test(value || '')
}

function metadataPath(id) {
  if (!safeId(id)) throw new Error('invalid asset id')
  return path.join(MATERIAL_DIR, `${id}.json`)
}

function dataPath(meta) {
  const directory = meta.kind === 'material' ? MATERIAL_DIR : ASSET_DIR
  if (!safeId(meta.id)) throw new Error('invalid asset id')
  return path.join(directory, `${meta.id}.bin`)
}

function taskMetaPath(taskID) {
  const value = String(taskID || '').trim()
  // Provider task IDs are opaque. Hashing them for the local file name keeps
  // provider-controlled values (including path separators) out of the file
  // system while preserving the original ID in the JSON metadata.
  if (!value || value.length > 512 || /[\u0000\r\n/\\]/.test(value)) throw new Error('invalid task id')
  const digest = crypto.createHash('sha256').update(value).digest('hex')
  return path.join(TASK_DIR, `${digest}.json`)
}

async function writeJSONAtomic(file, value) {
  const temp = `${file}.${process.pid}.${randomId()}.tmp`
  await fs.writeFile(temp, JSON.stringify(value), { mode: 0o600 })
  await fs.rename(temp, file)
}

async function readMeta(id) {
  if (!safeId(id)) return null
  const candidates = [path.join(MATERIAL_DIR, `${id}.json`), path.join(ASSET_DIR, `${id}.json`)]
  for (const file of candidates) {
    try { return JSON.parse(await fs.readFile(file, 'utf8')) } catch (error) {
      if (error?.code !== 'ENOENT') throw error
    }
  }
  return null
}

function validImageType(fileName, contentType) {
  const type = String(contentType || '').split(';', 1)[0].trim().toLowerCase()
  const ext = path.extname(String(fileName || '')).toLowerCase()
  const allowed = { 'image/jpeg': ['.jpg', '.jpeg'], 'image/png': ['.png'], 'image/webp': ['.webp'] }
  if (!allowed[type]) return null
  if (ext && !allowed[type].includes(ext)) return null
  return { type, ext: ext === '.jpeg' ? '.jpg' : (allowed[type][0]) }
}

function detectImageType(buffer) {
  if (buffer.length >= 6 && ['GIF87a', 'GIF89a'].includes(buffer.toString('ascii', 0, 6))) return 'image/gif'
  if (buffer.length >= 8 && buffer.subarray(0, 8).equals(Buffer.from([137, 80, 78, 71, 13, 10, 26, 10]))) return 'image/png'
  if (buffer.length >= 3 && buffer.subarray(0, 3).equals(Buffer.from([255, 216, 255]))) return 'image/jpeg'
  if (buffer.length >= 12 && buffer.toString('ascii', 0, 4) === 'RIFF' && buffer.toString('ascii', 8, 12) === 'WEBP') return 'image/webp'
  return ''
}

async function readRequest(req, limit = MAX_BODY) {
  const chunks = []
  let total = 0
  for await (const chunk of req) {
    total += chunk.length
    if (total > limit) throw Object.assign(new Error('request body is too large'), { statusCode: 413 })
    chunks.push(chunk)
  }
  return Buffer.concat(chunks)
}

function parseJSON(buffer) {
  try { return JSON.parse(buffer.toString('utf8')) } catch { return null }
}

function first(...values) {
  return values.find((value) => typeof value === 'string' && value.trim())?.trim() || ''
}

function asInt(value, fallback = 0) {
  const number = Number(value)
  return Number.isFinite(number) ? Math.trunc(number) : fallback
}

function privateIPv4(host) {
  const octets = host.split('.').map((part) => Number(part))
  if (octets.length !== 4 || octets.some((part) => !Number.isInteger(part) || part < 0 || part > 255)) return false
  const [a, b, c] = octets
  return a === 0 || a === 10 || a === 127 || (a === 100 && b >= 64 && b <= 127) ||
    (a === 169 && b === 254) || (a === 172 && b >= 16 && b <= 31) ||
    (a === 192 && b === 168) || (a === 192 && b === 0 && c === 0) ||
    (a === 192 && b === 0 && c === 2) || (a === 198 && b >= 18 && b <= 19) ||
    (a === 198 && b === 51 && c === 100) || (a === 203 && b === 0 && c === 113) ||
    a >= 224
}

function ipv6Hextets(host) {
  if (host.includes('%')) return null
  const parts = host.toLowerCase().split('::')
  if (parts.length > 2) return null
  const parse = (value) => value ? value.split(':').map((part) => /^[0-9a-f]{1,4}$/.test(part) ? parseInt(part, 16) : NaN) : []
  const left = parse(parts[0])
  const right = parts.length === 2 ? parse(parts[1]) : []
  if ([...left, ...right].some((part) => !Number.isInteger(part))) return null
  if (parts.length === 1) return left.length === 8 ? left : null
  if (left.length + right.length >= 8) return null
  return [...left, ...Array(8 - left.length - right.length).fill(0), ...right]
}

function privateIPAddress(host) {
  const value = String(host || '').replace(/^\[/, '').replace(/\]$/, '').toLowerCase()
  const version = net.isIP(value)
  if (version === 4) return privateIPv4(value)
  if (version !== 6) return false
  const hextets = ipv6Hextets(value)
  if (!hextets) return true
  const first = hextets[0]
  // IPv4-mapped IPv6 addresses must use the same private-range checks as
  // their IPv4 counterpart (e.g. ::ffff:127.0.0.1).
  if (hextets.slice(0, 5).every((part) => part === 0) && hextets[5] === 0xffff) {
    const mapped = [hextets[6] >> 8, hextets[6] & 0xff, hextets[7] >> 8, hextets[7] & 0xff].join('.')
    return privateIPv4(mapped)
  }
  return value === '::' || value === '::1' || (first & 0xfe00) === 0xfc00 ||
    (first & 0xffc0) === 0xfe80 || (first & 0xff00) === 0xff00
}

function publicURL(value) {
  try {
    const url = new URL(String(value || ''))
    if (!['http:', 'https:'].includes(url.protocol)) return ''
    if (url.username || url.password) return ''
    const host = url.hostname.toLowerCase()
    if (host === 'localhost' || host.endsWith('.local') || host.endsWith('.localhost')) return ''
    if (privateIPAddress(host)) return ''
    return url.toString()
  } catch { return '' }
}

function withStorageLock(work) {
  const next = storageQueue.then(work, work)
  storageQueue = next.catch(() => {})
  return next
}

async function removeExpiredAsset(candidate) {
  if (!candidate) return
  const { directory, name, meta } = candidate
  if (!safeId(meta.id) || name !== `${meta.id}.json`) return
  if (directory === MATERIAL_DIR && meta.kind !== 'material') return
  if (directory === ASSET_DIR && !['generated', 'remote-video'].includes(meta.kind)) return
  if (uploadLocks.has(meta.id)) return
  // Remove at most one verified expired asset per pass. A missing binary is
  // expected for remote videos and incomplete uploads.
  const files = [dataPath(meta), path.join(directory, name)]
  for (const file of files) {
    try { await fs.unlink(file) } catch (error) {
      if (error?.code !== 'ENOENT') throw error
    }
  }
}

async function storageUsage() {
  const owners = new Map()
  let total = 0
  let expiredCandidate = null
  const now = Math.floor(Date.now() / 1000)
  for (const directory of [MATERIAL_DIR, ASSET_DIR]) {
    let entries = []
    try { entries = await fs.readdir(directory, { withFileTypes: true }) } catch (error) {
      if (error?.code !== 'ENOENT') throw error
      continue
    }
    for (const entry of entries) {
      if (!entry.isFile() || !entry.name.endsWith('.json')) continue
      try {
        const meta = JSON.parse(await fs.readFile(path.join(directory, entry.name), 'utf8'))
        const bytes = Number(meta?.sizeBytes)
        if (Number.isSafeInteger(meta?.expiresAt) && meta.expiresAt < now) {
          if (!expiredCandidate) expiredCandidate = { directory, name: entry.name, meta }
          continue
        }
        if (!Number.isFinite(bytes) || bytes <= 0) continue
        total += bytes
        if (meta.owner) owners.set(meta.owner, (owners.get(meta.owner) || 0) + bytes)
      } catch { /* Ignore incomplete or already-removed metadata. */ }
    }
  }
  try { await removeExpiredAsset(expiredCandidate) } catch (error) {
    log('storage_cleanup_error', { error: error?.message || String(error) })
  }
  return { total, owners }
}

setInterval(() => {
  void withStorageLock(storageUsage).catch((error) => {
    log('storage_cleanup_error', { error: error?.message || String(error) })
  })
}, STORAGE_CLEANUP_INTERVAL_MS).unref()

function ensureStorageCapacity(usage, owner, bytes) {
  if (usage.total + bytes > MAX_GLOBAL_STORAGE) throw new Error('bridge storage capacity is temporarily full')
  if ((usage.owners.get(owner) || 0) + bytes > MAX_OWNER_STORAGE) throw new Error('your temporary media storage limit has been reached')
}

async function resolvedPublicURL(value) {
  const safe = publicURL(value)
  if (!safe) return null
  const host = new URL(safe).hostname.replace(/^\[/, '').replace(/\]$/, '')
  if (net.isIP(host)) return { url: safe, addresses: [{ address: host, family: net.isIP(host) }] }
  let addresses
  try { addresses = await dns.lookup(host, { all: true, verbatim: true }) } catch { return null }
  if (!addresses.length || addresses.some(({ address }) => privateIPAddress(address))) return null
  return { url: safe, addresses }
}

async function checkedPublicURL(value) {
  return (await resolvedPublicURL(value))?.url || ''
}

async function validateSub2APIToken(token) {
  try {
    const result = await upstreamJSON('/v1/models', token, { timeoutMs: 15000 })
    return result.response.ok && Array.isArray(result.data?.data)
  } catch { return false }
}

async function fetchPublic(value, options = {}) {
  let current = String(value || '')
  for (let redirects = 0; redirects <= 5; redirects += 1) {
    const resolved = await resolvedPublicURL(current)
    if (!resolved) throw new Error('remote URL is not public')
    const safe = resolved.url
    const response = await requestPinnedPublic(safe, resolved.addresses, options)
    if (![301, 302, 303, 307, 308].includes(response.status)) return response
    const location = response.headers.get('location')
    try { await response.body?.cancel() } catch { /* Ignore a redirect body. */ }
    if (!location || redirects === 5) throw new Error('remote URL has too many redirects')
    try { current = new URL(location, safe).toString() } catch { throw new Error('remote URL redirect is invalid') }
  }
  throw new Error('remote URL has too many redirects')
}

function remoteSizeAllowed(headers, limit) {
  const length = Number(headers.get('content-length'))
  if (Number.isFinite(length) && length > limit) return false
  const range = String(headers.get('content-range') || '')
  const match = range.match(/\/([0-9]+)$/)
  return !(match && Number(match[1]) > limit)
}

function remoteContentType(headers, fallback) {
  const encoding = String(headers.get('content-encoding') || 'identity').toLowerCase()
  if (encoding !== 'identity') return ''
  const value = String(headers.get('content-type') || '').split(';', 1)[0].trim().toLowerCase()
  if (value && !value.startsWith('video/') && value !== 'application/octet-stream') return ''
  return value || fallback
}

async function streamRemote(res, remote, limit, fallbackType, headOnly = false, rangeProbe = false) {
  try {
    if (!remoteSizeAllowed(remote.headers, limit)) {
      if (!res.headersSent) json(res, 413, { error: { message: 'remote video exceeds delivery limit' } })
      else res.destroy()
      return
    }
    const contentType = remoteContentType(remote.headers, fallbackType)
    if (!contentType) {
      if (!res.headersSent) json(res, 502, { error: { message: 'provider returned a non-video response' } })
      else res.destroy()
      return
    }
    const responseHeaders = {
      'Content-Type': contentType, 'Cache-Control': 'private, no-store',
      'Accept-Ranges': 'bytes', 'Cross-Origin-Resource-Policy': 'cross-origin',
      'X-Content-Type-Options': 'nosniff', 'X-Meteor-Video-Cache': 'MISS',
    }
    for (const key of ['content-length', 'content-range']) if (remote.headers.get(key)) responseHeaders[key] = remote.headers.get(key)
    // A HEAD fallback probes only one byte. Present full object headers instead
    // of falsely reporting the one-byte probe as a one-byte video.
    let status = remote.status
    if (headOnly && rangeProbe) {
      const total = String(remote.headers.get('content-range') || '').match(/\/(\d+)$/)?.[1]
      delete responseHeaders['content-range']
      delete responseHeaders['content-length']
      if (total) responseHeaders['content-length'] = total
      status = 200
    }
    res.writeHead(status, responseHeaders)
    if (headOnly || !remote.body) { res.end(); return }
    const reader = remote.body.getReader()
    const cancel = () => { void reader.cancel().catch(() => {}) }
    res.once('close', cancel)
    let total = 0
    try {
      while (true) {
        const { value, done } = await reader.read()
        if (done) break
        total += value.byteLength
        if (total > limit || res.destroyed) { res.destroy(); return }
        if (!res.write(value)) await new Promise((resolve, reject) => {
          const finish = () => { res.removeListener('drain', drained); res.removeListener('close', closed) }
          const drained = () => { finish(); resolve() }
          const closed = () => { finish(); reject(new Error('download closed')) }
          res.once('drain', drained); res.once('close', closed)
        })
      }
      res.end()
    } finally {
      res.removeListener('close', cancel)
      await reader.cancel().catch(() => {})
      reader.releaseLock()
    }
  } catch { res.destroy() } finally {
    try { await remote.body?.cancel() } catch { /* a consumed stream may be locked */ }
  }
}

async function readResponseLimited(response, limit) {
  if (!remoteSizeAllowed(response.headers, limit)) {
    try { await response.body?.cancel() } catch { /* no bytes should be read */ }
    return null
  }
  if (!response.body) return Buffer.alloc(0)
  const reader = response.body.getReader()
  const chunks = []
  let total = 0
  try {
    while (true) {
      const { value, done } = await reader.read()
      if (done) break
      total += value.byteLength
      if (total > limit) return null
      chunks.push(Buffer.from(value))
    }
    return Buffer.concat(chunks, total)
  } finally { await reader.cancel().catch(() => {}); reader.releaseLock() }
}

function normalizeModel(model) {
  return String(model || '').trim()
}

function videoDurationRange(model) {
  if (['doubao-seedance-2.5', 'doubao-seedance-2.5-flash', 'doubao-seedance-2.6', 'doubao-seedance-2.6-flash'].includes(model)) return [4, 30]
  if (model === 'doubao-seedance-1.5-pro') return [4, 12]
  return [fzyKlingModels.has(model) ? 3 : 4, 15]
}

function fzyAllowedSeedanceResolutions(model) {
  if (model === 'doubao-seedance-2.6') return ['720p', '1080p', '4K']
  if (model === 'doubao-seedance-2.6-flash') return ['480p', '720p', '1080p']
  if (['doubao-seedance-2.0-fast', 'doubao-seedance-2.0-mini', 'doubao-seedance-2.5-flash'].includes(model)) return ['480p', '720p']
  if (['doubao-seedance-2.0', 'doubao-seedance-2.5'].includes(model)) return ['480p', '720p', '1080p', '4K']
  return null
}

function fzyExtractDraftTaskID(body) {
  const direct = String(body?.draft_task_id || body?.draftTaskId || body?.draft_task?.id || '').trim()
  if (direct) return direct
  if (Array.isArray(body?.content)) {
    const item = body.content.find((entry) => entry && String(entry.type || '').toLowerCase() === 'draft_task')
    const nested = String(item?.draft_task?.id || item?.id || '').trim()
    if (nested) return nested
  }
  return ''
}

function mcpResponse(id, result) {
  return { jsonrpc: '2.0', id, result }
}

function mcpError(id, code, message) {
  return { jsonrpc: '2.0', id: id ?? null, error: { code, message } }
}

function mcpToolError(message, structured = undefined) {
  return {
    content: [{ type: 'text', text: message }],
    ...(structured ? { structuredContent: structured } : {}),
    isError: true,
  }
}

function mcpToolResult(content, structured) {
  return { content, ...(structured ? { structuredContent: structured } : {}) }
}

const commonString = (description) => ({ type: 'string', description })

function toolsFor(profile) {
  const tools = [
    {
      name: 'create_image',
      description: 'Generate or edit an image through the configured Sub2API image channels. A successful result is billable; do not retry merely because a renderer failed.',
      inputSchema: {
        type: 'object', additionalProperties: false,
        required: ['model', 'prompt'],
        properties: {
          model: commonString('Exact image model configured for the user.'),
          prompt: commonString('Description of the image to generate.'),
          n: { type: 'integer', minimum: 1, maximum: 4, description: 'Number of images; defaults to 1.' },
          size: commonString('Output size such as 1024x1024 or 1536x1024.'),
          quality: commonString('Provider-supported quality.'),
          output_format: { type: 'string', enum: ['gif'], description: 'Optional GIF animation, only on enabled gpt-image-2.6 channels. One image, size auto, no references. Omit for a standard image.' },
          reference_material_ids: { type: 'array', maxItems: 4, items: commonString('Temporary material ID.') },
          force_new: { type: 'boolean', description: 'Compatibility flag; use only for an explicit new variation.' },
        },
      },
    },
    {
      name: 'create_material_upload',
      description: 'Create a short-lived direct upload for a local JPEG, PNG, or WebP reference image. PUT the exact bytes to upload_url, then pass material_id to create_image or create_video.',
      inputSchema: {
        type: 'object', additionalProperties: false,
        required: ['file_name', 'content_type', 'size_bytes'],
        properties: {
          file_name: commonString('Original file name including extension.'),
          content_type: commonString('image/jpeg, image/png, or image/webp.'),
          size_bytes: { type: 'integer', minimum: 1, description: 'Exact file size in bytes.' },
        },
      },
    },
    {
      name: 'create_video',
      description: 'Create an asynchronous Seedance, Doubao, or Kling video task through the Sub2API-compatible FZYinghe adapter. Poll get_video until success or failure.',
      inputSchema: {
        type: 'object', additionalProperties: false, required: ['prompt'],
        properties: {
          model: commonString('Exact authorized video model; defaults to doubao-seedance-2.0-fast.'),
          prompt: commonString('Video prompt, up to 1300 characters.'),
          duration: { type: 'integer', minimum: -1, maximum: 30, description: 'Duration in seconds (-1 lets supported Seedance models auto-select); allowed range depends on model, defaults to 5.' },
          resolution: { type: 'string', enum: ['480p', '720p', '1080p', '4K'] },
          aspect_ratio: { type: 'string', enum: ['16:9', '9:16', '1:1', '4:3', '3:4', '21:9', 'adaptive'] },
          mode: { type: 'string', enum: ['text_with_reference', 'start_end_frame', 'std', 'pro', '4k'] },
          audio: { type: 'boolean' },
          reference_images: { type: 'array', items: commonString('Public reference image/video URL.') },
          reference_material_ids: { type: 'array', items: commonString('Temporary material ID.') },
          start_image_url: commonString('Public start-frame image URL.'),
          end_image_url: commonString('Public end-frame image URL.'),
          start_material_id: commonString('Temporary start-frame material ID.'),
          end_material_id: commonString('Temporary end-frame material ID.'),
        },
      },
    },
    {
      name: 'get_video',
      description: 'Get a video task by task_id. Poll until status is SUCCESS or FAILURE; data.result_url is the playable URL on success.',
      inputSchema: {
        type: 'object', additionalProperties: false, required: ['task_id'],
        properties: { task_id: commonString('Public task ID returned by create_video.') },
      },
    },
  ]
  if (profile === 'image') return tools.filter((tool) => ['create_image', 'create_material_upload'].includes(tool.name))
  if (profile === 'video') return tools.filter((tool) => ['create_video', 'get_video', 'create_material_upload'].includes(tool.name))
  return tools
}

function instructions(profile) {
  if (profile === 'image') return 'Use the exact configured image model. Image requests are billable. Native image blocks in the result are authoritative; do not regenerate for display or download failures.'
  if (profile === 'video') return 'Use the exact configured video model. Create a task once, then poll get_video. Local references must be uploaded with create_material_upload first.'
  return 'Use the exact configured media model. Image requests are synchronous; video requests are asynchronous and must be polled.'
}

async function createMaterial(token, args) {
  const fileName = String(args?.file_name || '').trim()
  const contentType = String(args?.content_type || '').trim().toLowerCase()
  const sizeBytes = asInt(args?.size_bytes)
  const type = validImageType(fileName, contentType)
  if (!type) return mcpToolError('content_type must be image/jpeg, image/png, or image/webp and match file_name')
  if (sizeBytes <= 0 || sizeBytes > MAX_MATERIAL) return mcpToolError(`size_bytes must be between 1 and ${MAX_MATERIAL}`)
  if (!(await validateSub2APIToken(token))) return mcpToolError('API key is invalid or unavailable')
  return withStorageLock(async () => {
    const owner = ownerHash(token)
    ensureStorageCapacity(await storageUsage(), owner, sizeBytes)
    const id = randomId()
    const exp = Math.floor(Date.now() / 1000) + UPLOAD_TTL
    const meta = {
      id, kind: 'material', owner, fileName, contentType: type.type,
      extension: type.ext, sizeBytes, expiresAt: exp + MATERIAL_TTL, uploaded: false,
    }
    await writeJSONAtomic(path.join(MATERIAL_DIR, `${id}.json`), meta)
    return mcpToolResult([{ type: 'text', text: 'Upload the exact bytes with HTTP PUT to upload_url using the returned headers, then pass material_id to the media tool.' }], {
      material_id: id,
      upload_url: assetURL(id, exp, 'upload'),
      method: 'PUT',
      headers: { 'Content-Type': type.type },
      expires_at: exp,
    })
  })
}

async function materialFor(token, id) {
  const meta = await readMeta(String(id || ''))
  if (!meta || meta.kind !== 'material' || meta.owner !== ownerHash(token)) throw new Error('material_id is invalid, expired, or belongs to another user')
  if (meta.expiresAt < Math.floor(Date.now() / 1000)) throw new Error('material_id has expired')
  if (!meta.uploaded) throw new Error('material upload is not complete')
  const file = dataPath(meta)
  const stat = await fs.stat(file)
  if (stat.size !== meta.sizeBytes) throw new Error('material size does not match upload request')
  return { meta, file, url: assetURL(meta.id, meta.expiresAt, 'read', meta.fileName) }
}

function imageDataURL(buffer, contentType) {
  return `data:${contentType};base64,${buffer.toString('base64')}`
}

async function storeOutput(buffer, contentType, owner) {
  if (!buffer.length || buffer.length > MAX_OUTPUT) throw new Error('generated asset exceeds delivery limit')
  return withStorageLock(async () => {
    ensureStorageCapacity(await storageUsage(), owner, buffer.length)
    const id = randomId()
    const exp = Math.floor(Date.now() / 1000) + OUTPUT_TTL
    const meta = { id, kind: 'generated', owner, contentType, sizeBytes: buffer.length, expiresAt: exp, sourceURL: '' }
    await fs.writeFile(path.join(ASSET_DIR, `${id}.bin`), buffer, { mode: 0o600 })
    await writeJSONAtomic(path.join(ASSET_DIR, `${id}.json`), meta)
    return { id, expiresAt: exp, url: assetURL(id, exp, 'read') }
  })
}

async function storeRemoteVideo(sourceURL, owner, outputExpiresAt = 0) {
  const safe = await checkedPublicURL(sourceURL)
  if (!safe) throw new Error('provider returned an invalid video URL')
  return withStorageLock(async () => {
    ensureStorageCapacity(await storageUsage(), owner, 1)
    const id = randomId()
    const now = Math.floor(Date.now() / 1000)
    const exp = outputExpiresAt > 0 ? Math.min(now + OUTPUT_TTL, outputExpiresAt) : now + OUTPUT_TTL
    if (exp <= now) throw new Error('视频下载已到期，请使用已保存的本地文件')
    const meta = { id, kind: 'remote-video', owner, contentType: 'video/mp4', sizeBytes: 1, expiresAt: exp, sourceURL: safe }
    await writeJSONAtomic(path.join(ASSET_DIR, `${id}.json`), meta)
    const linkExpiresAt = Math.min(exp, Math.floor(Date.now() / 1000) + DELIVERY_URL_TTL)
    return { id, expiresAt: linkExpiresAt, url: assetURL(id, linkExpiresAt, 'read') }
  })
}

async function renewTaskDelivery(taskMeta, sourceURL, owner) {
  const now = Math.floor(Date.now() / 1000)
  const outputExpiresAt = taskMeta.model === 'tencent-mps-superres' ? Number(taskMeta.outputExpiresAt) : 0
  if (taskMeta.model === 'tencent-mps-superres' && (!Number.isSafeInteger(outputExpiresAt) || outputExpiresAt <= now)) throw new Error('视频下载已到期，请使用已保存的本地文件')
  let meta = null
  try {
    const url = new URL(String(taskMeta?.deliveryURL || ''))
    const id = decodeURIComponent(url.pathname.slice('/mcp/assets/'.length))
    if (url.origin === new URL(PUBLIC_BASE_URL).origin && url.pathname.startsWith('/mcp/assets/') && safeId(id)) {
      const candidate = await readMeta(id)
      if (candidate?.kind === 'remote-video' && candidate.owner === owner && candidate.expiresAt > now) meta = candidate
    }
  } catch { /* An old task can safely acquire new signed metadata. */ }
  if (meta) {
    if (outputExpiresAt > 0 && meta.expiresAt > outputExpiresAt) {
      meta.expiresAt = outputExpiresAt
      await writeJSONAtomic(path.join(ASSET_DIR, `${meta.id}.json`), meta)
    }
    const expiresAt = Math.min(meta.expiresAt, now + DELIVERY_URL_TTL)
    if (!taskMeta.deliveryURL || Number(taskMeta.deliveryExpiresAt) <= now + DELIVERY_RENEW_WINDOW) {
      taskMeta.deliveryURL = assetURL(meta.id, expiresAt, 'read')
      taskMeta.deliveryExpiresAt = expiresAt
    }
    return { taskMeta, meta }
  }
  const delivery = await storeRemoteVideo(sourceURL, owner, outputExpiresAt)
  taskMeta.deliveryURL = delivery.url
  taskMeta.deliveryExpiresAt = delivery.expiresAt
  return { taskMeta, meta: await readMeta(delivery.id) }
}

async function freezeMpsOutputExpiry(taskID, taskMeta, model, token, tokenUsage, duration) {
  if (model !== 'tencent-mps-superres') return taskMeta
  return withStorageLock(async () => {
    let current = taskMeta || {}
    try { current = JSON.parse(await fs.readFile(taskMetaPath(taskID), 'utf8')) } catch { /* First completion writes the durable deadline. */ }
    if (current.owner && current.owner !== ownerHash(token)) throw new Error('视频任务不存在')
    let changed = false
    if (!Number.isSafeInteger(current.outputExpiresAt) || current.outputExpiresAt <= 0) {
      const now = Math.floor(Date.now() / 1000)
      current = { ...current, id: taskID, model, owner: ownerHash(token), completedAt: now * 1000, outputExpiresAt: now + OUTPUT_TTL }
      changed = true
    }
    if (tokenUsage?.completion_tokens > 0 && !(current.completedTokenUsage?.completion_tokens > 0)) {
      current.completedTokenUsage = tokenUsage
      changed = true
    }
    if (duration > 0 && !current.completedDuration) { current.completedDuration = duration; changed = true }
    if (changed) await writeJSONAtomic(taskMetaPath(taskID), current)
    return current
  })
}

function expiredMpsStatus(taskID, taskMeta, billingOnly) {
  // Download expiry is not provider failure. Keep real observed usage for a
  // late billing reconciler; an absent token count remains absent, never zero.
  return { id: taskID, status: 'done', model: 'tencent-mps-superres', result_expired: true,
    expires_at: new Date(taskMeta.outputExpiresAt * 1000).toISOString(),
    video: { ...(billingOnly ? { url: `/v1/videos/${encodeURIComponent(taskID)}/content` } : {}), ...(taskMeta.completedDuration ? { duration: taskMeta.completedDuration } : {}) },
    ...(taskMeta.completedTokenUsage ? { provider_token_usage: taskMeta.completedTokenUsage } : {}) }
}

async function persistTaskDelivery(taskID, taskMeta) {
  if (taskMeta.model !== 'tencent-mps-superres') return writeJSONAtomic(taskMetaPath(taskID), taskMeta)
  return withStorageLock(async () => {
    let current = {}
    try { current = JSON.parse(await fs.readFile(taskMetaPath(taskID), 'utf8')) } catch { /* The completion checkpoint already supplied a deadline. */ }
    const merged = { ...current, ...taskMeta,
      completedAt: current.completedAt || taskMeta.completedAt,
      outputExpiresAt: current.outputExpiresAt || taskMeta.outputExpiresAt,
      ...(current.completedTokenUsage?.completion_tokens > 0 ? { completedTokenUsage: current.completedTokenUsage } : {}) }
    await writeJSONAtomic(taskMetaPath(taskID), merged)
  })
}

async function upstreamJSON(pathname, token, options = {}) {
  const headers = new Headers(options.headers || {})
  headers.set('Accept', 'application/json')
  if (token) headers.set('Authorization', `Bearer ${token}`)
  if (options.body !== undefined && !headers.has('Content-Type')) headers.set('Content-Type', 'application/json')
  const response = await fetch(`${SUB2API_URL}${pathname}`, {
    method: options.method || (options.body === undefined ? 'GET' : 'POST'), headers,
    body: options.body === undefined ? undefined : (typeof options.body === 'string' ? options.body : JSON.stringify(options.body)),
    signal: AbortSignal.timeout(options.timeoutMs || 120000),
  })
  const buffer = await readResponseLimited(response, options.maxResponseBytes || MAX_CONTROL_JSON)
  if (!buffer) throw new Error('upstream response exceeded safe delivery limit; do not retry generation automatically')
  const data = parseJSON(buffer)
  return { response, buffer, data }
}

async function createImage(token, args) {
  const model = String(args?.model || '').trim()
  const prompt = String(args?.prompt || '').trim()
  const n = args?.n === undefined ? 1 : asInt(args.n)
  if (!model || !prompt) return mcpToolError('model and prompt are required')
  if (n < 1 || n > 4) return mcpToolError('n must be between 1 and 4')
  const refs = Array.isArray(args?.reference_material_ids) ? args.reference_material_ids : []
  if (refs.length > 4) return mcpToolError('reference_material_ids supports at most 4 images')
  const format = args?.output_format
  if (format !== undefined && format !== 'gif') return mcpToolError('output_format supports only gif; omit for a standard image')
  if (format === 'gif') {
    if (n !== 1 || refs.length || (args.size && args.size !== 'auto')) return mcpToolError('GIF supports one image, size auto, without reference images')
    const capability = await upstreamJSON(`/v1/images/capabilities?model=${encodeURIComponent(model)}`, token)
    if (!capability.response.ok || !capability.data?.output_formats?.includes('gif')) return mcpToolError('GIF is not available for this API key and model')
  }

  let result
  try {
    if (refs.length) {
      const form = new FormData()
      form.append('model', model)
      form.append('prompt', prompt)
      form.append('n', String(n))
      form.append('response_format', 'b64_json')
      if (args.size) form.append('size', String(args.size))
      if (args.quality) form.append('quality', String(args.quality))
      for (const id of refs) {
        const material = await materialFor(token, id)
        const bytes = await fs.readFile(material.file)
        const actual = detectImageType(bytes)
        if (actual !== material.meta.contentType) throw new Error('uploaded material content does not match its declared type')
        form.append('image', new Blob([bytes], { type: material.meta.contentType }), material.meta.fileName)
      }
      const response = await fetch(`${SUB2API_URL}/v1/images/edits`, {
        method: 'POST', headers: { Authorization: `Bearer ${token}`, Accept: 'application/json' }, body: form,
        signal: AbortSignal.timeout(IMAGE_UPSTREAM_TIMEOUT_MS),
      })
      const buffer = await readResponseLimited(response, MAX_IMAGE_JSON)
      if (!buffer) throw new Error('Image response exceeded safe delivery limit; it may still be billed, do not retry automatically')
      result = { response, buffer, data: parseJSON(buffer) }
    } else {
      result = await upstreamJSON('/v1/images/generations', token, {
        method: 'POST', body: {
          model, prompt, n, response_format: 'b64_json',
          ...(format === 'gif' ? { output_format: 'gif', size: 'auto', prompt: `${prompt}\n\nCreate a looping animated GIF with multiple distinct frames showing the requested motion. Return the animated GIF file itself, not a static image or a sprite sheet.` } : {}),
          ...(args.size ? { size: String(args.size) } : {}),
          ...(args.quality ? { quality: String(args.quality) } : {}),
        }, timeoutMs: IMAGE_UPSTREAM_TIMEOUT_MS, maxResponseBytes: MAX_IMAGE_JSON,
      })
    }
  } catch (error) {
    if (error?.name === 'TimeoutError' || error?.name === 'AbortError') {
      return mcpToolError('Image request timed out while waiting for Sub2API. It may still complete and be billed; do not retry automatically.')
    }
    throw error
  }
  if (!result.response.ok) return mcpToolError(`Sub2API image request returned HTTP ${result.response.status}: ${String(result.buffer).slice(0, 800)}`)
  const rows = Array.isArray(result.data?.data) ? result.data.data.slice(0, 4) : []
  if (!rows.length) return mcpToolError('Sub2API returned no image output; do not retry automatically')
  const content = []
  const images = []
  const markdown = []
  const warnings = []
  for (let index = 0; index < rows.length; index += 1) {
    const row = rows[index] || {}
    let bytes = Buffer.alloc(0)
    let mime = 'image/png'
    if (typeof row.b64_json === 'string' && row.b64_json) {
      const raw = row.b64_json.replace(/^data:[^;]+;base64,/, '')
      if (raw.length > Math.ceil(MAX_OUTPUT / 3) * 4 + 4) continue
      bytes = Buffer.from(raw, 'base64')
      mime = row.b64_json.startsWith('data:image/jpeg') ? 'image/jpeg' : row.b64_json.startsWith('data:image/webp') ? 'image/webp' : 'image/png'
    } else if (typeof row.url === 'string' && row.url) {
      const imageURL = await checkedPublicURL(row.url)
      if (!imageURL) continue
      const fetched = await fetchPublic(imageURL, { signal: AbortSignal.timeout(30000) })
      if (!fetched.ok) { await fetched.body?.cancel().catch(() => {}); continue }
      const declared = String(fetched.headers.get('content-type') || '').split(';', 1)[0].trim().toLowerCase()
      if (declared && declared !== 'application/octet-stream' && !declared.startsWith('image/')) { await fetched.body?.cancel().catch(() => {}); continue }
      const array = await readResponseLimited(fetched, MAX_OUTPUT)
      if (!array) continue
      bytes = array
      mime = declared || 'image/png'
    }
    const detected = detectImageType(bytes)
    if (!detected || !bytes.length || bytes.length > MAX_OUTPUT || !mime.startsWith('image/')) continue
    if (mime !== detected && mime !== 'image/png') continue
    mime = detected
    if (format === 'gif' && mime !== 'image/gif') warnings.push(`Image ${index + 1} was returned as ${mime}; the original file is preserved. Do not regenerate automatically.`)
    content.push({ type: 'image', data: bytes.toString('base64'), mimeType: mime })
    const image = { index: index + 1, mime_type: mime, revised_prompt: row.revised_prompt || undefined }
    try {
      const asset = await storeOutput(bytes, mime, ownerHash(token))
      content.push({ type: 'resource_link', uri: asset.url, name: `generated-image-${index + 1}`, title: `Generated image ${index + 1}`, mimeType: mime })
      Object.assign(image, { url: asset.url, expires_at: asset.expiresAt })
      markdown.push(`![Generated image ${index + 1}](${asset.url})\n\n[Open or download original image ${index + 1}](${asset.url})`)
    } catch (error) {
      log('image_link_unavailable', { error: error?.message || String(error) })
      markdown.push(`Generated image ${index + 1} is available in the native image block; the temporary download link is unavailable.`)
    }
    images.push(image)
  }
  if (!images.length) return mcpToolError('The image request completed but its output could not be delivered; do not resubmit automatically')
  const structured = {
    status: 'SUCCESS', delivery_status: 'READY', model, count: images.length, images,
    ...(format === 'gif' ? { requested_format: 'gif', format_matched: warnings.length === 0 } : {}),
    ...(warnings.length ? { warnings } : {}),
    final_response_required: true, final_response_markdown: [...warnings, ...markdown].join('\n\n'),
  }
  content.push({ type: 'text', text: warnings.length ? warnings.join('\n') : 'Image generation succeeded. Native image blocks are the authoritative inline preview. A download link may be unavailable when temporary storage is full; do not call create_image again for delivery problems.' })
  return mcpToolResult(content, structured)
}

async function resolveReferenceURLs(token, ids) {
  const output = []
  for (const id of Array.isArray(ids) ? ids : []) output.push((await materialFor(token, id)).url)
  return output
}

async function createVideo(token, args) {
  const prompt = String(args?.prompt || '').trim()
  if (!prompt) return mcpToolError('prompt is required')
  const model = normalizeModel(args?.model || 'doubao-seedance-2.0-fast')
  if (!fzyDoubaoModels.has(model) && !fzyKlingModels.has(model)) return mcpToolError(`unsupported video model: ${model}`)
  if (prompt.length > 1300) return mcpToolError('prompt must not exceed 1300 characters')
  const duration = args?.duration === undefined ? 5 : asInt(args.duration)
  const [minimumDuration, maximumDuration] = videoDurationRange(model)
  if (duration < minimumDuration || duration > maximumDuration) return mcpToolError(`duration must be between ${minimumDuration} and ${maximumDuration} seconds`)
  const rawReferences = [...(Array.isArray(args?.reference_images) ? args.reference_images.map(String) : [])]
  rawReferences.push(...await resolveReferenceURLs(token, args?.reference_material_ids))
  if (rawReferences.length > 9) return mcpToolError('reference_images supports at most 9 assets')
  const parsedReferences = rawReferences.map(splitReference)
  const referenceImages = []
  for (const { prefix, url } of parsedReferences) {
    const safe = await checkedPublicURL(url)
    if (!safe) return mcpToolError('reference URLs must be public HTTP/HTTPS URLs')
    referenceImages.push(prefix === 'reference' ? safe : `${prefix}:${safe}`)
  }
  let startURL = splitReference(String(args?.start_image_url || '').trim()).url
  let endURL = splitReference(String(args?.end_image_url || '').trim()).url
  if (args?.start_material_id) startURL = (await materialFor(token, args.start_material_id)).url
  if (args?.end_material_id) endURL = (await materialFor(token, args.end_material_id)).url
  if (startURL && !(startURL = await checkedPublicURL(startURL))) return mcpToolError('reference URLs must be public HTTP/HTTPS URLs')
  if (endURL && !(endURL = await checkedPublicURL(endURL))) return mcpToolError('reference URLs must be public HTTP/HTTPS URLs')
  const payload = {
    model, prompt, duration,
    ...(args?.resolution ? { resolution: String(args.resolution) } : {}),
    ...(args?.aspect_ratio ? { aspect_ratio: String(args.aspect_ratio) } : {}),
    ...(args?.mode ? { mode: String(args.mode) } : {}),
    ...(args?.audio !== undefined ? { audio: Boolean(args.audio) } : {}),
    reference_images: referenceImages,
    ...(startURL ? { start_image_url: startURL } : {}),
    ...(endURL ? { end_image_url: endURL } : {}),
  }
  const result = await upstreamJSON('/v1/videos/generations', token, { method: 'POST', body: payload, timeoutMs: 120000 })
  if (!result.response.ok) return mcpToolError(`Sub2API video request returned HTTP ${result.response.status}: ${String(result.buffer).slice(0, 800)}`)
  const taskID = first(result.data?.id, result.data?.request_id, result.data?.task_id, result.data?.data?.id, result.data?.data?.request_id)
  if (!taskID) return mcpToolError('Sub2API accepted the request but returned no task id; do not retry automatically')
  let billing = null
  try {
    const encoded = result.response.headers.get('x-meteor-video-billing') || ''
    if (encoded && encoded.length < 4096) billing = JSON.parse(Buffer.from(encoded, 'base64url').toString('utf8'))
  } catch { /* Older Sub2API releases do not provide a pricing snapshot. */ }
  const structured = { task_id: taskID, id: taskID, status: 'PENDING', model, raw: result.data,
    ...(result.data?.stage ? { stage: result.data.stage, asset_progress: result.data.asset_progress } : {}),
    ...(billing ? { billing } : {}) }
  return mcpToolResult([{ type: 'text', text: JSON.stringify(structured) }], structured)
}

function mapVideoStatus(taskID, raw) {
  const rawStatus = String(first(raw?.status, raw?.data?.status, raw?.task_status, raw?.data?.task_status)).toLowerCase()
  const url = first(raw?.video?.url, raw?.data?.video?.url, raw?.result_url, raw?.data?.result_url, raw?.url, raw?.data?.url)
  const failure = first(raw?.error?.message, raw?.data?.error?.message, raw?.fail_reason, raw?.data?.fail_reason, raw?.message)
  const tokenUsage = videoTokenUsage(raw)
  let status = 'IN_PROGRESS'
  if (['done', 'success', 'succeeded', 'completed', 'succeed'].includes(rawStatus) || url) status = 'SUCCESS'
  if (['failed', 'failure', 'cancelled', 'canceled', 'error'].includes(rawStatus)) status = 'FAILURE'
  return {
    task_id: taskID, id: taskID, status,
    ...(raw?.stage ? { stage: raw.stage, asset_progress: raw.asset_progress } : {}),
    data: { task_id: taskID, id: taskID, status, result_url: url || undefined, video_url: url || undefined, fail_reason: failure || undefined, token_usage: tokenUsage,
      ...(raw?.stage ? { stage: raw.stage, asset_progress: raw.asset_progress } : {}), raw },
    raw,
  }
}

async function getVideo(token, taskID) {
  if (!taskID) return mcpToolError('task_id is required')
  const result = await upstreamJSON(`/v1/videos/generations/${encodeURIComponent(taskID)}`, token, { timeoutMs: 60000 })
  if (!result.response.ok) return mcpToolError(`Sub2API video status returned HTTP ${result.response.status}: ${String(result.buffer).slice(0, 800)}`)
  const structured = mapVideoStatus(taskID, result.data || {})
  if (structured.status === 'SUCCESS') {
    // Sub2API replaces video.url with a relative, authenticated content path.
    // Its successful status lookup has already checked this user's API key and
    // task binding. The provider adapter also keeps a short-lived signed URL
    // for the same task, which MCP clients can open without a Bearer header.
    try {
      const meta = JSON.parse(await fs.readFile(taskMetaPath(taskID), 'utf8'))
      let url = new URL(String(meta.deliveryURL || ''))
      const id = decodeURIComponent(url.pathname.slice('/mcp/assets/'.length))
      if (meta.id === taskID && url.origin === new URL(PUBLIC_BASE_URL).origin &&
          url.pathname.startsWith('/mcp/assets/') && safeId(id)) {
        const now = Math.floor(Date.now() / 1000)
        if (Number(meta.deliveryExpiresAt) <= now + DELIVERY_RENEW_WINDOW) {
          // The preceding Sub2API lookup authenticated this exact task for the
          // caller. Renew only the task's existing local asset, never a raw URL
          // supplied by a client and never by submitting another generation.
          const asset = await readMeta(id)
          if (asset?.kind === 'remote-video' && asset.expiresAt > now) {
            meta.deliveryExpiresAt = Math.min(asset.expiresAt, now + DELIVERY_URL_TTL)
            meta.deliveryURL = assetURL(id, meta.deliveryExpiresAt, 'read')
            await persistTaskDelivery(taskID, meta)
            url = new URL(meta.deliveryURL)
          }
        }
        if (Number(meta.deliveryExpiresAt) > now && verifyAssetQuery(id, url.searchParams, 'read')) {
          structured.data.result_url = url.toString()
          structured.data.video_url = url.toString()
        }
      }
    } catch { /* Older tasks may not have a signed delivery URL. */ }
    if (structured.data.result_url?.startsWith('/') && !structured.data.result_url.startsWith('//')) {
      const publicURL = new URL(structured.data.result_url, PUBLIC_BASE_URL).toString()
      structured.data.result_url = publicURL
      structured.data.video_url = publicURL
    }
  }
  return mcpToolResult([{ type: 'text', text: JSON.stringify(structured) }], structured)
}

async function callTool(token, name, args) {
  try {
    if (name === 'create_material_upload') return await createMaterial(token, args)
    if (name === 'create_image') {
      if (activeImageRequests >= 1) return mcpToolError('Image service is busy; no request was submitted or charged. Please try again shortly.')
      activeImageRequests++
      try { return await createImage(token, args) } finally { activeImageRequests-- }
    }
    if (name === 'create_video') return await createVideo(token, args)
    if (name === 'get_video') return await getVideo(token, String(args?.task_id || '').trim())
    return mcpToolError(`unknown tool: ${name}`)
  } catch (error) {
    log('tool_error', { tool: name, error: error?.message || String(error) })
    return mcpToolError(error?.message || 'media bridge request failed')
  }
}

async function handleMCP(req, res, profile) {
  const token = canonicalSub2APIToken(requireBearer(req, res))
  if (!token) return
  let body
  try { body = parseJSON(await readRequest(req)) } catch (error) {
    json(res, error.statusCode || 400, mcpError(null, -32700, error.message || 'invalid JSON-RPC request'))
    return
  }
  if (!body || body.jsonrpc !== '2.0' || !body.method) {
    json(res, 200, mcpError(body?.id, -32600, 'invalid JSON-RPC request'))
    return
  }
  if (body.id === undefined || body.id === null) { res.writeHead(202); res.end(); return }
  if (body.method === 'initialize') {
    json(res, 200, mcpResponse(body.id, {
      protocolVersion: '2025-06-18', capabilities: { tools: { listChanged: false } },
      serverInfo: { name: profile === 'image' ? 'new-api-image' : 'new-api-video', version: process.env.MCP_SERVER_VERSION || 'meteor-mcp-bridge' },
      instructions: instructions(profile),
    }))
    return
  }
  if (body.method === 'ping') { json(res, 200, mcpResponse(body.id, {})); return }
  if (body.method === 'tools/list') { json(res, 200, mcpResponse(body.id, { tools: toolsFor(profile) })); return }
  if (body.method === 'tools/call') {
    const name = String(body.params?.name || '')
    if (!toolsFor(profile).some((tool) => tool.name === name)) {
      json(res, 200, mcpError(body.id, -32602, 'tool is not available on this MCP endpoint'))
      return
    }
    const result = await callTool(token, name, body.params?.arguments || {})
    json(res, 200, mcpResponse(body.id, result))
    return
  }
  json(res, 200, mcpError(body.id, -32601, 'method not found'))
}

function verifyAssetQuery(id, query, op) {
  const exp = Number(query.get('exp'))
  const sig = query.get('sig') || ''
  if (!Number.isSafeInteger(exp) || exp < Math.floor(Date.now() / 1000) || !sig) return false
  const expected = assetSignature(id, exp, op)
  const supplied = Buffer.from(sig)
  const wanted = Buffer.from(expected)
  if (supplied.length !== wanted.length) return false
  return crypto.timingSafeEqual(supplied, wanted)
}

function claimVideoRequest(req) {
  const head = req.method === 'HEAD'
  if (head ? activeVideoHeads >= 2 : activeVideoDownloads >= 8) return null
  if (head) activeVideoHeads++; else activeVideoDownloads++
  let released = false
  return () => {
    if (released) return
    released = true
    if (head) activeVideoHeads--; else activeVideoDownloads--
  }
}

async function handleAsset(req, res, parsed) {
  let id
  try { id = decodeURIComponent(parsed.pathname.slice('/mcp/assets/'.length).split('/')[0]) } catch {
    text(res, 404, 'Not found'); return
  }
  const op = parsed.searchParams.get('op') || 'read'
  if (!safeId(id) || !['read', 'upload'].includes(op) || !verifyAssetQuery(id, parsed.searchParams, op)) { text(res, 404, 'Not found'); return }
  const meta = await readMeta(id)
  if (!meta || meta.expiresAt < Math.floor(Date.now() / 1000)) { text(res, 404, 'Not found'); return }
  if (op === 'upload') {
    if (req.method !== 'PUT' || meta.kind !== 'material' || meta.uploaded) { text(res, 404, 'Not found'); return }
    // A single bridge process can receive concurrent PUTs for the same
    // presigned URL. Claim the URL before consuming the body so only one
    // request can complete, while a failed request releases the claim.
    if (uploadLocks.has(id)) { text(res, 404, 'Not found'); return }
    if (activeUploads >= 2) { text(res, 429, 'Upload service is busy; retry shortly'); return }
    uploadLocks.add(id)
    activeUploads++
    const type = String(req.headers['content-type'] || '').split(';', 1)[0].toLowerCase()
    try {
      if (type !== meta.contentType) { text(res, 415, 'Content-Type does not match upload request'); return }
      const body = await readRequest(req, meta.sizeBytes + 1)
      if (body.length !== meta.sizeBytes) { text(res, 400, 'Content-Length does not match upload request'); return }
      if (detectImageType(body) !== meta.contentType) { text(res, 400, 'Uploaded bytes are not a valid image of the declared type'); return }
      const target = dataPath(meta)
      const temp = `${target}.${process.pid}.${randomId()}.tmp`
      await fs.writeFile(temp, body, { mode: 0o600 })
      await fs.rename(temp, target)
      meta.uploaded = true
      await writeJSONAtomic(path.join(MATERIAL_DIR, `${id}.json`), meta)
      res.writeHead(200, { 'Content-Length': '0', 'Cache-Control': 'no-store' }); res.end()
    } catch (error) { json(res, error.statusCode || 500, { error: error.message || 'upload failed' })
    } finally { uploadLocks.delete(id); activeUploads-- }
    return
  }
  if (req.method !== 'GET' && req.method !== 'HEAD') { text(res, 405, 'Method not allowed'); return }
  if (meta.kind === 'material' && !meta.uploaded) { text(res, 404, 'Not found'); return }
  if (meta.kind === 'remote-video') {
    const releaseVideo = claimVideoRequest(req)
    if (!releaseVideo) { text(res, 429, 'Video downloads are busy; retry shortly', { 'Retry-After': '3' }); return }
    const lifetime = requestLifetime(req, res)
    try {
      const cached = await videoCache.acquire(meta)
      if (cached) { await serveCachedVideo(req, res, cached); return }
      // Keep first-byte latency unchanged: a cold download streams at once,
      // while one deduplicated background fill prepares subsequent reads.
      // Only one full fill is allowed globally and busy tasks do not queue.
      if (req.method === 'GET') void videoCache.ensure(meta).catch(() => {})
      if (lifetime.signal.aborted || res.destroyed) return
      const headers = {}
      if (req.headers.range) {
        if (!/^bytes=\d*-\d*$/.test(req.headers.range)) { text(res, 416, 'Only one byte range is supported'); return }
        headers.Range = req.headers.range
      }
      const { response: remote, rangeProbe = false } = req.method === 'HEAD'
        ? await fetchVideoHead(fetchPublic, meta.sourceURL, { headers, signal: lifetime.signal })
        : { response: await fetchPublic(meta.sourceURL, { headers, signal: lifetime.signal }) }
      if (!remote.ok && remote.status !== 206) {
        await remote.body?.cancel().catch(() => {})
        text(res, remote.status === 416 ? 416 : 502, 'Video source unavailable or expired; do not regenerate automatically'); return
      }
      await streamRemote(res, remote, MAX_REMOTE_VIDEO, meta.contentType, req.method === 'HEAD', rangeProbe)
    } catch { if (!res.destroyed && !res.headersSent) text(res, 502, 'Video source unavailable or expired; do not regenerate automatically')
    } finally { lifetime.close(); releaseVideo() }
    return
  }
  const file = dataPath(meta)
  try {
    const stat = await fs.stat(file)
    res.writeHead(200, {
      'Content-Type': meta.contentType, 'Content-Length': stat.size, 'Content-Disposition': `inline; filename="generated-${id}.${({ 'image/gif': 'gif', 'image/png': 'png', 'image/jpeg': 'jpg', 'image/webp': 'webp' })[meta.contentType] || 'bin'}"`,
      'Cache-Control': 'private, max-age=300', 'Cross-Origin-Resource-Policy': 'cross-origin',
      'Access-Control-Allow-Origin': '*', 'X-Content-Type-Options': 'nosniff',
    })
    if (req.method === 'HEAD') { res.end(); return }
    fsc.createReadStream(file).pipe(res)
  } catch { text(res, 404, 'Not found') }
}

function extractReferenceURLs(body) {
  const values = []
  const add = (value, kind) => {
    if (Array.isArray(value)) value.forEach(item => add(item, kind))
    else if (typeof value === 'string' && value.trim()) values.push(kind ? `${kind}:${value.trim()}` : value.trim())
    else if (value && typeof value === 'object') add(value.url || value.image_url || value.video_url || value.audio_url, kind)
  }
  add(body?.reference_images); add(body?.images); add(body?.image)
  add(body?.video_list, 'video')
  for (const item of Array.isArray(body?.content) ? body.content : []) {
    const kind = item?.type?.match(/^(image|video|audio)_url$/)?.[1]
    if (kind) add(item[item.type], item.role === 'first_frame' ? 'start' : item.role === 'last_frame' ? 'end' : kind)
  }
  return [...new Set(values)]
}

function splitReference(value) {
  const raw = String(value || '').trim()
  const match = raw.match(/^(reference|start|end|image|video|audio):(.+)$/i)
  if (!match) return { prefix: 'reference', url: raw }
  return { prefix: match[1].toLowerCase(), url: match[2].trim() }
}

function referenceExtension(value) {
  try {
    const parsed = new URL(String(value || ''))
    const named = parsed.searchParams.get('name') || parsed.searchParams.get('filename') || ''
    return path.extname(named || parsed.pathname).toLowerCase()
  } catch { return '' }
}

function normalizedReferences(values) {
  return values.map(splitReference).map(({ prefix, url }) => {
    const safe = publicURL(url)
    return safe ? { prefix, url: safe } : null
  }).filter(Boolean)
}

function fzyReferenceKind({ prefix, url }) {
  if (['image', 'video', 'audio'].includes(prefix)) return prefix
  const ext = referenceExtension(url)
  return ['.mp4', '.mov', '.webm', '.m4v'].includes(ext) ? 'video' : ['.mp3', '.wav'].includes(ext) ? 'audio' : 'image'
}

function fzyReferenceLimits(model) {
  if (model === 'doubao-seedance-2.5' || model === 'doubao-seedance-2.6') return { image: 30, video: 10, audio: 10, total: 50 }
  if (model === 'doubao-seedance-2.6-flash') return { image: 10, video: 5, audio: 5, total: 20 }
  if (fzyDoubaoModels.has(model)) return { image: 9, video: 3, audio: 3, total: 15 }
  if (model === 'MiniMax-H3') return { total: 10 }
  return { total: 9 }
}

async function validateFzyReferences(body) {
  const model = normalizeModel(body?.model)
  const limits = fzyReferenceLimits(model)
  const refURLs = extractReferenceURLs(body)
  if (refURLs.length > limits.total) return false
  if (limits.image !== undefined) {
    const counts = { image: 0, video: 0, audio: 0 }
    for (const raw of refURLs) {
      const kind = fzyReferenceKind(splitReference(raw))
      counts[kind] = (counts[kind] || 0) + 1
    }
    if (counts.image > limits.image || counts.video > limits.video || counts.audio > limits.audio) return false
  }
  const values = [
    ...refURLs,
    String(body?.start_image_url || '').trim(),
    String(body?.end_image_url || '').trim(),
    ...(model === 'tencent-mps-superres' ? [String(body?.url || '').trim()] : []),
  ].filter(Boolean).map((value) => splitReference(value).url)
  for (const value of values) {
    if (value.length > 8192 || !(await checkedPublicURL(value))) return false
  }
  return true
}

function fzyTaskEndpoint(model, id = '') {
  const base = `${FZYINGHE_BASE_URL}`
  // The legacy adapter has two vendor APIs: ordinary Seedance/Kling tasks use
  // /video/generation/tasks, while token-billed Doubao models use the v3 task
  // endpoint. Keep this split for both creation and status polling.
  const pathPart = !id && model === 'tencent-mps-superres' ? '/video/generation/passthrough/tasks' : fzyDoubaoModels.has(normalizeModel(model)) ? '/v3/video/tasks' : '/video/generation/tasks'
  return `${base}${pathPart}${id ? `/${encodeURIComponent(id)}` : ''}`
}

function normalizedResolution(model, value) {
  const resolution = String(value || '').trim().toLowerCase()
  if (model === 'MiniMax-H3') return resolution === '2k' ? '2K' : resolution === '768p' || !resolution ? '768P' : resolution
  if (model === 'tencent-mps-superres') return resolution || '1080p'
  if (resolution === '4k') return '4K'
  if (resolution) return resolution
  return fzyKlingModels.has(model) ? '1080p' : '720p'
}

function buildFzyBody(body) {
  const model = normalizeModel(body?.model)
  if (model === 'tencent-mps-superres') return { model, url: String(body.url || '').trim(), resolution: normalizedResolution(model, body.resolution), frameRate: Number(body.frameRate ?? body.frame_rate), ...(body.sourceDurationSeconds !== undefined ? { sourceDurationSeconds: Number(body.sourceDurationSeconds) } : {}) }
  const prompt = String(body?.prompt || '').trim()
  const duration = asInt(body?.duration, 5) || 5
  const resolution = normalizedResolution(model, body?.resolution)
  const ratio = String(body?.aspect_ratio || (fzyKlingModels.has(model) ? '16:9' : '9:16'))
  const refs = normalizedReferences(extractReferenceURLs(body))
  const startRef = splitReference(body?.start_image_url || '')
  const endRef = splitReference(body?.end_image_url || '')
  const explicitStart = refs.find((item) => item.prefix === 'start')?.url || ''
  const explicitEnd = refs.find((item) => item.prefix === 'end')?.url || ''
  const start = publicURL(startRef.url) || explicitStart
  const end = publicURL(endRef.url) || explicitEnd
  const audio = body?.audio === undefined ? !fzyKlingModels.has(model) : Boolean(body.audio)
  if (fzyDoubaoModels.has(model) || model === 'MiniMax-H3') {
    const content = [{ type: 'text', text: prompt }]
    const media = [...refs]
    if (start && !media.some((item) => item.prefix === 'start' && item.url === start)) media.push({ prefix: 'start', url: start })
    if (end && !media.some((item) => item.prefix === 'end' && item.url === end)) media.push({ prefix: 'end', url: end })
    for (const { prefix, url } of media) {
      const kind = fzyReferenceKind({ prefix, url })
      const role = kind === 'image' && prefix === 'start' ? 'first_frame'
        : kind === 'image' && prefix === 'end' ? 'last_frame' : `reference_${kind}`
      content.push({ type: `${kind}_url`, [`${kind}_url`]: { url }, role })
    }
    if (model === 'MiniMax-H3') return { model, content, ratio, resolution, duration, aigc_watermark: false }
    const payload = { model, content, generate_audio: audio, ratio, resolution, duration, watermark: false }
    const taskType = String(body?.omni_reference_task_type || '').trim().toLowerCase()
    if (['auto', 'reference', 'edit', 'extend'].includes(taskType)) {
      payload.omni_reference_task_type = taskType
      if (taskType === 'edit') { payload.ratio = 'adaptive'; payload.duration = -1 }
      else if (taskType === 'extend') { payload.ratio = 'adaptive' }
    }
    const outputFormat = String(body?.output_format || '').trim().toLowerCase()
    if (['mp4', 'mov'].includes(outputFormat)) payload.output_format = outputFormat
    if (typeof body?.return_last_frame === 'boolean') payload.return_last_frame = body.return_last_frame
    if (body?.execution_expires_after !== undefined) {
      const expires = asInt(body.execution_expires_after, NaN)
      if (Number.isInteger(expires) && expires >= 3600 && expires <= 259200) payload.execution_expires_after = expires
    }
    if (body?.priority !== undefined) {
      const priority = asInt(body.priority, NaN)
      if (Number.isInteger(priority) && priority >= 0 && priority <= 9) payload.priority = priority
    }
    if (Array.isArray(body?.tools)) {
      const tools = body.tools.filter((tool) => tool && tool.type === 'web_search').map(() => ({ type: 'web_search' }))
      if (tools.length) payload.tools = tools
    }
    if (typeof body?.safety_identifier === 'string') {
      const safetyID = body.safety_identifier.trim()
      if (safetyID && safetyID.length <= 64 && /^[\x21-\x7e]+$/.test(safetyID)) payload.safety_identifier = safetyID
    }
    if (model === 'doubao-seedance-2.5') {
      if (body?.draft === true) { payload.draft = true; payload.resolution = '480p' }
      const draftTaskID = fzyExtractDraftTaskID(body)
      if (draftTaskID) content.push({ type: 'draft_task', draft_task: { id: draftTaskID } })
    }
    return payload
  }
  if (fzyKlingModels.has(model)) {
    const refURLs = refs.map((item) => item.url)
    if (model === 'kling-v3-omni') return {
      model_name: model, prompt, duration, mode: ['720p', '1080p', '4K'].includes(resolution) ? (resolution === '720p' ? 'std' : resolution === '1080p' ? 'pro' : '4k') : 'pro',
      aspect_ratio: ratio, sound: audio ? 'on' : 'off',
      image_list: refs.filter((item) => fzyReferenceKind(item) === 'image').map((item) => ({ image_url: item.url, type: item.prefix === 'start' || item.prefix === 'end' ? (item.prefix === 'start' ? 'first_frame' : 'end_frame') : 'reference' })),
      video_list: refs.filter((item) => fzyReferenceKind(item) === 'video').map((item) => ({ video_url: item.url, refer_type: 'feature', keep_original_sound: 'yes' })),
    }
    return { model_name: model, prompt, duration, mode: resolution === '720p' ? 'std' : resolution === '4K' ? '4k' : 'pro', sound: audio ? 'on' : 'off', aspect_ratio: ratio, image: start || refURLs[0] || '', image_tail: end || refURLs[1] || '' }
  }
  let mode = String(body?.mode || '').trim() || 'text_with_reference'
  if (start || end) mode = 'start_end_frame'
  const seedanceReferences = refs.map((item) => item.prefix === 'reference' ? item.url : `${item.prefix}:${item.url}`)
  return { model, input: prompt, aspect_ratio: ratio, resolution, duration_seconds: duration, mode, audio, reference_images: seedanceReferences, ...(start ? { start_image_url: start } : {}), ...(end ? { end_image_url: end } : {}) }
}

function extractTask(raw) {
  const data = raw?.task || raw?.data?.task || raw?.data || raw
  return {
    id: first(data?.taskId, data?.task_id, data?.id, raw?.taskId, raw?.task_id, raw?.id),
    status: first(data?.status, data?.task_status, raw?.status, raw?.task_status),
    resultURL: first(data?.resultUrl, data?.result_url, data?.url, data?.content?.video_url, data?.content?.url, data?.task_result?.videos?.[0]?.url, raw?.resultUrl, raw?.url),
    thumbnailURL: first(data?.thumbnailUrl, data?.thumbnail_url, raw?.thumbnailUrl),
    reason: first(data?.failReason, data?.fail_reason, data?.task_status_msg, data?.error?.message, raw?.message),
    duration: asInt(data?.duration || data?.task_result?.videos?.[0]?.duration, 0),
  }
}

function videoTokenUsage(raw) {
  const sources = [raw?.provider_token_usage, raw?.data?.provider_token_usage, raw?.usage, raw?.data?.usage, raw?.task?.usage, raw?.data?.task?.usage, raw?.token_usage, raw?.data?.token_usage]
  for (const source of sources) {
    if (!source || typeof source !== 'object') continue
    const usage = {}
    const aliases = { prompt_tokens: ['prompt_tokens', 'input_tokens', 'inputTokens', 'promptTokens'], completion_tokens: ['completion_tokens', 'output_tokens', 'outputTokens', 'completionTokens'], total_tokens: ['total_tokens', 'totalTokens'] }
    for (const [field, names] of Object.entries(aliases)) {
      const name = names.find(key => source[key] !== undefined && source[key] !== null && source[key] !== '')
      const value = name ? Number(source[name]) : NaN
      if (Number.isSafeInteger(value) && value >= 0) usage[field] = value
    }
    if (Object.keys(usage).length) return usage
  }
  return undefined
}

function videoProviderUsage(raw) {
  const source = raw?.task?.usage || raw?.data?.task?.usage || raw?.usage || raw?.data?.usage
  if (!source || typeof source !== 'object') return undefined
  const usage = {}
  for (const field of ['input_seconds', 'output_seconds', 'input_image_count']) {
    const value = source[field]
    if (typeof value === 'number' && Number.isFinite(value) && value >= 0 && (field !== 'input_image_count' || Number.isSafeInteger(value))) usage[field] = value
  }
  return Object.keys(usage).length ? usage : undefined
}

function safeFzyError(message) {
  return String(message || '视频处理失败，请检查素材后重试').replace(/https?:\/\/[^\s"'<>]+/gi, '[素材地址]').replace(/(?:sk-|yh-)[a-z0-9_-]{12,}/gi, '[密钥]').slice(0, 300)
}

function fzyEnvelopeStatus(raw, transportStatus = 200) {
  const status = Number(transportStatus)
  if (!Number.isFinite(status) || status < 400) {
    const code = Number(raw?.code)
    if (!Number.isFinite(code) || code === 0 || code === 200) return 200
    if (code === 400 || code === 401 || code === 403 || code === 404 || code === 409 || code === 413 || code === 429) return code
    // FZY uses code=500 in a HTTP 200 envelope for provider/model failures.
    // Surface these as a retryable gateway error so Sub2API can fail over and
    // retain the provider's message instead of treating the task as pending.
    if (code >= 500) return 502
    return 502
  }
  return status
}

async function handleFzyProvider(req, res, parsed) {
  const token = requireBearer(req, res)
  if (!token) return
  const pathname = parsed.pathname
  const prefix = '/provider/fzyinghe/v1'
  const relative = pathname.slice(prefix.length)
  if (req.method === 'GET' && relative === '/models') {
    const models = [...fzyDoubaoModels, ...fzyKlingModels, ...fzyAdditionalModels].map((id) => ({ id, object: 'model', owned_by: 'fzyinghe' }))
    json(res, 200, { object: 'list', data: models }); return
  }
  const statusMatch = relative.match(/^\/videos\/([^/]+)(\/content)?$/)
  if (req.method === 'GET' && statusMatch) {
    let taskID
    try { taskID = decodeURIComponent(statusMatch[1]) } catch {
      text(res, 404, 'Not found'); return
    }
    if (!taskID || taskID.length > 512 || /[\u0000\r\n/\\]/.test(taskID)) { text(res, 404, 'Not found'); return }
    const libraryTask = fzyAssetTask(taskID)
    const libraryOwner = fzyRequestOwner(req)
    const libraryJob = libraryTask && fzyAssetQueue ? await fzyAssetQueue.lookup(taskID, token, libraryOwner) : null
    if (libraryTask && !libraryJob) { text(res, 404, 'Not found'); return }
    if (libraryJob?.stage === 'failed' && !libraryJob.upstreamTaskID) {
      json(res, 200, { id: taskID, status: 'failed', model: libraryJob.model, ...fzyAssetProgress(libraryJob),
        error: { type: libraryJob.errorType || 'asset_processing_failed', code: libraryJob.errorCode || 'ASSET_PROCESSING_FAILED',
          message: typeof libraryJob.error === 'string' ? libraryJob.error : libraryJob.error?.message || '素材处理失败，未提交视频生成' } })
      return
    }
    if (libraryJob && !libraryJob.upstreamTaskID) {
      if (statusMatch[2] === '/content') { json(res, 409, { error: { message: 'video is not complete' } }); return }
      json(res, 200, { id: taskID, status: 'pending', model: libraryJob.model, ...fzyAssetProgress(libraryJob) })
      return
    }
    let taskMeta = null
    try { taskMeta = JSON.parse(await fs.readFile(taskMetaPath(taskID), 'utf8')) } catch { /* task may have been created before bridge restart */ }
    // This adapter is only reachable from the Sub2API Docker network.  New
    // metadata records the provider-token hash for diagnostics; retain status
    // compatibility for tasks created before that field existed.
    if (taskMeta?.owner && taskMeta.owner !== ownerHash(token)) { text(res, 404, 'Not found'); return }
    const model = normalizeModel(libraryJob?.model || taskMeta?.model || 'doubao-seedance-2.0-fast')
    if (model === 'tencent-mps-superres' && Number.isSafeInteger(taskMeta?.outputExpiresAt) && taskMeta.outputExpiresAt <= Math.floor(Date.now() / 1000)) {
      if (statusMatch[2] === '/content') json(res, 410, { error: { message: '增强视频下载已到期，请使用已保存的本地文件' } })
      else json(res, 200, expiredMpsStatus(taskID, taskMeta, req.headers['x-meteor-billing-only'] === '1'))
      return
    }
    const providerTaskID = libraryJob?.upstreamTaskID || taskID
    const upstream = await fetch(fzyTaskEndpoint(model, providerTaskID), { headers: { Authorization: `Bearer ${token}`, Accept: 'application/json' }, signal: AbortSignal.timeout(120000) })
    const buffer = await readResponseLimited(upstream, MAX_CONTROL_JSON)
    if (!buffer) { json(res, 502, { error: { message: 'provider response exceeds safe limit' } }); return }
    const raw = parseJSON(buffer) || {}
    const envelopeStatus = fzyEnvelopeStatus(raw, upstream.status)
    if (envelopeStatus >= 400) {
      log('provider_error', { operation: 'status', task_id: taskID, status: envelopeStatus, provider_code: Number(raw?.code) || undefined })
      json(res, envelopeStatus, fzyAdditionalModels.has(model) ? {error:{message:safeFzyError(raw?.message || raw?.error?.message)}} : raw)
      return
    }
    const task = extractTask(raw)
    const tokenUsage = videoTokenUsage(raw)
    const providerUsage = videoProviderUsage(raw)
    const success = ['success', 'succeeded', 'succeed', 'completed', 'done'].includes(String(task.status).toLowerCase()) || Boolean(task.resultURL)
    const failure = ['failed', 'failure', 'expired', 'cancelled', 'canceled', 'error'].includes(String(task.status).toLowerCase())
    if (success && !failure && model === 'tencent-mps-superres') taskMeta = await freezeMpsOutputExpiry(taskID, taskMeta, model, token, tokenUsage, task.duration)
    const resultExpired = model === 'tencent-mps-superres' && Number(taskMeta?.outputExpiresAt) > 0 && Number(taskMeta.outputExpiresAt) <= Math.floor(Date.now() / 1000)
    const outputExpiry = model === 'tencent-mps-superres' && taskMeta?.outputExpiresAt ? { expires_at: new Date(taskMeta.outputExpiresAt * 1000).toISOString(), ...(resultExpired ? { result_expired: true } : {}) } : {}
    if (resultExpired) {
      if (statusMatch[2] === '/content') json(res, 410, { error: { message: '增强视频下载已到期，请使用已保存的本地文件' } })
      else json(res, 200, expiredMpsStatus(taskID, taskMeta, req.headers['x-meteor-billing-only'] === '1'))
      return
    }
    if (libraryJob && (success || failure)) {
      try { await fzyAssetQueue.observeTerminal(taskID, token, libraryOwner, failure ? 'failed' : 'done') } catch {
        // A failed local checkpoint must not change a known provider outcome
        // or prevent the gateway's idempotent billing/refund from completing.
        log('asset_terminal_checkpoint_failed', { task_id: taskID })
      }
    }
    if (statusMatch[2] === '/content') {
      if (resultExpired) { json(res, 410, { error: { message: '增强视频下载已到期，请使用已保存的本地文件' } }); return }
      if (!success || !task.resultURL) { json(res, 409, { error: { message: 'video is not complete' } }); return }
      const resultURL = await checkedPublicURL(task.resultURL)
      if (!resultURL) { json(res, 502, { error: { message: 'provider returned an invalid video URL' } }); return }
      const releaseVideo = claimVideoRequest(req)
      if (!releaseVideo) { text(res, 429, 'Video downloads are busy; retry shortly', { 'Retry-After': '3' }); return }
      const lifetime = requestLifetime(req, res)
      try {
        const deliveryOwner = libraryOwner ? ownerHash(`${token}\0${libraryOwner}`) : ownerHash(token)
        const delivery = await renewTaskDelivery({ id: taskID, owner: ownerHash(token), ...(taskMeta || {}), model }, resultURL, deliveryOwner)
        await persistTaskDelivery(taskID, delivery.taskMeta)
        const cached = delivery.meta && await videoCache.acquire(delivery.meta)
        if (cached) { await serveCachedVideo(req, res, cached); return }
        const remote = await fetchPublic(resultURL, { headers: req.headers.range ? { Range: req.headers.range } : {}, signal: lifetime.signal })
        if (!remote.ok && remote.status !== 206) { await remote.body?.cancel().catch(() => {}); json(res, 502, { error: { message: 'video content unavailable or expired' } }); return }
        await streamRemote(res, remote, MAX_REMOTE_VIDEO, 'video/mp4', false)
        if (delivery.meta) void videoCache.ensure(delivery.meta).catch(() => {})
      } finally { lifetime.close(); releaseVideo() }
      return
    }
    // The backend's low-frequency billing reconciler only needs status and
    // usage. Never download a potentially large video for this read-only poll.
    const billingOnly = req.headers['x-meteor-billing-only'] === '1'
    if (success && task.resultURL && !billingOnly && !resultExpired) {
      try {
        const deliveryOwner = libraryOwner ? ownerHash(`${token}\0${libraryOwner}`) : ownerHash(token)
        taskMeta = { id: taskID, owner: ownerHash(token), ...(taskMeta || {}), model }
        const delivery = await renewTaskDelivery(taskMeta, task.resultURL, deliveryOwner)
        await persistTaskDelivery(taskID, delivery.taskMeta)
        if (delivery.meta) void videoCache.ensure(delivery.meta).catch(() => {})
      } catch { log('video_delivery_store_failed', { task_id: taskID }) }
    }
    const url = !billingOnly && resultExpired ? undefined : billingOnly ? task.resultURL : (Number(taskMeta?.deliveryExpiresAt) > Math.floor(Date.now() / 1000)
      ? taskMeta.deliveryURL : `${PUBLIC_BASE_URL}/v1/videos/${encodeURIComponent(taskID)}/content`)
    const progress = libraryJob ? { ...fzyAssetProgress(libraryJob), stage: failure ? 'failed' : success ? 'completed' : 'video_generating' } : {}
    json(res, 200, failure ? { id: taskID, status: 'failed', model, ...progress, error: { message: safeFzyError(task.reason) } } : success ? { id: taskID, status: 'done', model, ...progress, ...outputExpiry, video: { url, duration: task.duration || undefined }, ...(tokenUsage ? { provider_token_usage: tokenUsage } : {}), ...(providerUsage ? { provider_video_usage: providerUsage } : {}) } : { id: taskID, status: 'pending', model, ...progress })
    return
  }
  if (req.method === 'POST' && (relative === '/videos/generations' || relative === '/videos')) {
    let body
    try { body = parseJSON(await readRequest(req)) } catch (error) { json(res, error.statusCode || 400, { error: { message: error.message } }); return }
    const model = normalizeModel(body?.model)
    if (!fzySupportedModel(model)) {
      json(res, 400, { error: { message: `unsupported FZYinghe video model: ${body?.model || ''}` } }); return
    }
    // Do not silently coerce an invalid duration to the default.  The
    // official Sub2API handler may forward the request before the provider
    // adapter sees it, so this guard prevents an accidental paid provider
    // request from a malformed client payload.
    const prompt = String(body?.prompt || '').trim()
    if (!prompt && model !== 'tencent-mps-superres') { json(res, 400, { error: { message: 'prompt is required' } }); return }
    if (prompt.length > 1300) { json(res, 400, { error: { message: 'prompt must not exceed 1300 characters' } }); return }
    const [minimumDuration, maximumDuration] = videoDurationRange(model)
    const duration = body?.duration === undefined ? 5 : asInt(body.duration, NaN)
    const autoDurationAllowed = duration === -1 && fzyDoubaoModels.has(model)
    if (model !== 'tencent-mps-superres' && !autoDurationAllowed && (!Number.isFinite(duration) || duration < minimumDuration || duration > maximumDuration)) {
      json(res, 400, { error: { message: `duration must be between ${minimumDuration} and ${maximumDuration} seconds` } }); return
    }
    const allowedSeedanceRes = fzyAllowedSeedanceResolutions(model)
    if (allowedSeedanceRes) {
      const targetRes = normalizedResolution(model, body?.resolution)
      if (!allowedSeedanceRes.includes(targetRes)) {
        json(res, 400, { error: { message: `${model} supports only resolutions: ${allowedSeedanceRes.join(', ')}` } }); return
      }
      if (['doubao-seedance-2.6', 'doubao-seedance-2.6-flash'].includes(model) && (body?.draft === true || fzyExtractDraftTaskID(body))) {
        json(res, 400, { error: { message: `${model} does not support Draft mode` } }); return
      }
      if (model === 'doubao-seedance-2.5' && body?.draft === true && targetRes !== '480p') {
        json(res, 400, { error: { message: 'Seedance 2.5 Draft mode supports only 480p resolution' } }); return
      }
    }
    if (body?.omni_reference_task_type !== undefined) {
      const taskType = String(body.omni_reference_task_type || '').trim().toLowerCase()
      if (!['auto', 'reference', 'edit', 'extend'].includes(taskType)) {
        json(res, 400, { error: { message: 'omni_reference_task_type must be auto, reference, edit, or extend' } }); return
      }
    }
    if (body?.output_format !== undefined && !['mp4', 'mov'].includes(String(body.output_format || '').trim().toLowerCase())) {
      json(res, 400, { error: { message: 'output_format must be mp4 or mov' } }); return
    }
    if (!(await validateFzyReferences(body))) {
      json(res, 400, { error: { message: 'reference URLs must be public HTTP/HTTPS URLs and within model limits' } }); return
    }
    if (model === 'tencent-mps-superres') {
      if (!String(body?.url || '').trim() || ![30,60,120].includes(Number(body.frameRate ?? body.frame_rate)) || !['720p','1080p','2k','4k'].includes(normalizedResolution(model,body.resolution))) {json(res,400,{error:{message:'请选择源视频、清晰度和帧率档位'}});return}
    }
    if (model === 'MiniMax-H3') {
      if (!['768P','2K'].includes(normalizedResolution(model,body.resolution))) {json(res,400,{error:{message:'请选择768P或2K'}});return}
      const refs=normalizedReferences(extractReferenceURLs(body));const frames=Boolean(body.start_image_url||body.end_image_url||refs.some(item=>['start','end'].includes(item.prefix)))
      if (frames && refs.some(item=>!['start','end'].includes(item.prefix))) {json(res,400,{error:{message:'首尾帧与参考素材不能同时使用'}});return}
      if (refs.length && refs.every(item=>fzyReferenceKind(item)==='audio')) {json(res,400,{error:{message:'参考音频需搭配图片或视频'}});return}
    }
    const requestBody = buildFzyBody(body)
    if (model === 'kling-v3-omni' && requestBody.video_list.length && requestBody.sound !== 'off') {
      json(res, 400, { error: { type: 'invalid_video_options', message: '可灵 Omni 使用参考视频时不支持同时生成音频，请关闭“生成音频”后重试' } }); return
    }
    if (FZY_AUTO_ASSETS_ENABLED && fzyDoubaoModels.has(model) && requestBody.content.some((item) => ['image_url', 'video_url', 'audio_url'].includes(item.type))) {
      const owner = fzyRequestOwner(req)
      if (!owner || !fzyAssetQueue) {
        json(res, 503, { error: { type: 'asset_library_unavailable', message: '素材服务暂不可用，请稍后重试' } }); return
      }
      try {
        const reservation = String(req.headers['x-meteor-fzy-reservation'] || '')
        const job = await fzyAssetQueue.enqueue({ token, owner, model, requestBody,
          ...(/^[A-Za-z0-9_-]{1,128}$/.test(reservation) ? { idempotencyKey: reservation } : {}),
        })
        json(res, 200, { id: job.id, request_id: job.id, status: 'pending', model, ...fzyAssetProgress(job) })
      } catch (error) {
        log('asset_enqueue_failed', { model })
        json(res, 503, { error: { type: 'asset_library_unavailable', message: error?.message || '素材处理暂不可用，请稍后重试' } })
      }
      return
    }
    const upstream = await fetch(fzyTaskEndpoint(model), { method: 'POST', headers: { Authorization: `Bearer ${token}`, Accept: 'application/json', 'Content-Type': 'application/json', ...(req.headers['idempotency-key'] ? { 'Idempotency-Key': req.headers['idempotency-key'] } : {}) }, body: JSON.stringify(requestBody), signal: AbortSignal.timeout(120000) })
    const buffer = await readResponseLimited(upstream, MAX_CONTROL_JSON)
    if (!buffer) { json(res, 502, { error: { message: 'provider response exceeds safe limit' } }); return }
    const raw = parseJSON(buffer) || {}
    const envelopeStatus = fzyEnvelopeStatus(raw, upstream.status)
    if (envelopeStatus >= 400) {
      log('provider_error', { operation: 'create', model, status: envelopeStatus, provider_code: Number(raw?.code) || undefined })
      json(res, envelopeStatus, fzyAdditionalModels.has(model) ? {error:{message:safeFzyError(raw?.message || raw?.error?.message)}} : raw)
      return
    }
    const task = extractTask(raw)
    if (!task.id) { json(res, 502, { error: { message: 'FZYinghe returned no task id' } }); return }
    try { taskMetaPath(task.id) } catch (error) { json(res, 502, { error: { message: error.message } }); return }
    await writeJSONAtomic(taskMetaPath(task.id), { id: task.id, model, owner: ownerHash(token), createdAt: Date.now() })
    json(res, 200, { id: task.id, request_id: task.id, status: 'pending', model })
    return
  }
  text(res, 404, 'Not found')
}

const server = http.createServer(async (req, res) => {
  const parsed = new URL(req.url || '/', `http://${req.headers.host || 'localhost'}`)
  try {
    if (parsed.pathname === '/ready' && req.method === 'GET') {
      try {
        await fs.access(DATA_DIR, fsc.constants.W_OK)
        const disk = await fs.statfs(DATA_DIR)
        const ready = Number(disk.bavail) * Number(disk.bsize) >= 256 * 1024 * 1024
        json(res, ready ? 200 : 503, { status: ready ? 'ready' : 'low_disk', service: 'meteor-mcp-bridge', video_cache: videoCache.metrics() })
      } catch { json(res, 503, { status: 'not_ready', service: 'meteor-mcp-bridge' }) }
      return
    }
    if (parsed.pathname === '/health' && req.method === 'GET') { json(res, 200, { status: 'ok', service: 'meteor-mcp-bridge' }); return }
    if (parsed.pathname.startsWith('/mcp/assets/')) { await handleAsset(req, res, parsed); return }
    if (parsed.pathname === '/mcp' || parsed.pathname === '/mcp/image' || parsed.pathname === '/mcp/video') {
      if (req.method !== 'POST') { text(res, 405, 'MCP uses POST JSON-RPC'); return }
      const profile = parsed.pathname === '/mcp/image' ? 'image' : parsed.pathname === '/mcp/video' ? 'video' : 'all'
      await handleMCP(req, res, profile); return
    }
    if (parsed.pathname.startsWith('/provider/fzyinghe/v1/')) { await handleFzyProvider(req, res, parsed); return }
    text(res, 404, 'Not found')
  } catch (error) {
    log('request_error', { method: req.method, path: parsed.pathname, error: error?.message || String(error) })
    if (!res.headersSent) json(res, 500, { error: { message: 'internal bridge error' } }); else res.destroy()
  }
})

server.keepAliveTimeout = 65000
server.headersTimeout = 70000
server.listen(PORT, '0.0.0.0', () => log('started', { port: PORT, sub2api: SUB2API_URL, public_base: PUBLIC_BASE_URL }))

for (const signal of ['SIGTERM', 'SIGINT']) process.once(signal, () => {
  void Promise.allSettled([Promise.resolve(fzyAssetQueue?.stop()), videoCache.close()]).finally(() => server.close(() => process.exit(0)))
})
