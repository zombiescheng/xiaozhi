import { MusicApi } from 'inki-music-api'
import { readFileSync } from 'node:fs'

const api = new MusicApi({ requestTimeout: 10000, initTimeout: 10000 })
await api.loadSourceFromCode(readFileSync('./mock-source.js', 'utf8'))
console.log('[1] 源加载成功:', api.getSupportedPlatforms().join(', '))

const fakeSong = {
  source: 'kw',
  songmid: 'TEST123',
  name: '稻香',
  singer: '周杰伦',
  types: [{ type: '128k', size: '3.4MB' }],
}

const url = await api.getMusicUrl('kw', fakeSong, '128k')
console.log('[2] getMusicUrl 返回:', url)
console.log('[3] 链路判定:', typeof url === 'string' && url.includes('128k.mp3') ? 'PASS - 播放地址链路可用' : 'CHECK - 返回结构异常')
