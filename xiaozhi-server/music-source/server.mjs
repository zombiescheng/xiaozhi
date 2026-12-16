// 音源 HTTP 服务：给 Go 后台 music_play 工具提供 search / url / lyric。
//
// 演进过程（为什么是这个实现）：
//   1) 最初走 poc 的 LX 源脚本（Huibq），它依赖第三方中转 lxmusicapi.onrender.com；
//      该服务已不可达，getMusicUrl 全部抛 "unknow error" → 设备点歌全失败。
//   2) 改用 GD Studio 公共 API：能搜能解析，但前面挂 Cloudflare，自造 UA 直接被判 bot
//      （403「检测中」），稍高频即 1015 限流 / 520，不适合常驻服务。
//   3) 现在：直接调网易云官方接口，零第三方中转。
//      - 搜索：music.163.com/api/search/get/web
//      - 直链：music.163.com/song/media/outer/url?id=X.mp3（302 到 CDN）
//        官方只对可公开播放的曲目给直链，版权受限的 302 到 /404 —— 这是平台策略，
//        服务端据此降级到其它版本，不绕过任何付费墙。
//      实测 20 首常规曲目可播 14 首，失效的都是原版版权曲（会优先给同名的可播版本）。
//
//   4) 增加「外部 LX 音源」优先通道（MUSIC_LX_API_URL / MUSIC_LX_API_KEY）：
//      LX 音源服务（如聆澜音源）能拿到网易云匿名接口不给的版权曲直链。
//      解析顺序：外部音源 → 网易官方直链，任一步成功即返回。
//      外部音源不可达时自动降级并只在日志里提示，不影响点歌主流程。
//
// 环境变量：
//   MUSIC_SOURCE_PORT     监听端口（默认 8010）
//   MUSIC_HTTP_TIMEOUT    单次上游超时毫秒（默认 12000）
//   MUSIC_PROBE_COUNT     搜索后探测可播性的条数（默认 5，0 = 不探测）
//                         探测会多花时间，点歌体验优先于“把不可播的排到最后”
//   MUSIC_LX_API_URL      外部 LX 音源基址（例：https://xxx/api，末尾不要带 /music）
//   MUSIC_LX_API_KEY      外部音源 Key（作为 X-API-Key 请求头）
//   MUSIC_LX_SOURCE       外部音源平台标识（默认 wy = 网易云）
import http from 'node:http'
import fs from 'node:fs'
import path from 'node:path'
import { fileURLToPath } from 'node:url'
import * as sources from './sources.mjs'
import * as settings from './settings.mjs'

// ---- .env 注入 ----
// 音源 Key 属于私有凭据，放在 xiaozhi-server/.env（不入库），不写进任何入库文件。
// 只补齐缺失项，不覆盖外部已设置的变量。
function loadDotEnv() {
  const file = path.join(path.dirname(fileURLToPath(import.meta.url)), '..', '.env')
  let text
  try {
    text = fs.readFileSync(file, 'utf8')
  } catch {
    return
  }
  for (const raw of text.split(/\r?\n/)) {
    const line = raw.trim()
    if (!line || line.startsWith('#')) continue
    const eq = line.indexOf('=')
    if (eq < 1) continue
    const key = line.slice(0, eq).trim()
    let val = line.slice(eq + 1).trim()
    if ((val.startsWith('"') && val.endsWith('"')) || (val.startsWith("'") && val.endsWith("'"))) {
      val = val.slice(1, -1)
    }
    if (!(key in process.env)) process.env[key] = val
  }
}
loadDotEnv()

const PORT = parseInt(process.env.MUSIC_SOURCE_PORT || '8010', 10)
const TIMEOUT = parseInt(process.env.MUSIC_HTTP_TIMEOUT || '12000', 10)
const PROBE_COUNT = parseInt(process.env.MUSIC_PROBE_COUNT || '5', 10)
const UA = 'Mozilla/5.0 (Windows NT 10.0; Win64; x64) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/120.0 Safari/537.36'
const NC = 'https://music.163.com'

