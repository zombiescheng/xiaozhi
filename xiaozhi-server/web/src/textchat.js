import { reactive } from 'vue'

// 网页对话的全局会话：连接与消息放在模块级单例里，不随组件挂载/卸载而销毁。
// 客服弹窗打开/关闭、切换页面都不影响连接；默认自动连接，用户无需配置或绑定设备。

const MSG_KEY = 'xiaozhi.textchat.messages'
const MAX_MSGS = 300

// 管理台网页对话通道：走登录鉴权，免设备绑定，按当前账号归属会话。
function defaultWS() {
  const proto = location.protocol === 'https:' ? 'wss' : 'ws'
  return proto + '://' + location.host + '/api/admin/webchat/ws'
}

function loadMessages() {
  try {
    const arr = JSON.parse(localStorage.getItem(MSG_KEY) || '[]')
    return Array.isArray(arr) ? arr.slice(-MAX_MSGS) : []
  } catch {
    return []
  }
}

export const state = reactive({
  wsBase: defaultWS(),
  connected: false,
  connecting: false,
  busy: false,
  messages: loadMessages(),
  stats: { up: 0, down: 0, text: 0, stt: 0, tool: 0 },
  lastError: '',
  autoScroll: true,
})

let ws = null
let seq = state.messages.reduce((m, x) => Math.max(m, x.id || 0), 0)
let reconnectTimer = null
let reconnectDelay = 1000
let manualClose = false
let scrollHook = null
let currentAssistantId = null // 当前轮正在累积的 assistant 消息 id（多句合并到一条）

function saveMessages() {
  try {
    localStorage.setItem(MSG_KEY, JSON.stringify(state.messages.slice(-MAX_MSGS)))
  } catch { /* 忽略 */ }
}

export function setScrollHook(fn) {
  scrollHook = fn
}

export function push(role, text, tone) {
  const id = ++seq
  state.messages.push({ id, role, text, tone: tone || '' })
  if (state.messages.length > MAX_MSGS) state.messages.splice(0, state.messages.length - MAX_MSGS)
  saveMessages()
  if (scrollHook) scrollHook()
  return id
}

function scheduleReconnect() {
  if (reconnectTimer || manualClose) return
  reconnectTimer = setTimeout(() => {
    reconnectTimer = null
    if (!ws) {
      push('system', `正在重连（间隔 ${Math.round(reconnectDelay / 1000)}s）…`)
      connect()
    }
  }, reconnectDelay)
  reconnectDelay = Math.min(reconnectDelay * 2, 15000)
}

export function connect() {
  if (ws || state.connecting) return
  state.lastError = ''
  const url = state.wsBase.trim()
  let sock
  try {
    sock = new WebSocket(url)
  } catch (e) {
    state.lastError = '连接失败: ' + String(e.message || e)
    scheduleReconnect()
    return
  }
  ws = sock
  state.connecting = true
  manualClose = false

  sock.onopen = () => {
    state.connected = true
    state.connecting = false
    reconnectDelay = 1000
    push('system', '已连接，发送 hello 握手…')
    sock.send(JSON.stringify({
      type: 'hello', version: 1,
      features: { mcp: true, aec: true },
      transport: 'websocket',
      audio_params: { format: 'opus', sample_rate: 16000, channels: 1, frame_duration: 60 },
    }))
  }
  sock.onmessage = (ev) => onFrame(ev.data)
  sock.onerror = () => { state.lastError = 'WebSocket 出错，请检查服务是否在线' }
  sock.onclose = (ev) => {
    const interrupted = !manualClose
    state.connected = false
    state.connecting = false
    state.busy = false
    ws = null
    // 未登录（401/403）时不做无意义重连，等用户重新登录后再由 bootstrap 触发。
    if (ev && (ev.code === 1008 || ev.code === 1006) && state.lastError) {
      push('system', '会话已失效，请重新登录后再使用')
      return
    }
    if (interrupted) {
      push('system', '连接中断，将自动重连…')
      scheduleReconnect()
    } else {
      push('system', '连接已断开')
    }
    manualClose = false
  }
}

export function disconnect() {
  manualClose = true
  if (reconnectTimer) { clearTimeout(reconnectTimer); reconnectTimer = null }
  if (ws) {
    try { ws.close() } catch { /* 忽略 */ }
  } else {
    state.connected = false
    state.connecting = false
  }
}

// 把文字追加到同一条 assistant 消息（同一轮回复的多句话合并显示）。
function appendAssistant(text) {
  if (currentAssistantId == null) {
    currentAssistantId = push('assistant', text)
    return
  }
  const m = state.messages.find((x) => x.id === currentAssistantId)
  if (!m) {
    currentAssistantId = push('assistant', text)
    return
  }
  m.text += (m.text ? '\n' : '') + text
  saveMessages()
  if (scrollHook) scrollHook()
}

export function send(text) {
  const t = (text || '').trim()
  if (!t || !ws || ws.readyState !== WebSocket.OPEN || state.busy) return false
  currentAssistantId = null
  ws.send(JSON.stringify({ type: 'text', text: t }))
  state.stats.up++
  return true
}

export function abort() {
  if (!ws || ws.readyState !== WebSocket.OPEN) return
  ws.send(JSON.stringify({ type: 'abort', reason: 'user_abort' }))
  state.stats.up++
  state.busy = false
  currentAssistantId = null
  push('system', '已打断本轮回复')
}

export function clearLog() {
  state.messages = []
  seq = 0
  saveMessages()
}

function onFrame(data) {
  if (typeof data !== 'string') {
    state.stats.down++
    return
  }
  let f
  try { f = JSON.parse(data) } catch { return }
  state.stats.text++
  switch (f.type) {
    case 'hello':
      push('system', '握手成功 · session=' + (f.session_id || '').slice(0, 8))
      break
    case 'stt':
      state.stats.stt++
      push('user', f.text || '')
      break
    case 'tts':
      if (f.state === 'start') {
        state.busy = true
        currentAssistantId = null
      } else if (f.state === 'stop') {
        state.busy = false
        currentAssistantId = null
      } else if (f.state === 'sentence_start') {
        appendAssistant(f.text || '')
      }
      break
    case 'mcp':
      handleMCP(f.payload)
      break
    case 'pong':
      break
    default:
      push('system', '收到未处理帧: ' + f.type)
  }
}

function handleMCP(payload) {
  if (!payload) return
  let msg
  try { msg = typeof payload === 'string' ? JSON.parse(payload) : payload } catch { return }
  const result = msg.result || {}
  if (msg.method === 'initialize' || (result.protocolVersion && !msg.id)) {
    push('system', '服务端探测 MCP: initialize')
  } else if (result.tools) {
    push('tool', '设备工具列表: ' + (result.tools.map((t) => t.name).join('、') || '（空）'))
    state.stats.tool = result.tools.length
  } else if (msg.params && msg.params.name) {
    push('tool', '工具调用请求: ' + msg.params.name)
  }
}

// 页面加载/弹窗打开时调用：默认总是连接，未连接则发起连接。
export function bootstrap() {
  if (!ws && !state.connecting) connect()
}

// 模块被 import 时即尝试连接（App 启动会加载本模块）。
bootstrap()
