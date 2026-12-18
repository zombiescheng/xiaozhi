// 自定义源管理：LX 音源脚本的持久化、元信息解析、运行时加载与聚合解析。
//
// 设计要点：
//   - 每个源脚本文本单独存 data/scripts/<id>.js，元数据存 data/sources.json。
//   - 元信息（name/version/author/description）与平台列表由 inki-music-api 加载脚本后读取，
//     不自己去正则硬解析，保证与真实运行时一致。
//   - 启用的源在首次解析直链时懒加载为 MusicApi 实例并缓存；编辑/删除时失效缓存。
//   - 聚合解析：按启用的源顺序尝试 getMusicUrl(wy, id)，任一成功即返回；
//     全部失败由 server.mjs 降级到网易官方直链。这把旧的「单个 .env 外部源」升级为
//     「后台可管理的多源通道」，且完全兼容旧方式（server.mjs 仍保留 env 单源兜底）。
import fs from 'node:fs'
import path from 'node:path'
import crypto from 'node:crypto'
import { fileURLToPath } from 'node:url'
import { MusicApi } from 'inki-music-api'

const HERE = path.dirname(fileURLToPath(import.meta.url))
const DATA_DIR = path.join(HERE, 'data')
const SCRIPTS_DIR = path.join(DATA_DIR, 'scripts')
const INDEX_FILE = path.join(DATA_DIR, 'sources.json')
const MAX_SCRIPT_BYTES = 2 * 1024 * 1024 // 单脚本 2MB 上限
const INIT_TIMEOUT = 12000
const RESOLVE_TIMEOUT = 8000

for (const d of [DATA_DIR, SCRIPTS_DIR]) {
  if (!fs.existsSync(d)) fs.mkdirSync(d, { recursive: true })
}

// LX 平台 key → 中文短标签（与LX Music客户端一致）
const PLATFORM_LABELS = {
  wy: '网易', tx: 'QQ', qs: 'QQ', kg: '酷狗',
  kw: '酷我', mg: '咪咕', sd: 'QQ',
  bilibili: 'B站', joox: 'JOOX', kugou: '酷狗', kuwo: '酷我',
}
export function platformLabel(key) {
  return PLATFORM_LABELS[key] || String(key || '').toUpperCase()
}

// ---- 持久化 ----
function readIndex() {
  try {
    const arr = JSON.parse(fs.readFileSync(INDEX_FILE, 'utf8'))
    return Array.isArray(arr) ? arr : []
  } catch {
    return []
  }
}

function writeIndex(arr) {
  const tmp = INDEX_FILE + '.tmp'
  fs.writeFileSync(tmp, JSON.stringify(arr, null, 2), 'utf8')
  fs.renameSync(tmp, INDEX_FILE)
}

function newId() {
  return 'src_' + Date.now().toString(36) + '_' + crypto.randomBytes(3).toString('hex')
}

function scriptPath(fileName) {
  // fileName 由服务端生成，杜绝路径穿越
  return path.join(SCRIPTS_DIR, path.basename(fileName))
}

function withTimeout(promise, ms, label = '操作') {
  return Promise.race([
    promise,
    new Promise((_, rej) => setTimeout(() => rej(new Error(label + '超时')), ms)),
  ])
}

// 脚本加载期间抑制其 console 输出（LX 源普遍会打印初始化/更新日志），避免刷屏。
async function quiet(fn) {
  const bak = { log: console.log, warn: console.warn, error: console.error, info: console.info }
  const noop = () => {}
  console.log = console.warn = console.error = console.info = noop
  try {
    return await fn()
  } finally {
    Object.assign(console, bak)
  }
}