// ---- 外部 LX 音源（可选）----
// 只在配置了 URL 时启用；Key 与 URL 一起从环境变量读，避免写死在代码里。
const LX_API_URL = (process.env.MUSIC_LX_API_URL || '').trim().replace(/\/+$/, '')
const LX_API_KEY = (process.env.MUSIC_LX_API_KEY || '').trim()
const LX_SOURCE = (process.env.MUSIC_LX_SOURCE || 'wy').trim()
const lxState = { configured: !!LX_API_URL, ok: false, lastError: '', lastOKAt: 0, checkedAt: 0, failCount: 0, coolDownUntil: 0 }
const LX_FAIL_LIMIT = 2
const LX_COOLDOWN_MS = 60 * 1000

// ---- 上游请求：串行化 + 超时 + 重试 ----
// 网易云对匿名高频请求会短暂 460/403，串行 + 退避能稳住在服务内部。
let chain = Promise.resolve()
function serialize(fn) {
  const run = chain.then(fn, fn)
  chain = run.catch(() => {})
  return run
}
const sleep = ms => new Promise(r => setTimeout(r, ms))

async function fetchWithTimeout(url, opts = {}, timeout = TIMEOUT) {
  const ac = new AbortController()
  const timer = setTimeout(() => ac.abort(), timeout)
  try {
    return await fetch(url, { ...opts, signal: ac.signal })
  } finally {
    clearTimeout(timer)
  }
}

function headers(extra = {}) {
  return { 'User-Agent': UA, Referer: NC + '/', ...extra }
}

// ---- 缓存 ----
const searchCache = new Map() // keyword -> { at, songs }
const urlCache = new Map()    // key -> { at, url, probeOnly }
const songMeta = new Map()    // key -> { name, singer, platform, songInfo }
// songInfoCache: 搜索返回的每首歌用 infoKey 关联其平台解析所需的原始字段（hash/songmid/typeUrl 等）
const songInfoCache = new Map()
const SEARCH_TTL = 10 * 60 * 1000
const URL_TTL = 20 * 60 * 1000 // 网易 CDN 直链有时效，缓存别放太久

// ---- HTTP 工具 ----
function sendJSON(res, code, obj) {
  const body = JSON.stringify(obj)
  res.writeHead(code, {
    'Content-Type': 'application/json; charset=utf-8',
    'Content-Length': Buffer.byteLength(body),
  })
  res.end(body)
}
async function readBody(req) {
  const chunks = []
  for await (const c of req) chunks.push(c)
  if (!chunks.length) return {}
  try { return JSON.parse(Buffer.concat(chunks).toString('utf8')) } catch { return {} }
}

// ---- 后台自定义源管理 API ----
// 前端只访问 Go 后台（同源），Go 后台把这些请求转发到这里。
async function handleSources(url, req, res) {
  const p = url.pathname
  try {
    if (p === '/sources' && req.method === 'GET') {
      return sendJSON(res, 200, { ok: true, sources: sources.list(), summary: sources.summary() })
    }
    if (p === '/sources/validate' && req.method === 'POST') {
      const { code } = await readBody(req)
      const r = await sources.validate(code)
      return sendJSON(res, 200, { ok: true, ...r })
    }
    if (p === '/sources/upload' && req.method === 'POST') {
      const { code, fileName, visibility } = await readBody(req)
      const item = await sources.add({ code, fileName, origin: 'upload', visibility })
      clearResolveCaches()
      return sendJSON(res, 200, { ok: true, source: item })
    }
    if (p === '/sources/import-url' && req.method === 'POST') {
      const { url: remote, visibility } = await readBody(req)
      const item = await sources.importFromUrl({ url: remote, visibility })
      clearResolveCaches()
      return sendJSON(res, 200, { ok: true, source: item })
    }
    if (p === '/sources/batch' && req.method === 'POST') {
      const { ids, action } = await readBody(req)
      const r = sources.batch({ ids: Array.isArray(ids) ? ids : [], action })
      clearResolveCaches()
      return sendJSON(res, 200, { ok: true, ...r })
    }
    if (p === '/sources/code' && req.method === 'GET') {
      const id = url.searchParams.get('id') || ''
      const r = sources.getCode(id)
      if (!r) return sendJSON(res, 404, { ok: false, error: '源不存在' })
      return sendJSON(res, 200, { ok: true, ...r })
    }
    if (p === '/sources/update' && req.method === 'POST') {
      const { id, code } = await readBody(req)
      const item = await sources.update({ id, code })
      if (!item) return sendJSON(res, 404, { ok: false, error: '源不存在' })
      clearResolveCaches()
      return sendJSON(res, 200, { ok: true, source: item })
    }
    if (p === '/sources/delete' && req.method === 'POST') {
      const { id } = await readBody(req)
      const r = sources.remove(id)
      clearResolveCaches()
      return sendJSON(res, 200, { ok: true, removed: !!r, error: r ? '' : '源不存在' })
    }
    return sendJSON(res, 404, { ok: false, error: 'not found' })
  } catch (e) {
    return sendJSON(res, 200, { ok: false, error: e?.message || String(e) })
  }
}

