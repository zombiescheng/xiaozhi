import { MusicApi } from 'inki-music-api'
import { readFileSync } from 'node:fs'

const sourcePath = process.argv[2] || './sample-source.js'
const keyword = process.argv[3] || '稻香'

const code = readFileSync(sourcePath, 'utf8')
const api = new MusicApi({ requestTimeout: 20000, initTimeout: 20000 })

console.log('[1/4] 加载源脚本:', sourcePath)
try {
  await api.loadSourceFromCode(code)
  console.log('    加载成功，支持平台:', api.getSupportedPlatforms().join(', '))
} catch (e) {
  console.log('    加载失败:', e.message)
  process.exit(1)
}

console.log('[2/4] 搜索:', keyword)
let song
for (const source of ['kw', 'kg', 'tx', 'wy', 'mg']) {
  try {
    const res = await api.search(source, keyword, { page: 1, limit: 3 })
    const list = Array.isArray(res) ? res : (res.list || [])
    if (list.length) {
      song = { source, ...list[0] }
      console.log(`    命中 ${source}: ${list[0].name} - ${list[0].singer || list[0].artist || ''}`)
      break
    }
  } catch (e) {
    console.log(`    ${source} 搜索失败: ${e.message.slice(0, 100)}`)
  }
}
if (!song) {
  console.log('    所有平台均未命中')
  process.exit(2)
}

console.log('[3/4] 解析播放地址 (source=' + song.source + ')')
try {
  const url = await api.getMusicUrl(song.source, song, '128k')
  console.log('    播放地址:', typeof url === 'string' ? url.slice(0, 160) : JSON.stringify(url).slice(0, 160))
} catch (e) {
  console.log('    解析失败:', e.message.slice(0, 200))
}

console.log('[4/4] 获取歌词')
try {
  const lyric = await api.getLyric(song.source, song)
  const text = typeof lyric === 'string' ? lyric : (lyric?.lyric || JSON.stringify(lyric))
  console.log('    歌词片段:', String(text).slice(0, 120).replace(/\n/g, ' | '))
} catch (e) {
  console.log('    歌词失败:', e.message.slice(0, 200))
}