// ---- 元信息解析：用 inki 真实加载脚本后读取 ----
async function parseScript(code) {
  if (!code || typeof code !== 'string') throw new Error('脚本内容为空')
  if (Buffer.byteLength(code, 'utf8') > MAX_SCRIPT_BYTES) throw new Error('脚本超过 2MB 上限')
  const api = new MusicApi({ initTimeout: INIT_TIMEOUT, requestTimeout: INIT_TIMEOUT })
  const inst = await quiet(() => withTimeout(api.loadSourceFromCode(code), INIT_TIMEOUT, '脚本初始化'))
  const meta = inst?.meta || {}
  let platforms = []
  try {
    const list = await quiet(() => withTimeout(api.getSupportedSourceList(), 3000, '读取平台列表'))
    platforms = (list || []).map((x) => x.key).filter(Boolean)
  } catch {
    // 部分源 send 的 sources 结构不标准，留空即可，不影响加载
  }
  return {
    name: String(meta.name || '未命名音源').slice(0, 120),
    description: String(meta.description || '').slice(0, 300),
    version: String(meta.version || '').slice(0, 40),
    author: String(meta.author || '').slice(0, 120),
    platforms,
    meta,
  }
}

// 内置网易云官方音源：不落盘、不可编辑/删除/启用禁用，仅用于展示与统计。
export const BUILTIN_ID = 'builtin_netease'
const BUILTIN_SOURCE = Object.freeze({
  id: BUILTIN_ID,
  name: '网易云音乐（内置官方源）',
  description: '系统内置的网易云官方音源：搜索与公开曲目直链解析，无需脚本',
  version: 'builtin',
  author: '系统内置',
  platforms: ['wy'],
  size: 0,
  enabled: true,
  origin: 'builtin',
  builtin: true,
  url: '',
  fileName: '',
  status: 'ok',
  lastError: '',
  createdAt: '',
  updatedAt: '',
})

function assertMutable(id) {
  if (id === BUILTIN_ID) throw new Error('内置音源不可编辑、删除或禁用')
}

function publicItem(x) {
  return {
    id: x.id,
    name: x.name,
    builtin: !!x.builtin || x.origin === 'builtin',
    description: x.description || '',
    version: x.version || '',
    author: x.author || '',
    platforms: x.platforms || [],
    size: x.size || 0,
    enabled: !!x.enabled,
    origin: x.origin || 'upload',
    url: x.url || '',
    fileName: x.fileName || '',
    status: x.status || 'ok',
    lastError: x.lastError || '',
    createdAt: x.createdAt || '',
    updatedAt: x.updatedAt || '',
  }
}

// ---- 运行时缓存 ----
const runtime = new Map() // id -> { api, meta, platforms }

async function getRuntime(item) {
  const cached = runtime.get(item.id)
  if (cached) return cached
  const code = fs.readFileSync(scriptPath(item.fileName), 'utf8')
  const api = new MusicApi({ initTimeout: INIT_TIMEOUT, requestTimeout: RESOLVE_TIMEOUT })
  const inst = await quiet(() => withTimeout(api.loadSourceFromCode(code), INIT_TIMEOUT, '脚本初始化'))
  const rt = { api, meta: inst?.meta || {}, platforms: item.platforms || [] }
  runtime.set(item.id, rt)
  return rt
}

function invalidateRuntime(id) {
  const rt = runtime.get(id)
  // 清掉 inki 内部缓存，避免脚本更新后仍走旧响应
  if (rt?.api?.clearCache) {
    try { rt.api.clearCache() } catch { /* ignore */ }
  }
  runtime.delete(id)
}

function setStatus(id, ok, errMsg) {
  const arr = readIndex()
  const i = arr.findIndex((x) => x.id === id)
  if (i < 0) return
  arr[i].status = ok ? 'ok' : 'error'
  arr[i].lastError = ok ? '' : String(errMsg || '').slice(0, 300)
  writeIndex(arr)
}

// ---- 对外 API ----

export function list() {
  return [publicItem(BUILTIN_SOURCE), ...readIndex().map(publicItem)]
}

export function getCode(id) {
  const item = readIndex().find((x) => x.id === id)
  if (!item) return null
  try {
    return { code: fs.readFileSync(scriptPath(item.fileName), 'utf8'), name: item.name }
  } catch {
    return null
  }
}

