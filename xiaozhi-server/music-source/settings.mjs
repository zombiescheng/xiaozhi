// 音乐偏好设置：默认搜索平台、默认音质。
// 存 data/settings.json（运行时数据，已被 .gitignore 忽略），搜索与解析在 Node 端读取，
// 因此后台改一次即可对「音源测试」和「设备真实点歌」同时生效，无需重启。
import fs from 'node:fs'
import path from 'node:path'
import { fileURLToPath } from 'node:url'

const HERE = path.dirname(fileURLToPath(import.meta.url))
const DATA_DIR = path.join(HERE, 'data')
const FILE = path.join(DATA_DIR, 'settings.json')

if (!fs.existsSync(DATA_DIR)) fs.mkdirSync(DATA_DIR, { recursive: true })

// 已知 LX 平台 key → 中文标签（与 sources.mjs 保持一致，前端也会拿到）
export const PLATFORM_LABELS = {
  wy: '网易', kg: '酷狗', kw: '酷我', tx: 'QQ', qs: 'QQ',
  mg: '咪咕', sd: 'QQ', bilibili: 'B站', joox: 'JOOX',
}

// 可选音质（从低到高）
export const QUALITIES = ['128k', '320k', 'flac', 'flac24bit', 'hires', 'atmos', 'master']

const DEFAULTS = {
  default_platform: 'wy',
  default_quality: '320k',
}

function read() {
  try {
    const obj = JSON.parse(fs.readFileSync(FILE, 'utf8'))
    return { ...DEFAULTS, ...(obj && typeof obj === 'object' ? obj : {}) }
  } catch {
    return { ...DEFAULTS }
  }
}

function write(obj) {
  const tmp = FILE + '.tmp'
  fs.writeFileSync(tmp, JSON.stringify(obj, null, 2), 'utf8')
  fs.renameSync(tmp, FILE)
}

export function get() {
  const s = read()
  return {
    default_platform: s.default_platform,
    default_quality: s.default_quality,
    platforms: Object.entries(PLATFORM_LABELS).map(([key, label]) => ({ key, label })),
    qualities: QUALITIES.slice(),
  }
}

// 只接受白名单内的值，避免写入任意内容
export function update({ default_platform, default_quality } = {}) {
  const s = read()
  if (default_platform !== undefined) {
    const p = String(default_platform).trim().toLowerCase()
    if (p in PLATFORM_LABELS) s.default_platform = p
    else throw new Error('不支持的平台: ' + default_platform)
  }
  if (default_quality !== undefined) {
    const q = String(default_quality).trim().toLowerCase()
    if (QUALITIES.includes(q)) s.default_quality = q
    else throw new Error('不支持的音质: ' + default_quality)
  }
  s.updated_at = new Date().toISOString()
  write(s)
  return get()
}

// 供内部读取（不含 platforms/qualities 元信息）
export function current() {
  return read()
}
