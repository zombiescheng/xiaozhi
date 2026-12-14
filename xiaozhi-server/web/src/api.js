// 同源相对路径：开发时由 Vite proxy 转发到 :8000，生产时由 Go 二进制直接托管。
async function get(path) {
  const r = await fetch(path, { cache: 'no-store' })
  if (!r.ok) throw new Error('HTTP ' + r.status)
  return r.json()
}

async function post(path, body) {
  const r = await fetch(path, {
    method: 'POST',
    headers: { 'Content-Type': 'application/json' },
    body: JSON.stringify(body),
  })
  if (!r.ok) throw new Error('HTTP ' + r.status)
  return r.json()
}

export const api = {
  overview: () => get('/api/admin/overview'),
  devices: () => get('/api/admin/devices'),
  capabilities: () => get('/api/admin/capabilities'),
  tools: () => get('/api/admin/tools'),
  config: () => get('/api/admin/config'),
  llm: () => get('/api/admin/llm'),
  llmTest: (data) => post('/api/admin/llm/test', data),
  llmSave: (data) => post('/api/admin/llm', data),
  llmLogs: (params) => get('/api/admin/llm/logs' + (params ? '?' + params : '')),
  llmLog: (id) => get('/api/admin/llm/log?id=' + encodeURIComponent(id)),
  llmLogsClear: () => post('/api/admin/llm/logs/clear', {}),
  weather: () => get('/api/admin/weather'),
  weatherTest: (data) => post('/api/admin/weather/test', data),
  weatherSave: (data) => post('/api/admin/weather', data),
  tts: () => get('/api/admin/tts'),
  ttsActivate: (data) => post('/api/admin/tts/activate', data),
  ttsPreview: (data) => post('/api/admin/tts/preview', data),
  history: (params) => get('/api/admin/history' + (params ? '?' + params : '')),
  historyStats: () => get('/api/admin/history/stats'),
  historyDevices: () => get('/api/admin/history/devices'),
  historyClear: () => post('/api/admin/history/clear', {}),
  performance: (scope) => get('/api/admin/performance?scope=' + (scope || 'last10')),
  musicStatus: () => get('/api/admin/music/status'),
  musicSearch: (keyword) => get('/api/admin/music/search?keyword=' + encodeURIComponent(keyword)),
  musicStreams: () => get('/api/admin/music/streams'),
  logs: (limit) => get('/api/admin/logs?limit=' + (limit || 200)),
  logsClear: () => post('/api/admin/logs/clear', {}),
}

export function fmtDur(s) {
  if (s < 60) return s + 's'
  if (s < 3600) return Math.floor(s / 60) + 'm ' + (s % 60) + 's'
  return Math.floor(s / 3600) + 'h ' + Math.floor((s % 3600) / 60) + 'm'
}