function clearResolveCaches() {
  // 源变更后清掉直链缓存，避免继续用旧源的直链
  urlCache.clear()
}

// ---- 关键词清洗 ----
// LLM 常把整句「播放周杰伦的稻香」塞进 keyword，直接搜命中率差。
// 逐步降级：原词 → 去掉指令词 → 取「的」后面的核心词。
function keywordCandidates(raw) {
  const out = []
  const push = s => {
    s = (s || '').trim().replace(/^[，,。.\s]+|[，,。.\s]+$/g, '')
    if (s && !out.includes(s)) out.push(s)
  }
  push(raw)
  const stripped = raw.replace(/^(请|帮我|给我|我想听|想听|来一首|来首|播放|放一首|放首|放一下|放)\s*/g, '')
  push(stripped)
  if (stripped.includes('的')) push(stripped.split('的').pop())
  return out
}

// ---- 搜索 ----
async function searchSongs(kw) {
  const r = await serialize(() => fetchWithTimeout(
    `${NC}/api/search/get/web?s=${encodeURIComponent(kw)}&type=1&limit=20`,
  ))
  if (!r.ok) throw new Error(`网易云搜索 HTTP ${r.status}`)
  const j = await r.json()
  const songs = (j?.result?.songs) || []
  return songs.map(s => {
    const id = String(s.id)
    const singer = (s.artists || []).map(a => a.name).join('/')
    const name = s.name || ''
    songMeta.set(id, { name, singer })
    return {
      id,
      source: 'netease',
      name,
      singer,
      album: s.album?.name || '',
      duration: s.duration || 0,
    }
  })
}

// ---- 外部 LX 音源解析 ----
// 协议与 LX Music 音源脚本一致：GET {API}/music/url?source=&songId=&quality=
// 业务码 0/200 视为成功，body.url 为直链。网易云曲目 id 直接当 songId 传。
async function lxResolve(id, quality = '320k') {
  if (!LX_API_URL) return ''
  // 熔断：连续失败后 60 秒内不再尝试，避免每首歌都等一次超时拖慢点歌
  if (Date.now() < lxState.coolDownUntil) return ''
  const fail = (msg) => {
    lxState.ok = false
    lxState.lastError = msg
    lxState.checkedAt = Date.now()
    lxState.failCount++
    if (lxState.failCount >= LX_FAIL_LIMIT && Date.now() >= lxState.coolDownUntil) {
      lxState.coolDownUntil = Date.now() + LX_COOLDOWN_MS
      console.warn(`[music-source] 外部音源连续失败 ${lxState.failCount} 次（${msg}），暂停调用 ${LX_COOLDOWN_MS / 1000}s`)
    }
    return ''
  }
  const h = {
    'User-Agent': 'lx-music-request/2.9.0',
    Accept: 'application/json',
  }
  if (LX_API_KEY) h['X-API-Key'] = LX_API_KEY
  const u = `${LX_API_URL}/music/url?source=${encodeURIComponent(LX_SOURCE)}&songId=${encodeURIComponent(id)}&quality=${encodeURIComponent(quality)}`
  try {
    const r = await serialize(() => fetchWithTimeout(u, { headers: h }, Math.min(TIMEOUT, 8000)))
    if (!r.ok) return fail(`HTTP ${r.status}`)
    const j = await r.json().catch(() => null)
    const code = Number(j?.code)
    if ((code === 0 || code === 200) && typeof j?.url === 'string' && /^https?:\/\//.test(j.url)) {
      lxState.ok = true
      lxState.lastOKAt = Date.now()
      lxState.checkedAt = Date.now()
      lxState.failCount = 0
      lxState.lastError = ''
      return j.url
    }
    return fail((j && (j.message || `code=${j.code}`)) || '外部音源未返回直链')
  } catch (e) {
    return fail(e?.name === 'AbortError' ? '外部音源超时' : String(e?.message || e))
  }
}