// 校验脚本文本（不落库），供前端「上传前预检」使用
export async function validate(code) {
  const parsed = await parseScript(code)
  return {
    ok: true,
    name: parsed.name,
    description: parsed.description,
    version: parsed.version,
    author: parsed.author,
    platforms: parsed.platforms,
  }
}

// 新增源：upload（脚本文本）或 url（从远程下载）
export async function add({ code, fileName, origin = 'upload', url = '', visibility = 'public' }) {
  if (!code || typeof code !== 'string') throw new Error('脚本内容为空')
  const parsed = await parseScript(code)
  const id = newId()
  const safeName = (fileName || parsed.name || 'source')
    .replace(/\.js$/i, '')
    .replace(/[^\w.\-\u4e00-\u9fa5]/g, '_')
    .slice(0, 80)
  const storedName = id + '_' + safeName + '.js'
  fs.writeFileSync(scriptPath(storedName), code, 'utf8')
  const item = {
    id,
    name: parsed.name,
    description: parsed.description,
    version: parsed.version,
    author: parsed.author,
    platforms: parsed.platforms,
    size: Buffer.byteLength(code, 'utf8'),
    enabled: true,
    origin: origin === 'url' ? 'url' : 'upload',
    url: origin === 'url' ? String(url || '').slice(0, 1000) : '',
    visibility: visibility === 'private' ? 'private' : 'public',
    fileName: storedName,
    status: 'ok',
    lastError: '',
    createdAt: new Date().toISOString(),
    updatedAt: new Date().toISOString(),
  }
  const arr = readIndex()
  arr.unshift(item)
  writeIndex(arr)
  return publicItem(item)
}

