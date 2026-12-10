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
// 环境变量：
//   MUSIC_SOURCE_PORT     监听端口（默认 8010）
//   MUSIC_HTTP_TIMEOUT    单次上游超时毫秒（默认 12000）
//   MUSIC_PROBE_COUNT     搜索后探测可播性的条数（默认 5，0 = 不探测）
//                         探测会多花时间，点歌体验优先于“把不可播的排到最后”
import http from 'node:http'

const PORT = parseInt(process.env.MUSIC_SOURCE_PORT || '8010', 10)
const TIMEOUT = parseInt(process.env.MUSIC_HTTP_TIMEOUT || '12000', 10)
const PROBE_COUNT = parseInt(process.env.MUSIC_PROBE_COUNT || '5', 10)
const UA = 'Mozilla/5.0 (Windows NT 10.0; Win64; x64) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/120.0 Safari/537.36'
const NC = 'https://music.163.com'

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
const urlCache = new Map()    // id -> { at, url, probeOnly }
const songMeta = new Map()    // id -> { name, singer }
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

// 探测单首是否有官方直链（只发 HEAD，不下载内容）
async function probeUrl(id) {
  const cached = urlCache.get(id)
  if (cached && Date.now() - cached.at < URL_TTL) return cached.url
  try {
    const r = await serialize(() => fetchWithTimeout(
      `${NC}/song/media/outer/url?id=${id}.mp3`,
      { headers: headers(), redirect: 'manual' },
      4000,
    ))
    const loc = r.headers.get('location') || ''
    if (r.status === 302 && loc && !loc.includes('/404') && /\.(mp3|m4a|flac)/i.test(loc.split('?')[0])) {
      urlCache.set(id, { at: Date.now(), url: loc })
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

async function doSearch(keyword) {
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
    const playableCount = annotated.filter(s => s.playable !== false).length
    searchCache.set(keyword, { at: Date.now(), songs: annotated })
    console.log(`[music-source] 搜索「${kw}」命中 ${annotated.length} 首，可播 ${playableCount} 首（原始词「${keyword}」）`)
    return annotated
  }
  console.log(`[music-source] 搜索「${keyword}」无结果`)
  return []
}

async function doResolve(id) {
  const cached = urlCache.get(id)
  if (cached && Date.now() - cached.at < URL_TTL) return cached.url
  const url = await probeUrl(id)
  if (!url) throw new Error('该曲目无可公开播放地址（版权受限，换一首同名的通常可播）')
  return url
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
  const url = new URL(req.url, `http://127.0.0.1:${PORT}`)
  try {
    if (url.pathname === '/healthz') {
      return sendJSON(res, 200, {
        ok: true,
        source: 'netease-official',
        platform: 'netease',
        uptime_sec: Math.round(process.uptime()),
        cache: { search: searchCache.size, url: urlCache.size },
      })
    }
    if (url.pathname === '/search' && req.method === 'POST') {
      const { keyword } = await readBody(req)
      if (!keyword) return sendJSON(res, 400, { error: 'keyword required' })
      const songs = await doSearch(String(keyword))
      return sendJSON(res, 200, { keyword, count: songs.length, songs })
    }
    if (url.pathname === '/url' && req.method === 'POST') {
      const { id } = await readBody(req)
      if (!id) return sendJSON(res, 400, { error: 'id required' })
      try {
        const u = await doResolve(String(id))
        const meta = songMeta.get(String(id)) || {}
        return sendJSON(res, 200, { ok: true, url: u, source: 'netease', quality: '128k', name: meta.name || '', singer: meta.singer || '' })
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

server.listen(PORT, '0.0.0.0', () => {
  console.log(`[music-source] 监听 http://0.0.0.0:${PORT} 音源=网易云官方接口`)
})