// 探测单首是否有官方直链（只发 HEAD，不下载内容）
async function probeUrl(id, quality = '') {
  const cached = urlCache.get(id)
  if (cached && Date.now() - cached.at < URL_TTL) return cached.url
  const q = quality || settings.current().default_quality

  // 1) 外部音源优先（旧 .env 单源通道，保留兼容）
  const lxUrl = await lxResolve(id, q)
  if (lxUrl) {
    urlCache.set(id, { at: Date.now(), url: lxUrl, from: 'lx' })
    return lxUrl
  }

  // 1.5) 后台自定义源（可管理，多源按启用顺序尝试）
  const custom = await sources.resolveUrl(id, q)
  if (custom?.url) {
    urlCache.set(id, { at: Date.now(), url: custom.url, from: 'custom' })
    return custom.url
  }

  // 2) 网易官方直链兜底
  try {
    const r = await serialize(() => fetchWithTimeout(
      `${NC}/song/media/outer/url?id=${id}.mp3`,
      { headers: headers(), redirect: 'manual' },
      4000,
    ))
    const loc = r.headers.get('location') || ''
    if (r.status === 302 && loc && !loc.includes('/404') && /\.(mp3|m4a|flac)/i.test(loc.split('?')[0])) {
      urlCache.set(id, { at: Date.now(), url: loc, from: 'netease' })
      return loc
    }
  } catch { /* 探测失败按不可播处理，不影响主流程 */ }
  return ''
}

// 并发探测（限 3）并给结果打 playable 标记，可播的排前面。
// 这样「播放稻香」不会因为排第一的是版权受限原版而整轮失败。
async function annotatePlayable(songs) {
  if (PROBE_COUNT <= 0 || !songs.length) return songs
  const head = songs.slice(0, PROBE_COUNT)
  const rest = songs.slice(PROBE_COUNT)
  const results = new Array(head.length)
  let cursor = 0
  const workers = Array.from({ length: Math.min(3, head.length) }, async () => {
    while (cursor < head.length) {
      const i = cursor++
      results[i] = { song: head[i], url: await probeUrl(head[i].id) }
    }
  })
  await Promise.all(workers)
  const playable = results.filter(x => x.url).map(x => ({ ...x.song, playable: true }))
  const unplayable = results.filter(x => !x.url).map(x => ({ ...x.song, playable: false }))
  return [...playable, ...unplayable, ...rest]
}

// infoKey：平台+songmid 组成，作为搜索结果 ↔ 解析请求的关联键。
function infoKey(platform, songmid) {
  return `${platform}:${songmid}`
}

// 缓存某首歌的平台解析信息，供 /url 取回（不返回给浏览器）
function rememberSong(platform, song) {
  const key = infoKey(platform, song.songmid || song.id)
  songMeta.set(key, {
    name: song.name, singer: song.singer, platform,
    songmid: song.songmid || song.id, hash: song.hash || '',
    songInfo: song._raw || song,
  })
  return key
}

