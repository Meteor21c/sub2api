import test from 'node:test'
import assert from 'node:assert/strict'
import crypto from 'node:crypto'
import http from 'node:http'
import { mkdtemp, readFile, readdir, stat, writeFile, mkdir } from 'node:fs/promises'
import { tmpdir } from 'node:os'
import path from 'node:path'
import { spawn } from 'node:child_process'
import { fileURLToPath } from 'node:url'

async function startMock(handler) {
  const server = http.createServer(handler)
  await new Promise((resolve) => server.listen(0, '127.0.0.1', resolve))
  const address = server.address()
  return { server, base: `http://127.0.0.1:${address.port}` }
}

async function stopMock(mock) {
  await new Promise((resolve) => mock.server.close(resolve))
}

async function readBody(req) {
  const chunks = []
  for await (const chunk of req) chunks.push(chunk)
  return Buffer.concat(chunks)
}

async function startBridge(overrides = {}, prepare = null) {
  const dir = await mkdtemp(path.join(tmpdir(), 'meteor-mcp-bridge-'))
  const port = 32000 + Math.floor(Math.random() * 1000)
  if (prepare) await prepare(dir, port)
  const nodeBinary = process.env.NODE_BINARY || process.execPath
  const child = spawn(nodeBinary, ['server.mjs'], {
    cwd: fileURLToPath(new URL('..', import.meta.url)),
    env: { ...process.env, NODE_ENV: 'test', FZY_AUTO_ASSETS_ENABLED: 'false', MCP_OWNER_STORAGE_BYTES: String(64 * 1024 * 1024), MCP_GLOBAL_STORAGE_BYTES: String(512 * 1024 * 1024), MCP_VIDEO_CACHE_ENABLED: 'false', PORT: String(port), MCP_DATA_DIR: dir, MCP_ASSET_SIGNING_SECRET: 'test-secret', MCP_PUBLIC_BASE_URL: `http://127.0.0.1:${port}`, SUB2API_URL: 'http://127.0.0.1:9', ...overrides },
    stdio: ['ignore', 'pipe', 'pipe'],
  })
  await new Promise((resolve, reject) => {
    const timer = setTimeout(() => reject(new Error('bridge did not start')), 5000)
    child.stdout.on('data', (chunk) => {
      if (chunk.toString().includes('"message":"started"')) { clearTimeout(timer); resolve() }
    })
    child.once('error', reject)
    child.once('exit', (code) => reject(new Error(`bridge exited: ${code}`)))
  })
  return { child, dir, base: `http://127.0.0.1:${port}` }
}

async function stopBridge(instance) {
  instance.child.kill('SIGTERM')
  await new Promise((resolve) => instance.child.once('exit', resolve))
}

async function rpc(base, route, method, params, token = 'sk-test') {
  const response = await fetch(`${base}${route}`, {
    method: 'POST', headers: { Authorization: `Bearer ${token}`, 'Content-Type': 'application/json' },
    body: JSON.stringify({ jsonrpc: '2.0', id: 1, method, params }),
  })
  return { response, body: await response.json() }
}