// 从 URL 导入：下载脚本文本后走统一 add 流程
export async function importFromUrl({ url, visibility = 'public' }) {
  const target = String(url || '').trim()
  if (!/^https?:\/\//i.test(target)) throw new Error('请输入 http(s) 开头的 URL')
  const controller = new AbortController()
  const timer = setTimeout(() => controller.abort(), RESOLVE_TIMEOUT)
  try {
    const resp = await fetch(target, {
      signal: controller.signal,
      headers: { 'User-Agent': 'Mozilla/5.0 (compatible; xiaozhi-music-source/1.0)' },
    })
    if (!resp.ok) throw new Error('下载失败 HTTP ' + resp.status)
    const buf = Buffer.from(await resp.arrayBuffer())
    if (buf.length > MAX_SCRIPT_BYTES) throw new Error('远程脚本超过 2MB 上限')
    let code = buf.toString('utf8')
    // 去掉可能的 BOM
    if (code.charCodeAt(0) === 0xfeff) code = code.slice(1)
    const fileName = decodeURIComponent(path.basename(new URL(target).pathname)) || 'remote-source.js'
    return await add({ code, fileName, origin: 'url', url: target, visibility })
  } finally {
    clearTimeout(timer)
  }
}

// 批量操作：enable / disable / delete
export function batch({ ids, action }) {
  if (!Array.isArray(ids) || !ids.length) throw new Error('未选择源')
  const idSet = new Set(ids)
  if (idSet.has(BUILTIN_ID)) throw new Error('内置音源不可启用/禁用或删除')
  let arr = readIndex()
  if (action === 'delete') {
    for (const item of arr.filter((x) => idSet.has(x.id))) {
      try { fs.unlinkSync(scriptPath(item.fileName)) } catch {}
      invalidateRuntime(item.id)
      runtime.delete(item.id)
    }
    arr = arr.filter((x) => !idSet.has(x.id))
  } else if (action === 'enable' || action === 'disable') {
    arr = arr.map((x) => {
      if (!idSet.has(x.id)) return x
      if (action === 'enable' && !x.enabled) invalidateRuntime(x.id)
      return { ...x, enabled: action === 'enable', updatedAt: new Date().toISOString() }
    })
  } else {
    throw new Error('不支持的批量操作: ' + action)
  }
  writeIndex(arr)
  if (action !== 'enable') {
    // 禁用/删除都要把运行时实例移出，确保下次不再被调用
    for (const id of idSet) {
      const rt = runtime.get(id)
      if (rt?.api?.clearCache) rt.api.clearCache()
      runtime.delete(id)
    }
  }
  return { ids: ids.slice(), action, total: arr.length }
}

// 单个启用/禁用
export function toggle({ id, enabled }) {
  assertMutable(id)
  let arr = readIndex()
  const i = arr.findIndex((x) => x.id === id)
  if (i < 0) throw new Error('源不存在')
  if (enabled === false) {
    const rt = runtime.get(id)
    if (rt?.api?.clearCache) rt.api.clearCache()
    runtime.delete(id)
  }
  arr[i].enabled = !!enabled
  arr[i].updatedAt = new Date().toISOString()
  writeIndex(arr)
  return publicItem(arr[i])
}

// 编辑脚本内容（保留原 id/启用状态/来源）
export async function update({ id, code }) {
  assertMutable(id)
  let arr = readIndex()
  const i = arr.findIndex((x) => x.id === id)
  if (i < 0) throw new Error('源不存在')
  const parsed = await parseScript(code)
  invalidateRuntime(id)
  runtime.delete(id)
  fs.writeFileSync(scriptPath(arr[i].fileName), code, 'utf8')
  arr[i] = {
    ...arr[i],
    name: parsed.name,
    description: parsed.description,
    version: parsed.version,
    author: parsed.author,
    platforms: parsed.platforms,
    size: Buffer.byteLength(code, 'utf8'),
    status: 'ok',
    lastError: '',
    updatedAt: new Date().toISOString(),
  }
  writeIndex(arr)
  return publicItem(arr[i])
}

// 删除单个源
export function remove(id) {
  assertMutable(id)
  let arr = readIndex()
  const item = arr.find((x) => x.id === id)
  if (!item) throw new Error('源不存在')
  try { fs.unlinkSync(scriptPath(item.fileName)) } catch {}
  const rt = runtime.get(id)
  if (rt?.api?.clearCache) rt.api.clearCache()
  runtime.delete(id)
  arr = arr.filter((x) => x.id !== id)
  writeIndex(arr)
  return { ok: true, id }
}

// 把 inki/LX 的歌曲对象标准化为统一的 Song 结构，附带平台解析所需的原始字段。
// 单条格式：{ id, songmid, hash, source, name, singer, album, duration, platform, _raw }
function normalizeSong(s, platform) {
  if (!s || typeof s !== 'object') return null
  const songmid = String(s.songmid || s.songId || s.mid || s.id || '')
  const name = String(s.name || s.songname || '')
  if (!songmid && !name) return null
  // 选定音质的 hash（用于酷狗等平台解析）
  let hash = ''
  if (s.types && Array.isArray(s.types)) {
    const t = s.types.find((x) => x && x.type === '320k') || s.types[0]
    hash = String(t?.hash || '')
  }
  const singers = s.singer
    ? (Array.isArray(s.singer) ? s.singer.map((x) => x.name || x).join('/') : String(s.singer))
    : (s.artists ? s.artists.map((a) => a.name).join('/') : '')
  return {
    id: songmid,
    songmid,
    hash,
    source: platform,
    name,
    singer: singers,
    album: String(s.albumName || s.album || ''),
    duration: Number(s.interval || s.duration || 0) || 0,
    platform,
    _raw: s, // 保留原始对象，供 getMusicUrl 使用
  }
}

// 判断某个源是否声明支持指定平台（platforms 为空视为支持全部）
function supports(rt, platform) {
  const list = rt.platforms || []
  return list.length === 0 || list.includes(platform)
}

// 按平台搜索：遍历启用的源，找第一个支持该平台的源执行 api.search。
// 返回标准化歌曲数组（不含 _raw，避免把大对象塞进响应）——通过 withRaw 控制。
export async function searchPlatform(platform, keyword, { limit = 20, withRaw = false } = {}) {
  const items = readIndex().filter((x) => x.enabled)
  for (const item of items) {
    try {
      const rt = await withTimeout(getRuntime(item), INIT_TIMEOUT, '脚本初始化')
      if (!supports(rt, platform)) continue
      const r = await withTimeout(rt.api.search(platform, keyword, { limit }), RESOLVE_TIMEOUT, '平台搜索')
      const list = Array.isArray(r) ? r : (r?.list || [])
      const songs = list.map((s) => normalizeSong(s, platform)).filter(Boolean)
      if (songs.length) {
        if (item.status !== 'ok') setStatus(item.id, true)
        return songs.map((s) => (withRaw ? s : stripRaw(s)))
      }
    } catch (e) {
      setStatus(item.id, false, e?.message || e)
    }
  }
  return []
}

// 按平台解析直链：找到支持该平台的源，用搜索结果的原始 musicInfo 调 getMusicUrl。
export async function resolveWithPlatform(platform, song, quality = '320k') {
  const items = readIndex().filter((x) => x.enabled)
  // 优先复用调用方传入的 sourceId（保证搜索与解析用同一个源）
  if (song?.sourceId) {
    const item = items.find((x) => x.id === song.sourceId)
    if (item) items.unshift(items.splice(items.indexOf(item), 1)[0])
  }
  const info = song?._raw && typeof song._raw === 'object'
    ? song._raw
    : {
        id: String(song?.songmid || song?.id || ''),
        songmid: String(song?.songmid || song?.id || ''),
        hash: String(song?.hash || ''),
        name: song?.name || '',
        singer: song?.singer || '',
        source: platform,
      }
  for (const item of items) {
    try {
      const rt = await withTimeout(getRuntime(item), INIT_TIMEOUT, '脚本初始化')
      if (!supports(rt, platform)) continue
      const url = await withTimeout(rt.api.getMusicUrl(platform, info, quality), RESOLVE_TIMEOUT, '解析直链')
      if (url && /^https?:\/\//.test(url)) {
        if (item.status !== 'ok') setStatus(item.id, true)
        return { url, from: 'custom:' + (item.name || item.id), sourceId: item.id, quality }
      }
    } catch (e) {
      setStatus(item.id, false, e?.message || e)
    }
  }
  return null
}

function stripRaw(s) {
  if (!s) return s
  const { _raw, ...rest } = s
  return rest
}

// 聚合解析直链：按启用顺序尝试，成功即返回；全部失败返回 null。
export async function resolveUrl(id, quality = '320k') {
  const items = readIndex().filter((x) => x.enabled)
  for (const item of items) {
    // 网易曲目 id 走 wy 平台；若源不支持 wy 则跳过（当前搜索仅网易）
    if (item.platforms?.length && !item.platforms.includes('wy')) continue
    try {
      const rt = await withTimeout(getRuntime(item), INIT_TIMEOUT, '脚本初始化')
      const songInfo = { id: String(id), songmid: String(id), hash: String(id) }
      const url = await withTimeout(rt.api.getMusicUrl('wy', songInfo, quality), RESOLVE_TIMEOUT, '解析直链')
      if (url && /^https?:\/\//.test(url)) {
        if (item.status !== 'ok') setStatus(item.id, true)
        return { url, from: 'custom:' + (item.name || item.id), sourceId: item.id, quality }
      }
    } catch (e) {
      setStatus(item.id, false, e?.message || e)
    }
  }
  return null
}

// 供 /healthz 展示的摘要
export function summary() {
  const arr = readIndex()
  const all = [BUILTIN_SOURCE, ...arr]
  return {
    total: all.length,
    enabled: all.filter((x) => x.enabled).length,
    loaded: runtime.size,
    sources: all.map((x) => ({
      id: x.id, name: x.name, enabled: !!x.enabled,
      builtin: !!x.builtin || x.origin === 'builtin',
      status: x.status || 'ok', platforms: x.platforms || [],
    })),
  }
}