// 非网易平台搜索：走 inki api.search(platform, kw)
async function doSearchPlatform(keyword, platform) {
  const cacheKey = `${platform}::${keyword}`
  const cached = searchCache.get(cacheKey)
  if (cached && Date.now() - cached.at < SEARCH_TTL) return cached.songs

  for (const kw of keywordCandidates(keyword)) {
    let songs
    try {
      songs = await sources.searchPlatform(platform, kw, { limit: 20, withRaw: true })
    } catch (e) {
      console.warn(`[music-source] [${platform}] 搜索「${kw}」失败: ${e.message}`)
      continue
    }
    if (!songs.length) continue

    // 存原始 songInfo，生成 info_key；对外响应去掉 _raw
    const out = songs.map((s) => {
      const key = rememberSong(platform, s)
      const { _raw, ...rest } = s
      return { ...rest, info_key: key, playable: undefined }
    })
    searchCache.set(cacheKey, { at: Date.now(), songs: out })
    console.log(`[music-source] [${platform}] 搜索「${kw}」命中 ${out.length} 首`)
    return out
  }
  console.log(`[music-source] [${platform}] 搜索「${keyword}」无结果`)
  return []
}

async function doSearch(keyword, platform = 'wy') {
  if (platform && platform !== 'wy') return doSearchPlatform(keyword, platform)

  const cached = searchCache.get(keyword)
  if (cached && Date.now() - cached.at < SEARCH_TTL) return cached.songs

  for (const kw of keywordCandidates(keyword)) {
    let songs
    try {
      songs = await searchSongs(kw)
    } catch (e) {
      console.warn(`[music-source] 搜索「${kw}」失败: ${e.message}`)
      continue
    }
    if (!songs.length) continue

    const annotated = await annotatePlayable(songs)
    // 网易官方曲目也记住 meta（兼容 info_key 缺失的旧请求）
    for (const s of annotated) {
      songMeta.set(String(s.id), { name: s.name, singer: s.singer, platform: 'wy' })
    }
    // 只统计真正探测过的条目：未探测的 playable 是 undefined，不能算成“可播”。
    const probedOK = annotated.filter(s => s.playable === true).length
    const probedBad = annotated.filter(s => s.playable === false).length
    searchCache.set(keyword, { at: Date.now(), songs: annotated })
    console.log(`[music-source] 搜索「${kw}」命中 ${annotated.length} 首，探测 ${probedOK + probedBad} 首（可播 ${probedOK}，不可播 ${probedBad}），其余未探测（原始词「${keyword}」）`)
    return annotated
  }
  console.log(`[music-source] 搜索「${keyword}」无结果`)
  return []
}

async function doResolve(id, { platform = 'wy', quality = '', infoKey: ikey = '' } = {}) {
  // 非网易平台：用搜索时记住的原始 songInfo 调对应源的 getMusicUrl
  if (platform && platform !== 'wy') {
    const cacheKey = ikey || infoKey(platform, id)
    const meta = songMeta.get(cacheKey) || {}
    const songInfo = meta.songInfo
    if (!songInfo) throw new Error(`缺少 [${platform}] 曲目的解析信息，请重新搜索`)
    const q = quality || settings.current().default_quality
    const r = await sources.resolveWithPlatform(platform, { ...songInfo, sourceId: meta.sourceId }, q)
    if (!r) throw new Error(`[${settings.PLATFORM_LABELS[platform] || platform}] 音源未能解析该曲目，试试换一首或换个平台`)
    return { url: r.url, from: r.from, quality: r.quality }
  }

  const cached = urlCache.get(id)
  if (cached && Date.now() - cached.at < URL_TTL) return { url: cached.url, from: cached.from || 'netease' }
  const url = await probeUrl(id, quality)
  if (!url) {
    const hint = lxState.configured
      ? `（外部音源：${lxState.lastError || '未返回直链'}）`
      : '（未配置外部音源，仅网易云匿名可用曲目）'
    throw new Error(`该曲目暂无可用播放地址${hint}，换一首同名的通常可播`)
  }
  const from = urlCache.get(id)?.from || 'netease'
  return { url, from }
}

async function doLyric(id) {
  try {
    const r = await serialize(() => fetchWithTimeout(`${NC}/api/song/lyric?id=${id}&lv=1&kv=1&tv=-1`, { headers: headers() }))
    const j = await r.json()
    const text = j?.lrc?.lyric || ''
    return { ok: !!text, lyric: text }
  } catch (e) {
    return { ok: false, error: e.message, lyric: '' }
  }
}