test('GIF format mismatch preserves PNG and warns without retrying', async () => {
  const png = Buffer.from('iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAYAAAAfFcSJAAAADUlEQVQIHWP4z8DwHwAFgAI/ScLbtAAAAABJRU5ErkJggg==', 'base64')
  let generated = 0
  const mock = await startMock(async (req, res) => {
    const raw = await readBody(req)
    res.setHeader('Content-Type', 'application/json')
    if (req.url.startsWith('/v1/images/capabilities?')) return res.end(JSON.stringify({ output_formats: ['gif'] }))
    const args = JSON.parse(raw)
    assert.equal(args.output_format, 'gif')
    assert.equal(args.quality, 'high')
    assert.match(args.prompt, /^dancing cat\n\nCreate a looping animated GIF/)
    generated++
    res.end(JSON.stringify({ data: [{ b64_json: png.toString('base64') }] }))
  })
  const bridge = await startBridge({ SUB2API_URL: mock.base })
  try {
    const { body } = await rpc(bridge.base, '/mcp/image', 'tools/call', { name: 'create_image', arguments: { model: 'gpt-image-2.6-sunburst', prompt: 'dancing cat', quality: 'high', output_format: 'gif' } })
    const result = body.result
    assert.equal(result.structuredContent.format_matched, false)
    assert.equal(result.structuredContent.requested_format, 'gif')
    assert.match(result.structuredContent.warnings[0], /image\/png/)
    const image = result.content.find(row => row.type === 'image')
    assert.equal(image.mimeType, 'image/png')
    assert.deepEqual(Buffer.from(image.data, 'base64'), png)
    const output = await fetch(result.structuredContent.images[0].url)
    assert.match(output.headers.get('content-disposition'), /\.png"/)
    assert.deepEqual(Buffer.from(await output.arrayBuffer()), png)
    assert.equal(generated, 1)
  } finally {
    await stopBridge(bridge)
    await stopMock(mock)
  }
})

test('GIF format is key scoped and retains original animated bytes and filename', async () => {
  const gif = Buffer.from('R0lGODlhAgACAIEAAP8AAAAAAAAAAAAAACH/C05FVFNDQVBFMi4wAwEAAAAh+QQACgAAACwAAAAAAgACAAAIBgABCAQQEAAh+QQBCgABACwAAAAAAgACAIEAAP8AAAAAAAAAAAAIBgABCAQQEAA7', 'base64')
  let generated = 0
  const mock = await startMock(async (req, res) => {
    const body = await readBody(req)
    res.setHeader('Content-Type', 'application/json')
    if (req.url.startsWith('/v1/images/capabilities?')) {
      res.end(JSON.stringify({ output_formats: req.headers.authorization === 'Bearer sk-enabled' ? ['gif'] : [] }))
      return
    }
    assert.equal(req.url, '/v1/images/generations')
    const args = JSON.parse(body)
    assert.equal(args.output_format, 'gif')
    assert.match(args.prompt, /looping animated GIF with multiple distinct frames/)
    assert.equal(args.size, 'auto')
    assert.equal(args.n, 1)
    generated++
    res.end(JSON.stringify({ data: [{ b64_json: gif.toString('base64') }] }))
  })
  const bridge = await startBridge({ SUB2API_URL: mock.base })
  try {
    const params = { name: 'create_image', arguments: { model: 'gpt-image-2.6', prompt: 'animated blue ball', output_format: 'gif' } }
    const denied = await rpc(bridge.base, '/mcp/image', 'tools/call', params, 'sk-disabled')
    assert.equal(denied.body.result.isError, true)
    assert.equal(generated, 0)
    const result = await rpc(bridge.base, '/mcp/image', 'tools/call', params, 'sk-enabled')
    const image = result.body.result.content.find(row => row.type === 'image')
    assert.equal(image.mimeType, 'image/gif')
    assert.deepEqual(Buffer.from(image.data, 'base64'), gif)
    const output = await fetch(result.body.result.structuredContent.images[0].url)
    assert.equal(output.headers.get('content-type'), 'image/gif')
    assert.match(output.headers.get('content-disposition'), /\.gif"/)
    assert.deepEqual(Buffer.from(await output.arrayBuffer()), gif)
    assert.equal(generated, 1)
    for (const extra of [{ n: 2 }, { reference_material_ids: ['ref'] }, { size: '1024x1024' }, { output_format: 'svg' }]) {
      const invalid = await rpc(bridge.base, '/mcp/image', 'tools/call', { ...params, arguments: { ...params.arguments, ...extra } }, 'sk-enabled')
      assert.equal(invalid.body.result.isError, true)
    }
    assert.equal(generated, 1)
  } finally {
    await stopBridge(bridge)
    await stopMock(mock)
  }
})

test('MCP image and video profiles expose the compatibility tools', async () => {
  const bridge = await startBridge()
  try {
    const image = await rpc(bridge.base, '/mcp/image', 'initialize', {})
    assert.equal(image.response.status, 200)
    assert.equal(image.body.result.serverInfo.name, 'new-api-image')
    const imageTools = await rpc(bridge.base, '/mcp/image', 'tools/list', {})
    assert.deepEqual(imageTools.body.result.tools.map((tool) => tool.name), ['create_image', 'create_material_upload'])

    const videoTools = await rpc(bridge.base, '/mcp/video', 'tools/list', {})
    assert.deepEqual(videoTools.body.result.tools.map((tool) => tool.name), ['create_material_upload', 'create_video', 'get_video'])
    const unauthorized = await fetch(`${bridge.base}/mcp/image`, { method: 'POST', body: '{}' })
    assert.equal(unauthorized.status, 401)
  } finally {
    await stopBridge(bridge)
  }
})

test('material upload uses a signed one-time local bridge URL', async () => {
  const mock = await startMock(async (req, res) => {
    await readBody(req)
    res.writeHead(200, { 'Content-Type': 'application/json' })
    res.end(JSON.stringify({ object: 'list', data: [{ id: 'gpt-image-1' }] }))
  })
  const bridge = await startBridge({ SUB2API_URL: mock.base })
  try {
    const created = await rpc(bridge.base, '/mcp/image', 'tools/call', { name: 'create_material_upload', arguments: { file_name: 'pixel.png', content_type: 'image/png', size_bytes: 68 } })
    const upload = created.body.result.structuredContent
    assert.match(upload.upload_url, /\/mcp\/assets\//)
    const png = Buffer.from('iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAQAAAC1HAwCAAAAC0lEQVR42mNk+A8AAQUBAScY42YAAAAASUVORK5CYII=', 'base64')
    assert.equal(png.length, 68)
    const put = await fetch(upload.upload_url, { method: 'PUT', headers: upload.headers, body: png })
    assert.equal(put.status, 200)
    const secondPut = await fetch(upload.upload_url, { method: 'PUT', headers: upload.headers, body: png })
    assert.equal(secondPut.status, 404)
  } finally {
    await stopBridge(bridge)
    await stopMock(mock)
  }
})

test('material creation rejects a bearer token that Sub2API does not recognize', async () => {
  let calls = 0
  const mock = await startMock(async (req, res) => {
    calls += 1
    await readBody(req)
    res.writeHead(401, { 'Content-Type': 'application/json' })
    res.end(JSON.stringify({ error: { message: 'invalid api key' } }))
  })
  const bridge = await startBridge({ SUB2API_URL: mock.base })
  try {
    const result = await rpc(bridge.base, '/mcp/image', 'tools/call', {
      name: 'create_material_upload', arguments: { file_name: 'pixel.png', content_type: 'image/png', size_bytes: 68 },
    }, 'sk-not-real')
    assert.equal(result.body.result.isError, true)
    assert.match(result.body.result.content[0].text, /invalid or unavailable/)
    assert.equal(calls, 1)
  } finally {
    await stopBridge(bridge)
    await stopMock(mock)
  }
})

test('image MCP forwards the user token to the official image endpoint', async () => {
  const png = Buffer.from('iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAQAAAC1HAwCAAAAC0lEQVR42mNk+A8AAQUBAScY42YAAAAASUVORK5CYII=', 'base64')
  let seen = null
  const mock = await startMock(async (req, res) => {
    const body = await readBody(req)
    seen = { method: req.method, url: req.url, auth: req.headers.authorization, body: body.toString('utf8') }
    res.writeHead(200, { 'Content-Type': 'application/json' })
    res.end(JSON.stringify({ data: [{ b64_json: png.toString('base64') }] }))
  })
  const bridge = await startBridge({ SUB2API_URL: mock.base })
  try {
    const result = await rpc(bridge.base, '/mcp/image', 'tools/call', {
      name: 'create_image', arguments: { model: 'gpt-image-1', prompt: 'a test pixel' },
    }, 'sk-user-image')
    assert.equal(result.response.status, 200)
    assert.equal(result.body.result.isError, undefined)
    assert.equal(result.body.result.structuredContent.delivery_status, 'READY')
    assert.equal(result.body.result.structuredContent.count, 1)
    assert.equal(seen.method, 'POST')
    assert.equal(seen.url, '/v1/images/generations')
    assert.equal(seen.auth, 'Bearer sk-user-image')
    const imageBlock = result.body.result.content.find((item) => item.type === 'image')
    assert.equal(imageBlock.mimeType, 'image/png')
    assert.deepEqual(Buffer.from(imageBlock.data, 'base64'), png)
  } finally {
    await stopBridge(bridge)
    await stopMock(mock)
  }
})

test('expired media does not consume the owner quota and one expired asset is reclaimed', async () => {
  const png = Buffer.from('iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAQAAAC1HAwCAAAAC0lEQVR42mNk+A8AAQUBAScY42YAAAAASUVORK5CYII=', 'base64')
  const mock = await startMock(async (req, res) => {
    await readBody(req)
    res.writeHead(200, { 'Content-Type': 'application/json' })
    res.end(JSON.stringify({ data: [{ b64_json: png.toString('base64') }] }))
  })
  const bridge = await startBridge({ SUB2API_URL: mock.base })
  try {
    const id = 'expiredMediaAsset123'
    const owner = crypto.createHash('sha256').update('sk-user-image').digest('hex')
    const metadata = path.join(bridge.dir, 'assets', `${id}.json`)
    const binary = path.join(bridge.dir, 'assets', `${id}.bin`)
    await writeFile(binary, png)
    await writeFile(metadata, JSON.stringify({ id, kind: 'generated', owner, sizeBytes: 64 * 1024 * 1024, expiresAt: 1 }))

    const result = await rpc(bridge.base, '/mcp/image', 'tools/call', {
      name: 'create_image', arguments: { model: 'gpt-image-2.5', prompt: 'a test pixel' },
    }, 'sk-user-image')
    assert.equal(result.body.result.isError, undefined)
    assert.equal(result.body.result.structuredContent.count, 1)
    assert.ok(result.body.result.content.some((item) => item.type === 'image'))
    await assert.rejects(stat(metadata), { code: 'ENOENT' })
    await assert.rejects(stat(binary), { code: 'ENOENT' })
  } finally {
    await stopBridge(bridge)
    await stopMock(mock)
  }
})

test('a generated image remains available inline when temporary link storage is full', async () => {
  const png = Buffer.from('iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAQAAAC1HAwCAAAAC0lEQVR42mNk+A8AAQUBAScY42YAAAAASUVORK5CYII=', 'base64')
  const mock = await startMock(async (req, res) => {
    await readBody(req)
    res.writeHead(200, { 'Content-Type': 'application/json' })
    res.end(JSON.stringify({ data: [{ b64_json: png.toString('base64') }] }))
  })
  const bridge = await startBridge({ SUB2API_URL: mock.base })
  try {
    const owner = crypto.createHash('sha256').update('sk-user-image').digest('hex')
    await writeFile(path.join(bridge.dir, 'assets', 'activeMediaAsset1234.json'), JSON.stringify({
      id: 'activeMediaAsset1234', kind: 'generated', owner,
      sizeBytes: 64 * 1024 * 1024, expiresAt: Math.floor(Date.now() / 1000) + 3600,
    }))

    const result = await rpc(bridge.base, '/mcp/image', 'tools/call', {
      name: 'create_image', arguments: { model: 'gpt-image-2.5', prompt: 'a test pixel' },
    }, 'sk-user-image')
    assert.equal(result.body.result.isError, undefined)
    assert.equal(result.body.result.structuredContent.count, 1)
    assert.equal(result.body.result.structuredContent.images[0].url, undefined)
    assert.ok(result.body.result.content.some((item) => item.type === 'image'))
    assert.ok(result.body.result.content.every((item) => item.type !== 'resource_link'))
    assert.match(result.body.result.structuredContent.final_response_markdown, /native image block/)
  } finally {
    await stopBridge(bridge)
    await stopMock(mock)
  }
})

test('material IDs cannot escape the bridge data directory', async () => {
  let upstreamCalls = 0
  const mock = await startMock(async (req, res) => {
    upstreamCalls += 1
    await readBody(req)
    res.writeHead(200, { 'Content-Type': 'application/json' })
    res.end(JSON.stringify({ data: [] }))
  })
  const bridge = await startBridge({ SUB2API_URL: mock.base })
  try {
    const result = await rpc(bridge.base, '/mcp/image', 'tools/call', {
      name: 'create_image', arguments: {
        model: 'gpt-image-1', prompt: 'should not be sent', reference_material_ids: ['../../outside'],
      },
    })
    assert.equal(result.body.result.isError, true)
    assert.match(result.body.result.content[0].text, /material_id is invalid/)
    assert.equal(upstreamCalls, 0)
  } finally {
    await stopBridge(bridge)
    await stopMock(mock)
  }
})

test('video MCP uses the official Sub2API video task and status endpoints', async () => {
  const requests = []
  const mock = await startMock(async (req, res) => {
    const body = await readBody(req)
    requests.push({ method: req.method, url: req.url, auth: req.headers.authorization, body: body.toString('utf8') })
    const billing = { billing_mode: 'token', sale_per_million: '7.935', precharge_amount: 0.2 }
    res.writeHead(200, { 'Content-Type': 'application/json', ...(req.method === 'POST' ? { 'X-Meteor-Video-Billing': Buffer.from(JSON.stringify(billing)).toString('base64url') } : {}) })
    if (req.method === 'POST') res.end(JSON.stringify({ id: 'sub-video-1', status: 'pending' }))
    else res.end(JSON.stringify({ id: 'sub-video-1', status: 'completed', video: { url: 'https://cdn.example/video.mp4' }, provider_token_usage: { completion_tokens: 40594, total_tokens: 40594 } }))
  })
  const bridge = await startBridge({ SUB2API_URL: mock.base })
  try {
    const created = await rpc(bridge.base, '/mcp/video', 'tools/call', {
      name: 'create_video', arguments: { model: 'doubao-seedance-2.0-fast', prompt: 'a test clip' },
    }, 'sk-user-video')
    assert.equal(created.body.result.structuredContent.task_id, 'sub-video-1')
    assert.equal(created.body.result.structuredContent.billing.sale_per_million, '7.935')
    const status = await rpc(bridge.base, '/mcp/video', 'tools/call', {
      name: 'get_video', arguments: { task_id: 'sub-video-1' },
    }, 'sk-user-video')
    assert.equal(status.body.result.structuredContent.status, 'SUCCESS')
    assert.deepEqual(status.body.result.structuredContent.data.token_usage, { completion_tokens: 40594, total_tokens: 40594 })
    assert.equal(requests[0].url, '/v1/videos/generations')
    assert.equal(requests[1].url, '/v1/videos/generations/sub-video-1')
    assert.ok(requests.every((request) => request.auth === 'Bearer sk-user-video'))
  } finally {
    await stopBridge(bridge)
    await stopMock(mock)
  }
})

test('video MCP returns the signed delivery URL after Sub2API rewrites video.url', async () => {
  const taskID = 'signed-video-task-1'
  const mock = await startMock(async (req, res) => {
    await readBody(req)
    res.writeHead(200, { 'Content-Type': 'application/json' })
    res.end(JSON.stringify({ id: taskID, status: 'done', video: { url: `/v1/videos/${taskID}/content` } }))
  })
  const bridge = await startBridge({ SUB2API_URL: mock.base })
  try {
    const assetID = 'signedVideoAsset1234'
    const exp = Math.floor(Date.now() / 1000) + 3600
    const sig = crypto.createHmac('sha256', 'test-secret').update(`read:${assetID}:${exp}`).digest('base64url')
    const signedURL = `${bridge.base}/mcp/assets/${assetID}?exp=${exp}&op=read&sig=${sig}`
    const taskPath = path.join(bridge.dir, 'tasks', `${crypto.createHash('sha256').update(taskID).digest('hex')}.json`)
    await writeFile(taskPath, JSON.stringify({ id: taskID, model: 'doubao-seedance-1.5-pro', deliveryURL: signedURL, deliveryExpiresAt: exp }))

    const status = await rpc(bridge.base, '/mcp/video', 'tools/call', {
      name: 'get_video', arguments: { task_id: taskID },
    }, 'sk-user-video')
    assert.equal(status.body.result.isError, undefined)
    assert.equal(status.body.result.structuredContent.status, 'SUCCESS')
    assert.equal(status.body.result.structuredContent.data.result_url, signedURL)
    assert.equal(status.body.result.structuredContent.data.video_url, signedURL)
  } finally {
    await stopBridge(bridge)
    await stopMock(mock)
  }
})

test('FZYinghe provider adapter keeps the provider token separate from the MCP user token', async () => {
  const requests = []
  const mock = await startMock(async (req, res) => {
    const body = await readBody(req)
    requests.push({ method: req.method, url: req.url, auth: req.headers.authorization, body: body.toString('utf8') })
    res.writeHead(200, { 'Content-Type': 'application/json' })
    if (req.method === 'POST') res.end(JSON.stringify({ data: { taskId: 'fzy-task-1', status: 'pending' } }))
    else res.end(JSON.stringify({ data: { taskId: 'fzy-task-1', status: 'success', resultUrl: 'https://cdn.example/fzy.mp4' } }))
  })
  const bridge = await startBridge({ FZYINGHE_BASE_URL: mock.base })
  try {
    const create = await fetch(`${bridge.base}/provider/fzyinghe/v1/videos/generations`, {
      method: 'POST', headers: { Authorization: 'Bearer sk-fzy-provider', 'Content-Type': 'application/json' },
      body: JSON.stringify({ model: 'kling-v3', prompt: 'a provider clip', reference_images: ['reference:https://8.8.8.8/ref.png'] }),
    })
    assert.equal(create.status, 200)
    assert.equal((await create.json()).id, 'fzy-task-1')
    const status = await fetch(`${bridge.base}/provider/fzyinghe/v1/videos/fzy-task-1`, {
      headers: { Authorization: 'Bearer sk-fzy-provider' },
    })
    assert.equal(status.status, 200)
    assert.equal((await status.json()).status, 'done')
    assert.equal(requests[0].auth, 'Bearer sk-fzy-provider')
    assert.equal(requests[1].auth, 'Bearer sk-fzy-provider')
    assert.match(requests[0].url, /^\/video\/generation\/tasks$/)
    const payload = JSON.parse(requests[0].body)
    assert.equal(payload.prompt, 'a provider clip')
    assert.equal(payload.model_name, 'kling-v3')
    assert.equal(payload.image, 'https://8.8.8.8/ref.png')
  } finally {
    await stopBridge(bridge)
    await stopMock(mock)
  }
})

test('FZYinghe provider rejects invalid duration before contacting the upstream', async () => {
  let calls = 0
  const mock = await startMock(async (req, res) => {
    calls += 1
    await readBody(req)
    res.writeHead(200, { 'Content-Type': 'application/json' })
    res.end(JSON.stringify({ data: { taskId: 'unexpected', status: 'pending' } }))
  })
  const bridge = await startBridge({ FZYINGHE_BASE_URL: mock.base })
  try {
    const response = await fetch(`${bridge.base}/provider/fzyinghe/v1/videos/generations`, {
      method: 'POST', headers: { Authorization: 'Bearer sk-fzy-provider', 'Content-Type': 'application/json' },
      body: JSON.stringify({ model: 'doubao-seedance-2.0-fast', prompt: 'bad duration', duration: 0 }),
    })
    assert.equal(response.status, 400)
    assert.match((await response.json()).error.message, /duration must be between 4 and 15/)
    assert.equal(calls, 0)
  } finally {
    await stopBridge(bridge)
    await stopMock(mock)
  }
})

test('Kling Omni maps video references consistently and rejects reference video with generated audio before submission', async () => {
  const requests = []
  const mock = await startMock(async (req, res) => {
    requests.push(JSON.parse((await readBody(req)).toString('utf8')))
    res.writeHead(200, { 'Content-Type': 'application/json' })
    res.end(JSON.stringify({ id: `omni-${requests.length}`, status: 'queued' }))
  })
  const bridge = await startBridge({ FZYINGHE_BASE_URL: mock.base })
  try {
    const cases = [
      { reference_images: ['https://8.8.8.8/ref.mp4'] },
      { reference_images: ['https://8.8.8.8/ref.mov'] },
      { reference_images: ['https://8.8.8.8/download?filename=ref.webm'] },
      { reference_images: ['https://8.8.8.8/download?name=ref.m4v'] },
      { reference_images: ['video:https://8.8.8.8/opaque-download'] },
      { video_list: [{ video_url: 'https://8.8.8.8/opaque-download' }] },
      { content: [{ type: 'video_url', video_url: { url: 'https://8.8.8.8/opaque-download' } }] },
    ]
    for (const refs of cases) {
      const call = audio => fetch(`${bridge.base}/provider/fzyinghe/v1/videos/generations`, {
        method: 'POST', headers: { Authorization: 'Bearer sk-fzy-provider', 'Content-Type': 'application/json' },
        body: JSON.stringify({ model: 'kling-v3-omni', prompt: 'reference motion', audio, ...refs }),
      })
      const before = requests.length
      const invalid = await call(true)
      assert.equal(invalid.status, 400)
      assert.match((await invalid.json()).error.message, /参考视频.*关闭/)
      assert.equal(requests.length, before, 'invalid combinations never create a paid task')
      const valid = await call(false)
      assert.equal(valid.status, 200)
      assert.equal(requests.length, before + 1)
      const payload = requests.at(-1)
      assert.equal(payload.sound, 'off')
      assert.equal(payload.video_list.length, 1)
      assert.equal(payload.image_list.length, 0)
      assert.match(payload.video_list[0].video_url, /^https:\/\/8\.8\.8\.8\//)
    }
  } finally {
    await stopBridge(bridge)
    await stopMock(mock)
  }
})

test('FZYinghe exposes only authorized models and checks model-specific duration', async () => {
  let calls = 0
  const mock = await startMock(async (_req, res) => {
    calls += 1
    res.writeHead(200, { 'Content-Type': 'application/json' })
    res.end(JSON.stringify({ id: 'unexpected', status: 'queued' }))
  })
  const bridge = await startBridge({ FZYINGHE_BASE_URL: mock.base })
  try {
    const models = await fetch(`${bridge.base}/provider/fzyinghe/v1/models`, {
      headers: { Authorization: 'Bearer sk-fzy-provider' },
    })
    assert.equal(models.status, 200)
    assert.deepEqual((await models.json()).data.map((item) => item.id).sort(), [
      'doubao-seedance-1.5-pro', 'doubao-seedance-2.0', 'doubao-seedance-2.0-fast',
      'doubao-seedance-2.0-mini', 'doubao-seedance-2.5', 'doubao-seedance-2.5-flash',
      'doubao-seedance-2.6', 'doubao-seedance-2.6-flash', 'kling-v3', 'kling-v3-omni',
      'MiniMax-H3', 'tencent-mps-superres',
    ].sort())
    for (const [model, duration, error] of [
      ['cheap-seedance-2.0', 5, /unsupported FZYinghe video model/],
      ['doubao-seedance-1.5-pro', 13, /between 4 and 12 seconds/],
      ['doubao-seedance-2.5', 31, /between 4 and 30 seconds/],
    ]) {
      const response = await fetch(`${bridge.base}/provider/fzyinghe/v1/videos/generations`, {
        method: 'POST', headers: { Authorization: 'Bearer sk-fzy-provider', 'Content-Type': 'application/json' },
        body: JSON.stringify({ model, prompt: 'validation only', duration }),
      })
      assert.equal(response.status, 400)
      assert.match((await response.json()).error.message, error)
    }
    assert.equal(calls, 0)
  } finally {
    await stopBridge(bridge)
    await stopMock(mock)
  }
})

test('FZYinghe task IDs are validated before metadata is written', async () => {
  const mock = await startMock(async (req, res) => {
    await readBody(req)
    res.writeHead(200, { 'Content-Type': 'application/json' })
    res.end(JSON.stringify({ data: { taskId: '../outside', status: 'pending' } }))
  })
  const bridge = await startBridge({ FZYINGHE_BASE_URL: mock.base })
  try {
    const response = await fetch(`${bridge.base}/provider/fzyinghe/v1/videos/generations`, {
      method: 'POST', headers: { Authorization: 'Bearer sk-fzy-provider', 'Content-Type': 'application/json' },
      body: JSON.stringify({ model: 'doubao-seedance-2.0-fast', prompt: 'unsafe task id' }),
    })
    assert.equal(response.status, 502)
    assert.match((await response.json()).error.message, /invalid task id/)
  } finally {
    await stopBridge(bridge)
    await stopMock(mock)
  }
})

test('FZYinghe authorized Doubao 1.5 Pro uses V3 for creation and successful status', async () => {
  const seenURLs = []
  const mock = await startMock(async (req, res) => {
    seenURLs.push(req.url)
    await readBody(req)
    res.writeHead(200, { 'Content-Type': 'application/json' })
    if (req.method === 'POST') res.end(JSON.stringify({ id: 'doubao-task-1', status: 'queued' }))
    else res.end(JSON.stringify({ id: 'doubao-task-1', status: 'succeeded', content: { video_url: 'https://cdn.example/video.mp4' }, usage: { completion_tokens: 40594, total_tokens: 40594 } }))
  })
  const bridge = await startBridge({ FZYINGHE_BASE_URL: mock.base })
  try {
    const response = await fetch(`${bridge.base}/provider/fzyinghe/v1/videos/generations`, {
      method: 'POST', headers: { Authorization: 'Bearer sk-fzy-provider', 'Content-Type': 'application/json' },
      body: JSON.stringify({ model: 'doubao-seedance-1.5-pro', prompt: 'a doubao clip', duration: 12 }),
    })
    assert.equal(response.status, 200)
    assert.equal((await response.json()).id, 'doubao-task-1')
    const status = await fetch(`${bridge.base}/provider/fzyinghe/v1/videos/doubao-task-1`, {
      headers: { Authorization: 'Bearer sk-fzy-provider' },
    })
    assert.equal(status.status, 200)
    const result = await status.json()
    assert.equal(result.status, 'done')
    assert.equal(result.video.url, `${bridge.base}/v1/videos/doubao-task-1/content`)
    assert.doesNotMatch(JSON.stringify(result), /cdn\.example/)
    assert.deepEqual(result.provider_token_usage, { completion_tokens: 40594, total_tokens: 40594 })
    assert.deepEqual(seenURLs, ['/v3/video/tasks', '/v3/video/tasks/doubao-task-1'])
  } finally {
    await stopBridge(bridge)
    await stopMock(mock)
  }
})

test('billing-only FZY status returns tokens without staging the video file', async () => {
  const mock = await startMock(async (req, res) => {
    await readBody(req)
    res.writeHead(200, { 'Content-Type': 'application/json' })
    if (req.method === 'POST') res.end(JSON.stringify({ id: 'billing-only-task', status: 'queued' }))
    else res.end(JSON.stringify({ id: 'billing-only-task', status: 'succeeded', content: { video_url: 'https://cdn.example/video.mp4' }, usage: { completion_tokens: 40594 } }))
  })
  const bridge = await startBridge({ FZYINGHE_BASE_URL: mock.base })
  try {
    const headers = { Authorization: 'Bearer sk-fzy-provider' }
    const created = await fetch(`${bridge.base}/provider/fzyinghe/v1/videos/generations`, {
      method: 'POST', headers: { ...headers, 'Content-Type': 'application/json' },
      body: JSON.stringify({ model: 'doubao-seedance-2.0-mini', prompt: 'billing test' }),
    })
    assert.equal(created.status, 200)
    const status = await fetch(`${bridge.base}/provider/fzyinghe/v1/videos/billing-only-task`, {
      headers: { ...headers, 'X-Meteor-Billing-Only': '1' },
    })
    assert.equal(status.status, 200)
    const result = await status.json()
    assert.equal(result.status, 'done')
    assert.equal(result.provider_token_usage.completion_tokens, 40594)
    const metaPath = path.join(bridge.dir, 'tasks', `${crypto.createHash('sha256').update('billing-only-task').digest('hex')}.json`)
    const meta = JSON.parse(await readFile(metaPath, 'utf8'))
    assert.equal(meta.deliveryURL, undefined)
  } finally {
    await stopBridge(bridge)
    await stopMock(mock)
  }
})

test('FZYinghe HTTP-200 error envelopes become retryable gateway errors', async () => {
  const mock = await startMock(async (req, res) => {
    await readBody(req)
    res.writeHead(200, { 'Content-Type': 'application/json' })
    res.end(JSON.stringify({ code: 500, msg: '当前模型已禁用:kling-v3', data: null }))
  })
  const bridge = await startBridge({ FZYINGHE_BASE_URL: mock.base })
  try {
    const create = await fetch(`${bridge.base}/provider/fzyinghe/v1/videos/generations`, {
      method: 'POST', headers: { Authorization: 'Bearer sk-fzy-provider', 'Content-Type': 'application/json' },
      body: JSON.stringify({ model: 'kling-v3', prompt: 'provider validation' }),
    })
    assert.equal(create.status, 502)
    assert.equal((await create.json()).msg, '当前模型已禁用:kling-v3')
  } finally {
    await stopBridge(bridge)
    await stopMock(mock)
  }
})

test('FZYinghe status does not mask HTTP-200 error envelopes as pending', async () => {
  let calls = 0
  const mock = await startMock(async (req, res) => {
    calls += 1
    res.writeHead(200, { 'Content-Type': 'application/json' })
    if (req.method === 'POST') res.end(JSON.stringify({ data: { taskId: 'error-task-1', status: 'pending' } }))
    else res.end(JSON.stringify({ code: 500, msg: 'upstream unavailable', data: null }))
  })
  const bridge = await startBridge({ FZYINGHE_BASE_URL: mock.base })
  try {
    const created = await fetch(`${bridge.base}/provider/fzyinghe/v1/videos/generations`, {
      method: 'POST', headers: { Authorization: 'Bearer sk-fzy-provider', 'Content-Type': 'application/json' },
      body: JSON.stringify({ model: 'kling-v3', prompt: 'error status setup' }),
    })
    assert.equal(created.status, 200)
    const response = await fetch(`${bridge.base}/provider/fzyinghe/v1/videos/error-task-1`, {
      headers: { Authorization: 'Bearer sk-fzy-provider' },
    })
    assert.equal(response.status, 502)
    assert.equal((await response.json()).msg, 'upstream unavailable')
    assert.equal(calls, 2)
  } finally {
    await stopBridge(bridge)
    await stopMock(mock)
  }
})

test('invalid asset signatures return 404 instead of an internal error', async () => {
  const bridge = await startBridge()
  try {
    const response = await fetch(`${bridge.base}/mcp/assets/invalid-id?exp=9999999999&op=read&sig=x`)
    assert.equal(response.status, 404)
  } finally {
    await stopBridge(bridge)
  }
})


test('authorized video status renews an expired signed link without another generation; invalid user cannot renew', async () => {
  const taskID = 'renew-expired-video'
  let statusCalls = 0
  const mock = await startMock(async (req, res) => {
    assert.equal(req.method, 'GET')
    assert.equal(req.url, `/v1/videos/generations/${taskID}`)
    statusCalls++
    res.writeHead(req.headers.authorization === 'Bearer sk-owner' ? 200 : 401, { 'content-type': 'application/json' })
    res.end(JSON.stringify(req.headers.authorization === 'Bearer sk-owner' ? { id: taskID, status: 'done', video: { url: `/v1/videos/${taskID}/content` } } : { error: { message: 'not your task' } }))
  })
  const bridge = await startBridge({ SUB2API_URL: mock.base })
  try {
    const id = 'expiredSignedVideo123'
    const exp = Math.floor(Date.now() / 1000) - 1
    const oldURL = `${bridge.base}/mcp/assets/${id}?exp=${exp}&op=read&sig=${crypto.createHmac('sha256', 'test-secret').update(`read:${id}:${exp}`).digest('base64url')}`
    const taskPath = path.join(bridge.dir, 'tasks', `${crypto.createHash('sha256').update(taskID).digest('hex')}.json`)
    await writeFile(taskPath, JSON.stringify({ id: taskID, owner: 'provider-token-hash', deliveryURL: oldURL, deliveryExpiresAt: exp }))
    await writeFile(path.join(bridge.dir, 'assets', `${id}.json`), JSON.stringify({ id, kind: 'remote-video', owner: 'provider-token-hash', sourceURL: 'https://8.8.8.8/video.mp4', sizeBytes: 1, expiresAt: exp + 3600 }))
    const rejected = await rpc(bridge.base, '/mcp/video', 'tools/call', { name: 'get_video', arguments: { task_id: taskID } }, 'sk-other')
    assert.equal(rejected.body.result.isError, true)
    assert.equal(JSON.parse(await readFile(taskPath)).deliveryURL, oldURL)
    const result = await rpc(bridge.base, '/mcp/video', 'tools/call', { name: 'get_video', arguments: { task_id: taskID } }, 'sk-owner')
    const signed = new URL(result.body.result.structuredContent.data.result_url)
    assert.equal(signed.pathname, `/mcp/assets/${id}`)
    assert.ok(Number(signed.searchParams.get('exp')) > Math.floor(Date.now() / 1000))
    assert.ok(Number(signed.searchParams.get('exp')) <= Math.floor(Date.now() / 1000) + 1800)
    assert.equal(statusCalls, 2)
  } finally { await stopBridge(bridge); await stopMock(mock) }
})

test('cached asset hit still requires a valid unexpired signed capability', async () => {
  const id = 'cachedVideoCapability123'
  const owner = crypto.createHash('sha256').update('owner').digest('hex')
  const sourceURL = 'https://8.8.8.8/not-fetched.mp4'
  const createdAt = Date.now()
  const exp = Math.floor(createdAt / 1000) + 3600
  const key = crypto.createHash('sha256').update(`${id}\0${owner}\0${sourceURL}`).digest('hex')
  const bridge = await startBridge({ MCP_VIDEO_CACHE_ENABLED: 'true' }, async dir => {
    await mkdir(path.join(dir, 'assets'), { recursive: true })
    await mkdir(path.join(dir, 'video-cache'), { recursive: true })
    await writeFile(path.join(dir, 'assets', `${id}.json`), JSON.stringify({ id, owner, sourceURL, kind: 'remote-video', expiresAt: exp, sizeBytes: 1, contentType: 'video/mp4' }))
    await writeFile(path.join(dir, 'video-cache', `${key}.bin`), Buffer.alloc(100))
    await writeFile(path.join(dir, 'video-cache', `${key}.json`), JSON.stringify({ key, owner, size: 100, contentType: 'video/mp4', createdAt, expiresAt: createdAt + 3600000, lastAccess: createdAt }))
  })
  const signed = expires => `${bridge.base}/mcp/assets/${id}?exp=${expires}&op=read&sig=${crypto.createHmac('sha256', 'test-secret').update(`read:${id}:${expires}`).digest('base64url')}`
  try {
    const invalid = await fetch(`${signed(exp)}wrong`, { headers: { Range: 'bytes=0-9' } })
    assert.equal(invalid.status, 404)
    const expired = await fetch(signed(1))
    assert.equal(expired.status, 404)
    const hit = await fetch(signed(exp), { headers: { Range: 'bytes=10-19' } })
    assert.equal(hit.status, 206)
    assert.equal(hit.headers.get('x-meteor-video-cache'), 'HIT')
    assert.equal(hit.headers.get('content-range'), 'bytes 10-19/100')
    assert.equal((await hit.arrayBuffer()).byteLength, 10)
    const ready = await fetch(`${bridge.base}/ready`)
    assert.equal(ready.status, 200)
  } finally { await stopBridge(bridge) }
})

test('oversized image JSON is rejected before buffering and is never automatically retried', async () => {
  let calls = 0
  const mock = await startMock(async (req, res) => {
    await readBody(req)
    calls++
    res.writeHead(200, { 'content-type': 'application/json', 'content-length': String(49 * 1024 * 1024) })
    res.end('{}')
  })
  const bridge = await startBridge({ SUB2API_URL: mock.base })
  try {
    const result = await rpc(bridge.base, '/mcp/image', 'tools/call', { name: 'create_image', arguments: { model: 'gpt-image-1', prompt: 'test' } })
    assert.equal(result.body.result.isError, true)
    assert.match(result.body.result.content[0].text, /limit|do not retry/)
    assert.equal(calls, 1)
  } finally { await stopBridge(bridge); await stopMock(mock) }
})

test('concurrent image calls are bounded before a second paid request is submitted', async () => {
  let release
  let began
  const started = new Promise(resolve => { began = resolve })
  const waiting = new Promise(resolve => { release = resolve })
  let calls = 0
  const mock = await startMock(async (req, res) => {
    await readBody(req); calls++; began()
    await waiting
    res.writeHead(200, { 'content-type': 'application/json' })
    res.end(JSON.stringify({ data: [] }))
  })
  const bridge = await startBridge({ SUB2API_URL: mock.base })
  try {
    const first = rpc(bridge.base, '/mcp/image', 'tools/call', { name: 'create_image', arguments: { model: 'gpt-image-1', prompt: 'test' } })
    await started
    const second = await rpc(bridge.base, '/mcp/image', 'tools/call', { name: 'create_image', arguments: { model: 'gpt-image-1', prompt: 'test' } })
    assert.equal(second.body.result.isError, true)
    assert.match(second.body.result.content[0].text, /no request was submitted or charged/)
    assert.equal(calls, 1)
    release(); await first
  } finally { release(); await stopBridge(bridge); await stopMock(mock) }
})

test('MPS adapter submits a source video without prompt and preserves actual token usage', async () => {
  const requests = []
  const mock = await startMock(async (req, res) => {
    requests.push({ path: req.url, method: req.method, body: JSON.parse((await readBody(req)).toString() || '{}') })
    res.writeHead(200, { 'Content-Type': 'application/json' })
    res.end(JSON.stringify(req.method === 'POST'
      ? { data: { taskId: 'mps-enhance-task', status: 'pending' } }
      : { data: { taskId: 'mps-enhance-task', status: 'SUCCESS', resultUrl: 'https://8.8.8.8/result.mp4', usage: { output_tokens: 123456, total_tokens: 123456 } } }))
  })
  const bridge = await startBridge({ FZYINGHE_BASE_URL: mock.base })
  try {
    const response = await fetch(`${bridge.base}/provider/fzyinghe/v1/videos`, {
      method: 'POST', headers: { Authorization: 'Bearer test-provider', 'Content-Type': 'application/json' },
      body: JSON.stringify({ model: 'tencent-mps-superres', url: 'https://8.8.8.8/source.mp4', resolution: '2K', frameRate: 60, sourceDurationSeconds: 7.5 }),
    })
    assert.equal(response.status, 200)
    assert.equal((await response.json()).id, 'mps-enhance-task')
    assert.equal(requests[0].path, '/video/generation/passthrough/tasks')
    assert.deepEqual(requests[0].body, { model: 'tencent-mps-superres', url: 'https://8.8.8.8/source.mp4', resolution: '2k', frameRate: 60, sourceDurationSeconds: 7.5 })
    const status = await fetch(`${bridge.base}/provider/fzyinghe/v1/videos/mps-enhance-task`, { headers: { Authorization: 'Bearer test-provider', 'X-Meteor-Billing-Only': '1' } })
    const body = await status.json()
    assert.equal(body.status, 'done')
    assert.equal(body.provider_token_usage.completion_tokens, 123456)
    assert.equal(requests[1].path, '/video/generation/tasks/mps-enhance-task')
  } finally { await stopBridge(bridge); await stopMock(mock) }
})

test('H3 adapter preserves extra-material usage and rejects mixed input modes before provider', async () => {
  const requests = []
  const mock = await startMock(async (req, res) => {
    requests.push({ path: req.url, method: req.method, body: JSON.parse((await readBody(req)).toString() || '{}') })
    res.writeHead(200, { 'Content-Type': 'application/json' })
    res.end(JSON.stringify(req.method === 'POST' ? { task_id: 'h3-demo' } : { task: { id: 'h3-demo', status: 'succeeded', content: { url: 'https://8.8.8.8/result.mp4' }, duration: 5, usage: { output_seconds: 5, input_seconds: 2.5, input_image_count: 7 } } }))
  })
  const bridge = await startBridge({ FZYINGHE_BASE_URL: mock.base })
  const headers = { Authorization: 'Bearer test-provider', 'Content-Type': 'application/json', 'Idempotency-Key': 'h3-once' }
  try {
    const create = await fetch(`${bridge.base}/provider/fzyinghe/v1/videos`, { method: 'POST', headers, body: JSON.stringify({ model: 'MiniMax-H3', prompt: 'a calm landscape', duration: 5, resolution: '2K', reference_images: Array.from({ length: 7 }, (_, i) => `https://8.8.8.8/image-${i}.png`) }) })
    assert.equal(create.status, 200)
    assert.equal((await create.json()).id, 'h3-demo')
    assert.equal(requests[0].path, '/video/generation/tasks')
    assert.equal(requests[0].body.resolution, '2K')
    assert.equal(requests[0].body.content.length, 8)
    assert.equal(requests[0].body.content[1].role, 'reference_image')
    const response = await fetch(`${bridge.base}/provider/fzyinghe/v1/videos/h3-demo`, { headers: { Authorization: 'Bearer test-provider', 'X-Meteor-Billing-Only': '1' } })
    const body = await response.json()
    assert.equal(body.status, 'done')
    assert.deepEqual(body.provider_video_usage, { input_seconds: 2.5, output_seconds: 5, input_image_count: 7 })
    const bad = await fetch(`${bridge.base}/provider/fzyinghe/v1/videos`, { method: 'POST', headers, body: JSON.stringify({ model: 'MiniMax-H3', prompt: 'a calm landscape', resolution: '768P', duration: 5, start_image_url: 'https://8.8.8.8/start.png', reference_images: ['https://8.8.8.8/ref.png'] }) })
    assert.equal(bad.status, 400)
    assert.equal(requests.length, 2, 'invalid mixed mode must not create paid tasks')
  } finally { await stopBridge(bridge); await stopMock(mock) }
})

test('MPS output has one durable 24-hour deadline and expiry never releases successful usage', async () => {
  let statusLookups = 0
  const mock = await startMock(async (req, res) => {
    await readBody(req)
    if (req.method !== 'POST') statusLookups++
    res.writeHead(200, { 'Content-Type': 'application/json' })
    res.end(JSON.stringify(req.method === 'POST'
      ? { data: { taskId: 'mps-fixed-expiry', status: 'pending' } }
      : { data: { taskId: 'mps-fixed-expiry', status: 'SUCCESS', resultUrl: 'https://8.8.8.8/result.mp4', usage: { output_tokens: 123456 } } }))
  })
  let bridge = await startBridge({ FZYINGHE_BASE_URL: mock.base })
  const headers = { Authorization: 'Bearer test-provider', 'Content-Type': 'application/json' }
  try {
    const create = await fetch(`${bridge.base}/provider/fzyinghe/v1/videos`, { method: 'POST', headers, body: JSON.stringify({ model: 'tencent-mps-superres', url: 'https://8.8.8.8/source.mp4', resolution: '1080p', frameRate: 30, sourceDurationSeconds: 5 }) })
    assert.equal(create.status, 200)
    const taskID = (await create.json()).id
    const statusPath = `/provider/fzyinghe/v1/videos/${taskID}`
    const status = async (billingOnly = false) => (await fetch(`${bridge.base}${statusPath}`, { headers: { ...headers, ...(billingOnly ? { 'X-Meteor-Billing-Only': '1' } : {}) } })).json()
    const first = await status(true)
    assert.equal(first.status, 'done')
    assert.equal(first.provider_token_usage.completion_tokens, 123456)
    const taskFile = path.join(bridge.dir, 'tasks', `${crypto.createHash('sha256').update(taskID).digest('hex')}.json`)
    let meta = JSON.parse(await readFile(taskFile, 'utf8'))
    assert.equal(meta.outputExpiresAt - Math.floor(meta.completedAt / 1000), 86400)
    assert.equal(meta.completedTokenUsage.completion_tokens, 123456)
    assert.equal(Date.parse(first.expires_at), meta.outputExpiresAt * 1000)
    assert.deepEqual(await readdir(path.join(bridge.dir, 'assets')), [], 'billing-only completion must not download or create delivery assets')

    // A renewed delivery link and a replacement expired asset inherit the same deadline.
    meta.outputExpiresAt = Math.floor(Date.now() / 1000) + 3600
    await writeFile(taskFile, JSON.stringify(meta))
    const second = await status()
    assert.equal(second.status, 'done')
    const assetID = new URL(second.video.url).pathname.split('/')[3]
    const assetFile = path.join(bridge.dir, 'assets', `${assetID}.json`)
    let asset = JSON.parse(await readFile(assetFile, 'utf8'))
    assert.equal(asset.expiresAt, meta.outputExpiresAt)
    asset.expiresAt = Math.floor(Date.now() / 1000) - 1
    await writeFile(assetFile, JSON.stringify(asset))
    const replacement = await status()
    assert.notEqual(replacement.video.url, second.video.url)
    const replacementID = new URL(replacement.video.url).pathname.split('/')[3]
    const replacementMeta = JSON.parse(await readFile(path.join(bridge.dir, 'assets', `${replacementID}.json`), 'utf8'))
    assert.equal(replacementMeta.expiresAt, meta.outputExpiresAt, 'replacement delivery must never add 24 hours')

    meta = JSON.parse(await readFile(taskFile, 'utf8'))
    meta.outputExpiresAt = Math.floor(Date.now() / 1000) - 1
    await writeFile(taskFile, JSON.stringify(meta))
    const assetsBefore = (await readdir(path.join(bridge.dir, 'assets'))).sort()
    const lookupsBefore = statusLookups
    const expired = await status()
    assert.equal(expired.status, 'done', 'download expiry must not turn paid success into a refundable failure')
    assert.equal(expired.result_expired, true)
    assert.equal(expired.video.url, undefined)
    assert.equal(expired.provider_token_usage.completion_tokens, 123456)
    const content = await fetch(`${bridge.base}${statusPath}/content`, { headers })
    assert.equal(content.status, 410)
    const billing = await status(true)
    assert.equal(billing.status, 'done')
    assert.equal(billing.result_expired, true)
    assert.equal(billing.provider_token_usage.completion_tokens, 123456)
    assert.equal(billing.video.url, `/v1/videos/${taskID}/content`, 'private completion marker must not expose the expired provider URL')
    assert.equal(statusLookups, lookupsBefore, 'expired downloads must not requery a deleted or expired upstream result')
    assert.deepEqual((await readdir(path.join(bridge.dir, 'assets'))).sort(), assetsBefore)
    assert.equal(JSON.parse(await readFile(taskFile, 'utf8')).outputExpiresAt, meta.outputExpiresAt)

    const dataDir = bridge.dir
    await stopBridge(bridge)
    bridge = await startBridge({ FZYINGHE_BASE_URL: mock.base, MCP_DATA_DIR: dataDir })
    const afterRestart = await status()
    assert.equal(afterRestart.result_expired, true)
    assert.equal(afterRestart.video.url, undefined)
    assert.equal((await fetch(`${bridge.base}${statusPath}/content`, { headers })).status, 410)
    assert.equal(JSON.parse(await readFile(taskFile, 'utf8')).outputExpiresAt, meta.outputExpiresAt)
  } finally { await stopBridge(bridge); await stopMock(mock) }
})

test('ordinary generated videos retain their existing delivery renewal policy', async () => {
  const mock = await startMock(async (req, res) => {
    await readBody(req)
    res.writeHead(200, { 'Content-Type': 'application/json' })
    res.end(JSON.stringify(req.method === 'POST' ? { id: 'h3-renewal-policy' } : { id: 'h3-renewal-policy', status: 'done', resultUrl: 'https://8.8.8.8/result.mp4', usage: { output_seconds: 5 } }))
  })
  const bridge = await startBridge({ FZYINGHE_BASE_URL: mock.base })
  const headers = { Authorization: 'Bearer test-provider', 'Content-Type': 'application/json' }
  try {
    const create = await fetch(`${bridge.base}/provider/fzyinghe/v1/videos`, { method: 'POST', headers, body: JSON.stringify({ model: 'MiniMax-H3', prompt: 'a calm landscape', resolution: '768P', duration: 5 }) })
    assert.equal(create.status, 200)
    const taskID = (await create.json()).id
    const poll = async () => (await fetch(`${bridge.base}/provider/fzyinghe/v1/videos/${taskID}`, { headers })).json()
    const first = await poll()
    const assetID = new URL(first.video.url).pathname.split('/')[3]
    const assetFile = path.join(bridge.dir, 'assets', `${assetID}.json`)
    const asset = JSON.parse(await readFile(assetFile, 'utf8'))
    asset.expiresAt = Math.floor(Date.now() / 1000) - 1
    await writeFile(assetFile, JSON.stringify(asset))
    const next = await poll()
    assert.equal(next.status, 'done')
    assert.equal(next.result_expired, undefined)
    assert.notEqual(next.video.url, first.video.url)
    const nextID = new URL(next.video.url).pathname.split('/')[3]
    const renewed = JSON.parse(await readFile(path.join(bridge.dir, 'assets', `${nextID}.json`), 'utf8'))
    assert.ok(renewed.expiresAt > Date.now() / 1000 + 86000)
  } finally { await stopBridge(bridge); await stopMock(mock) }
})

test('expired successful MPS without observed output tokens never invents usage or failure', async () => {
  let calls = 0
  const mock = await startMock(async (req, res) => { calls++; res.writeHead(500); res.end() })
  const taskID = 'mps-missing-token-expiry'
  const token = 'test-provider'
  const bridge = await startBridge({ FZYINGHE_BASE_URL: mock.base }, async dir => {
    await mkdir(path.join(dir, 'tasks'))
    const meta = { id: taskID, model: 'tencent-mps-superres', owner: crypto.createHash('sha256').update(token).digest('hex'), completedAt: Date.now() - 86401000, outputExpiresAt: Math.floor(Date.now() / 1000) - 1 }
    await writeFile(path.join(dir, 'tasks', `${crypto.createHash('sha256').update(taskID).digest('hex')}.json`), JSON.stringify(meta))
  })
  try {
    for (const billingOnly of [false, true]) {
      const response = await fetch(`${bridge.base}/provider/fzyinghe/v1/videos/${taskID}`, { headers: { Authorization: `Bearer ${token}`, ...(billingOnly ? { 'X-Meteor-Billing-Only': '1' } : {}) } })
      assert.equal(response.status, 200)
      const body = await response.json()
      assert.equal(body.status, 'done')
      assert.equal(body.result_expired, true)
      assert.equal(body.provider_token_usage, undefined)
      assert.equal(body.video.url, billingOnly ? `/v1/videos/${taskID}/content` : undefined)
    }
    assert.equal(calls, 0)
  } finally { await stopBridge(bridge); await stopMock(mock) }
})

test('Seedance 2.5 4K, auto duration, official options, and Seedance 2.6 guards match upstream docs', async () => {
  const requests = []
  const mock = await startMock(async (req, res) => {
    const body = JSON.parse((await readBody(req)).toString('utf8') || '{}')
    requests.push({ method: req.method, path: req.url, body })
    res.writeHead(200, { 'Content-Type': 'application/json' })
    res.end(JSON.stringify({ id: `cgt-test-${requests.length}`, status: 'queued' }))
  })
  const bridge = await startBridge({ FZYINGHE_BASE_URL: mock.base, FZY_AUTO_ASSETS_ENABLED: 'false' })
  const headers = { Authorization: 'Bearer test-provider', 'Content-Type': 'application/json' }
  try {
    const r25 = await fetch(`${bridge.base}/provider/fzyinghe/v1/videos`, {
      method: 'POST', headers,
      body: JSON.stringify({
        model: 'doubao-seedance-2.5',
        prompt: 'cinematic aerial shot',
        resolution: '4k',
        duration: -1,
        omni_reference_task_type: 'edit',
        output_format: 'mov',
        return_last_frame: true,
        priority: 3,
        execution_expires_after: 7200,
        tools: [{ type: 'web_search' }],
        safety_identifier: 'user-hash-123',
        draft_task_id: 'cgt-draft-1',
      }),
    })
    assert.equal(r25.status, 200)
    assert.equal(requests[0].path, '/v3/video/tasks')
    assert.equal(requests[0].body.resolution, '4K')
    assert.equal(requests[0].body.duration, -1)
    assert.equal(requests[0].body.ratio, 'adaptive')
    assert.equal(requests[0].body.omni_reference_task_type, 'edit')
    assert.equal(requests[0].body.output_format, 'mov')
    assert.equal(requests[0].body.return_last_frame, true)
    assert.equal(requests[0].body.priority, 3)
    assert.equal(requests[0].body.execution_expires_after, 7200)
    assert.deepEqual(requests[0].body.tools, [{ type: 'web_search' }])
    assert.equal(requests[0].body.safety_identifier, 'user-hash-123')
    assert.deepEqual(requests[0].body.content.at(-1), { type: 'draft_task', draft_task: { id: 'cgt-draft-1' } })

    // Seedance 2.5 draft requires 480p.
    const badDraft25 = await fetch(`${bridge.base}/provider/fzyinghe/v1/videos`, {
      method: 'POST', headers,
      body: JSON.stringify({ model: 'doubao-seedance-2.5', prompt: 'draft test', resolution: '720p', draft: true }),
    })
    assert.equal(badDraft25.status, 400)

    // Seedance 2.6 rejects 480p and draft mode, accepts 4K.
    const bad26Res = await fetch(`${bridge.base}/provider/fzyinghe/v1/videos`, {
      method: 'POST', headers,
      body: JSON.stringify({ model: 'doubao-seedance-2.6', prompt: 'test', resolution: '480p' }),
    })
    assert.equal(bad26Res.status, 400)
    const bad26Draft = await fetch(`${bridge.base}/provider/fzyinghe/v1/videos`, {
      method: 'POST', headers,
      body: JSON.stringify({ model: 'doubao-seedance-2.6', prompt: 'test', resolution: '720p', draft: true }),
    })
    assert.equal(bad26Draft.status, 400)
    const ok26 = await fetch(`${bridge.base}/provider/fzyinghe/v1/videos`, {
      method: 'POST', headers,
      body: JSON.stringify({ model: 'doubao-seedance-2.6', prompt: 'test 2.6', resolution: '4k', duration: 20 }),
    })
    assert.equal(ok26.status, 200)
    assert.equal(requests[1].body.resolution, '4K')

    // Seedance 2.6 Flash rejects 4K.
    const bad26f = await fetch(`${bridge.base}/provider/fzyinghe/v1/videos`, {
      method: 'POST', headers,
      body: JSON.stringify({ model: 'doubao-seedance-2.6-flash', prompt: 'test', resolution: '4K' }),
    })
    assert.equal(bad26f.status, 400)
  } finally { await stopBridge(bridge); await stopMock(mock) }
})
