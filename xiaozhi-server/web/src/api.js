// 同源相对路径：开发时由 Vite proxy 转发到 :8000，生产时由 Go 二进制直接托管。
function redirectToLogin() {
  if (location.pathname === '/login') return
  const next = location.pathname + location.search + location.hash
  location.assign('/login?next=' + encodeURIComponent(next))
}

async function request(path, options) {
  const r = await fetch(path, {
    cache: 'no-store',
    credentials: 'same-origin',
    ...options,
  })
  // 会话过期或被清除：跳到自定义登录页，而不是让浏览器弹 Basic 对话框。
  if (r.status === 401) {
    redirectToLogin()
    throw new Error('未登录或会话已过期')
  }
  if (!r.ok) throw new Error('HTTP ' + r.status)
  return r.json()
}

async function get(path) {
  return request(path)
}

async function post(path, body) {
  return request(path, {
    method: 'POST',
    headers: { 'Content-Type': 'application/json' },
    body: JSON.stringify(body),
  })
}

export const api = {
  // 账号
  profile: () => get('/api/admin/account/profile'),
  changePassword: (old_password, new_password) => post('/api/admin/account/password', { old_password, new_password }),
  overview: () => get('/api/admin/overview'),
  devices: () => get('/api/admin/devices'),
  llm: () => get('/api/admin/llm'),
  llmTest: (data) => post('/api/admin/llm/test', data),
  llmSave: (data) => post('/api/admin/llm', data),
  llmLogs: (params) => get('/api/admin/llm/logs' + (params ? '?' + params : '')),
  llmLog: (id) => get('/api/admin/llm/log?id=' + encodeURIComponent(id)),
  llmLogsClear: () => post('/api/admin/llm/logs/clear', {}),
  weather: () => get('/api/admin/weather'),
  weatherTest: (data) => post('/api/admin/weather/test', data),
  weatherCities: (q, provider) => get('/api/admin/weather/cities?q=' + encodeURIComponent(q) + (provider ? '&provider=' + encodeURIComponent(provider) : '')),
  weatherSave: (data) => post('/api/admin/weather', data),
  news: () => get('/api/admin/news'),
  newsTest: (data) => post('/api/admin/news/test', data),
  newsSave: (data) => post('/api/admin/news', data),
  newsSync: () => post('/api/admin/news/sync', {}),
  newsDiscover: (q) => get('/api/admin/news/discover?q=' + encodeURIComponent(q || '')),
  story: () => get('/api/admin/story'),
  storySave: (data) => post('/api/admin/story', data),
  storyTest: (data) => post('/api/admin/story/test', data),
  storyPreview: (data) => post('/api/admin/story/preview', data),
  storySync: () => post('/api/admin/story/sync', {}),
  storyDiscover: (q) => get('/api/admin/story/discover?q=' + encodeURIComponent(q)),
  tts: () => get('/api/admin/tts'),
  ttsActivate: (data) => post('/api/admin/tts/activate', data),
  ttsPreview: (data) => post('/api/admin/tts/preview', data),
  history: (params) => get('/api/admin/history' + (params ? '?' + params : '')),
  historyStats: () => get('/api/admin/history/stats'),
  historyDevices: () => get('/api/admin/history/devices'),
  historyClear: () => post('/api/admin/history/clear', {}),
  performance: (scope) => get('/api/admin/performance?scope=' + (scope || 'last10')),
  musicStatus: () => get('/api/admin/music/status'),
  musicSearch: (keyword, platform) => get('/api/admin/music/search?keyword=' + encodeURIComponent(keyword) + (platform ? '&platform=' + encodeURIComponent(platform) : '')),
  musicStreams: () => get('/api/admin/music/streams'),
  // 音乐调用日志（独立存储）
  musicCalls: (params) => get('/api/admin/music/calls' + (params ? '?' + params : '')),
  musicCallsStats: () => get('/api/admin/music/calls/stats'),
  musicCallsDevices: () => get('/api/admin/music/calls/devices'),
  musicCallsClear: () => post('/api/admin/music/calls/clear', {}),
  musicPreview: (data) => post('/api/admin/music/preview', data),
  // 音乐偏好（默认平台/音质）
  musicSettings: () => get('/api/admin/music/settings'),
  musicSettingsUpdate: (data) => post('/api/admin/music/settings', data),
  // 自定义源管理
  musicSources: () => get('/api/admin/music/sources'),
  musicSourceValidate: (code) => post('/api/admin/music/sources/validate', { code }),
  musicSourceUpload: (data) => post('/api/admin/music/sources/upload', data),
  musicSourceImportUrl: (data) => post('/api/admin/music/sources/import-url', data),
  musicSourceBatch: (data) => post('/api/admin/music/sources/batch', data),
  musicSourceCode: (id) => get('/api/admin/music/sources/code?id=' + encodeURIComponent(id)),
  musicSourceUpdate: (data) => post('/api/admin/music/sources/update', data),
  musicSourceDelete: (data) => post('/api/admin/music/sources/delete', data),
  // 设备自报验证码绑定
  activation: () => get('/api/admin/activation'),
  activationBind: (code) => post('/api/admin/activation/bind', { code }),
  activationUnbind: (deviceId) => post('/api/admin/activation/unbind', { device_id: deviceId }),
  activationDelete: (deviceId) => post('/api/admin/activation/delete', { device_id: deviceId }),
  // 智能体管理
  agents: (params) => get('/api/admin/agents' + (params ? '?' + params : '')),
  agentDetail: (id) => get('/api/admin/agents/detail?id=' + encodeURIComponent(id)),
  agentCreate: (data) => post('/api/admin/agents/create', data),
  agentUpdate: (data) => post('/api/admin/agents/update', data),
  agentDelete: (id) => post('/api/admin/agents/delete', { id }),
  agentSetDefault: (id) => post('/api/admin/agents/default', { id }),
  agentBind: (agentId, deviceIds) => post('/api/admin/agents/bind', { agent_id: agentId, device_ids: deviceIds }),
  agentUnbind: (deviceIds) => post('/api/admin/agents/unbind', { device_ids: deviceIds }),
  agentDeviceMap: () => get('/api/admin/agents/device-map'),
  agentOptions: () => get('/api/admin/agent-options'),
  logs: (limit) => get('/api/admin/logs?limit=' + (limit || 200)),
  logsClear: () => post('/api/admin/logs/clear', {}),
}

export function fmtDur(s) {
  if (s < 60) return s + 's'
  if (s < 3600) return Math.floor(s / 60) + 'm ' + (s % 60) + 's'
  return Math.floor(s / 3600) + 'h ' + Math.floor((s % 3600) / 60) + 'm'
}