// ---- HTTP 路由 ----
const server = http.createServer(async (req, res) => {
  // Only the Go proxy calls this internal API. Reject direct browser writes.
  if (req.headers.origin || req.headers['sec-fetch-site']) {
    return sendJSON(res, 403, { error: 'use the authenticated admin API' })
  }
  const url = new URL(req.url, `http://127.0.0.1:${PORT}`)
  try {
    if (url.pathname === '/healthz') {
      return sendJSON(res, 200, {
        ok: true,
        source: lxState.ok ? 'lx-source' : 'netease-official',
        platform: 'netease',
        uptime_sec: Math.round(process.uptime()),
        cache: { search: searchCache.size, url: urlCache.size },
        lx_source: {
          configured: lxState.configured,
          url: lxState.configured ? LX_API_URL.replace(/\/\/([^/]+)/, '//$1') : '',
          platform: LX_SOURCE,
          ok: lxState.ok,
          lastError: lxState.lastError,
          lastOKAt: lxState.lastOKAt ? new Date(lxState.lastOKAt).toISOString() : '',
        },
        custom_sources: sources.summary(),
        preferences: {
          default_platform: settings.current().default_platform,
          default_quality: settings.current().default_quality,
        },
      })
    }
    if (url.pathname.startsWith('/sources')) {
      return await handleSources(url, req, res)
    }
    if (url.pathname === '/settings') {
      if (req.method === 'GET') return sendJSON(res, 200, { ok: true, ...settings.get() })
      if (req.method === 'POST') {
        const body = await readBody(req)
        try {
          return sendJSON(res, 200, { ok: true, ...settings.update(body) })
        } catch (e) {
          return sendJSON(res, 200, { ok: false, error: e.message })
        }
      }
    }
    if (url.pathname === '/search' && req.method === 'POST') {
      const { keyword, platform } = await readBody(req)
      if (!keyword) return sendJSON(res, 400, { error: 'keyword required' })
      const plat = String(platform || settings.current().default_platform || 'wy')
      const songs = await doSearch(String(keyword), plat)
      return sendJSON(res, 200, { keyword, platform: plat, count: songs.length, songs })
    }
    if (url.pathname === '/url' && req.method === 'POST') {
      const { id, platform, quality, info_key } = await readBody(req)
      if (!id && !info_key) return sendJSON(res, 400, { error: 'id required' })
      const cur = settings.current()
      const plat = String(platform || cur.default_platform || 'wy')
      try {
        const r = await doResolve(String(id || ''), {
          platform: plat,
          quality: quality || cur.default_quality,
          infoKey: info_key || '',
        })
        const meta = songMeta.get(info_key || infoKey(plat, id)) || songMeta.get(String(id)) || {}
        return sendJSON(res, 200, {
          ok: true, url: r.url, source: r.from,
          quality: r.quality || (r.from === 'lx' ? '320k' : cur.default_quality),
          platform: plat,
          name: meta.name || '', singer: meta.singer || '',
        })
      } catch (e) {
        return sendJSON(res, 200, { ok: false, error: e.message })
      }
    }
    if (url.pathname === '/lyric' && req.method === 'POST') {
      const { id } = await readBody(req)
      if (!id) return sendJSON(res, 400, { error: 'id required' })
      return sendJSON(res, 200, await doLyric(String(id)))
    }
    sendJSON(res, 404, { error: 'not found' })
  } catch (e) {
    console.error('[music-source] 请求异常:', e)
    sendJSON(res, 500, { error: e.message })
  }
})

const listenHost = process.env.MUSIC_SOURCE_LISTEN || '127.0.0.1'
server.listen(PORT, listenHost, () => {
  const lx = LX_API_URL ? `外部音源已配置(${LX_SOURCE}) ${LX_API_URL}` : '外部音源未配置，仅网易云官方接口'
  console.log(`[music-source] 监听 http://${listenHost}:${PORT} 音源=${lx}`)
})
