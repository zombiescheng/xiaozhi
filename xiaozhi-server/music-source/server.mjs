// M3 音源 HTTP 服务：把 PoC 验证过的 inki-music-api + LX 源脚本包装成标准 HTTP 接口。
// 供 Go 后台 music_play 工具调用。零框架，仅 Node 内置 http + inki-music-api。
//
// 环境变量：
//   MUSIC_SOURCE_FILE  LX 源脚本路径（默认 ../poc-music-source/my-source.js 的相对引用）
//   MUSIC_SOURCE_PORT  监听端口（默认 8010）
//   MUSIC_PLATFORMS    搜索平台优先级，逗号分隔（默认 kw,kg,tx,wy,mg）
import http from 'node:http'
import { readFileSync } from 'node:fs'
import { fileURLToPath } from 'node:url'
import path from 'node:path'
import { MusicApi } from 'inki-music-api'

const HERE = path.dirname(fileURLToPath(import.meta.url))
const SOURCE_FILE = process.env.MUSIC_SOURCE_FILE ||
  path.resolve(HERE, '../../poc-music-source/my-source.js')
const PORT = parseInt(process.env.MUSIC_SOURCE_PORT || '8010', 10)
const PLATFORMS = (process.env.MUSIC_PLATFORMS || 'kw,kg,tx,wy,mg').split(',').map(s => s.trim()).filter(Boolean)

// ---- 加载源脚本（进程启动时一次）----
const api = new MusicApi({ requestTimeout: 20000, initTimeout: 20000 })
let platforms = []
try {
  const code = readFileSync(SOURCE_FILE, 'utf8')
  await api.loadSourceFromCode(code)
  platforms = api.getSupportedPlatforms()
  console.log(`[music-source] 源脚本加载成功: ${SOURCE_FILE}`)
  console.log(`[music-source] 支持平台: ${platforms.join(', ')}`)
} catch (e) {
  console.error(`[music-source] 源脚本加载失败: ${e.message}`)
  console.error(`[music-source] 路径: ${SOURCE_FILE}`)
  process.exit(1)
}

// ---- 内存缓存：search 结果按 id 缓存，供 /url /lyric 取完整 song 对象 ----
// inki-music-api 的 getMusicUrl 需要完整 song 对象（含 id/mid 等），不能只传 id 字符串。
const songCache = new Map()
let cacheSeq = 0

function cacheSong(source, song) {
  const id = `s${++cacheSeq}`
  songCache.set(id, { source, song })
  return id
}

// ---- HTTP 工具 ----
function sendJSON(res, code, obj) {
  const body = JSON.stringify(obj)
  res.writeHead(code, { 'Content-Type': 'application/json; charset=utf-8', 'Content-Length': Buffer.byteLength(body) })
  res.end(body)
}
async function readBody(req) {
  const chunks = []
  for await (const c of req) chunks.push(c)
  if (!chunks.length) return {}
  try { return JSON.parse(Buffer.concat(chunks).toString('utf8')) } catch { return {} }
}

// ---- 接口实现 ----
async function doSearch(keyword) {
  const songs = []
  for (const source of PLATFORMS) {
    try {
      const res = await api.search(source, keyword, { page: 1, limit: 5 })
      const list = Array.isArray(res) ? res : (res?.list || [])
      for (const s of list) {
        const id = cacheSong(source, s)
        songs.push({
          id,
          source,
          name: s.name || s.songname || '',
          singer: s.singer || s.artist || s.ar?.map(a => a.name).join('/') || '',
          album: s.album || s.al?.name || '',
          duration: s.duration || s.dt || 0,
        })
        if (songs.length >= 20) break
      }
    } catch (e) {
      console.warn(`[music-source] ${source} 搜索失败: ${e.message.slice(0, 100)}`)
    }
    if (songs.length >= 20) break
  }
  return songs
}

const server = http.createServer(async (req, res) => {
  const url = new URL(req.url, `http://127.0.0.1:${PORT}`)
  try {
    if (url.pathname === '/healthz') {
      return sendJSON(res, 200, { ok: true, source: SOURCE_FILE, platforms })
    }
    if (url.pathname === '/platforms') {
      return sendJSON(res, 200, { platforms, search_order: PLATFORMS })
    }
    if (url.pathname === '/search' && req.method === 'POST') {
      const { keyword } = await readBody(req)
      if (!keyword) return sendJSON(res, 400, { error: 'keyword required' })
      const songs = await doSearch(String(keyword))
      return sendJSON(res, 200, { keyword, count: songs.length, songs })
    }
    if (url.pathname === '/url' && req.method === 'POST') {
      const { id, quality } = await readBody(req)
      const cached = songCache.get(id)
      if (!cached) return sendJSON(res, 404, { error: 'song id not found (expired or invalid)', id })
      try {
        const q = quality || '128k'
        const result = await api.getMusicUrl(cached.source, cached.song, q)
        // getMusicUrl 可能返回字符串或对象
        const playUrl = typeof result === 'string' ? result : (result?.url || result?.link || '')
        return sendJSON(res, 200, {
          ok: !!playUrl,
          url: playUrl,
          source: cached.source,
          quality: q,
          name: cached.song.name || '',
        })
      } catch (e) {
        return sendJSON(res, 200, { ok: false, error: e.message.slice(0, 200) })
      }
    }
    if (url.pathname === '/lyric' && req.method === 'POST') {
      const { id } = await readBody(req)
      const cached = songCache.get(id)
      if (!cached) return sendJSON(res, 404, { error: 'song id not found' })
      try {
        const lyric = await api.getLyric(cached.source, cached.song)
        const text = typeof lyric === 'string' ? lyric : (lyric?.lyric || '')
        return sendJSON(res, 200, { ok: true, lyric: text })
      } catch (e) {
        return sendJSON(res, 200, { ok: false, error: e.message.slice(0, 200), lyric: '' })
      }
    }
    sendJSON(res, 404, { error: 'not found' })
  } catch (e) {
    console.error('[music-source] 请求异常:', e)
    sendJSON(res, 500, { error: e.message })
  }
})

server.listen(PORT, '0.0.0.0', () => {
  console.log(`[music-source] 监听 http://0.0.0.0:${PORT}`)
})
