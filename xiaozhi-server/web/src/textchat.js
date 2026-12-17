import { reactive } from 'vue'

// 文字调试台的全局会话：连接与消息放在模块级单例里，不随组件挂载/卸载而销毁。
// 这样在管理台里切到别的页面再回来、或刷新页面，连接和对话记录都能恢复。

const MSG_KEY = 'xiaozhi.textchat.messages'
const CFG_KEY = 'xiaozhi.textchat.config'
const MAX_MSGS = 300

function defaultWS() {
  const proto = location.protocol === 'https:' ? 'wss' : 'ws'
  return proto + '://' + location.host + '/xiaozhi/v1/'
}

function loadConfig() {
  try {
    const c = JSON.parse(localStorage.getItem(CFG_KEY) || '{}')
    return {
      wsBase: c.wsBase || defaultWS(),
      wantsConnected: !!c.wantsConnected,
    }
  } catch {
    return { wsBase: defaultWS(), wantsConnected: false }
  }
}

function loadMessages() {
  try {
    const arr = JSON.parse(localStorage.getItem(MSG_KEY) || '[]')
    return Array.isArray(arr) ? arr.slice(-MAX_MSGS) : []
  } catch {
    return []
  }
}

const cfg = loadConfig()

export const state = reactive({
  wsBase: cfg.wsBase,
  wantsConnected: cfg.wantsConnected, // 用户是否希望保持连接（跨刷新保留）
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

function saveConfig() {
  try {
    localStorage.setItem(CFG_KEY, JSON.stringify({
      wsBase: state.wsBase,
      wantsConnected: state.wantsConnected,
    }))
  } catch { /* 隐私模式等场景下忽略 */ }
}

function saveMessages() {
  try {
    localStorage.setItem(MSG_KEY, JSON.stringify(state.messages.slice(-MAX_MSGS)))
  } catch { /* 忽略 */ }
}

function setWants(v) {
  state.wantsConnected = v
  saveConfig()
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
  if (reconnectTimer || !state.wantsConnected) return
  reconnectTimer = setTimeout(() => {
    reconnectTimer = null
    if (!ws && state.wantsConnected) {
      push('system', `正在重连（间隔 ${Math.round(reconnectDelay / 1000)}s）…`)
      connect()
    }
  }, reconnectDelay)
  reconnectDelay = Math.min(reconnectDelay * 2, 15000)
}

export function connect() {
  if (ws || state.connecting) return
  state.lastError = ''
  let url
  try {
    url = state.wsBase.trim()
    if (!/^wss?:\/\//.test(url)) throw new Error('地址需以 ws:// 或 wss:// 开头')
  } catch (e) {
    state.lastError = String(e.message || e)
    return
  }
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
  setWants(true) // 记住“想连接”，刷新页面后据此自动恢复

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
  sock.onerror = () => { state.lastError = 'WebSocket 出错，请检查地址与服务是否在线' }
  sock.onclose = () => {
    const interrupted = !manualClose && state.wantsConnected
    state.connected = false
    state.connecting = false
    state.busy = false
    ws = null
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
  setWants(false) // 主动断开：不自动重连，刷新后也不恢复
  if (reconnectTimer) { clearTimeout(reconnectTimer); reconnectTimer = null }
  manualClose = true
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
    // 消息已被裁剪掉，重新起一条
    currentAssistantId = push('assistant', text)
    return
  }
  // 各句自带标点，直接拼接；换行保留句子边界，气泡内 white-space: pre-wrap 会渲染
  m.text += (m.text ? '\n' : '') + text
  saveMessages()
  if (scrollHook) scrollHook()
}

export function send(text) {
  const t = (text || '').trim()
  if (!t || !ws || ws.readyState !== WebSocket.OPEN || state.busy) return false
  currentAssistantId = null // 新一轮：重置合并目标
  ws.send(JSON.stringify({ type: 'text', text: t }))
  state.stats.up++
  return true
}

// 打断本轮对话：发 abort 帧让服务端取消 LLM/TTS。
// 服务端仅在进入 TTS 后才会在收尾发 tts:stop，卡在思考阶段时不会发，
// 所以这里本地立即清 busy，避免界面一直卡在“思考/回复中”。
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
    state.stats.down++ // 二进制帧是下行 Opus 音频，仅计数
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
        currentAssistantId = null // 新一轮回复，准备累积到一个新气泡
      } else if (f.state === 'stop') {
        state.busy = false
        currentAssistantId = null
      } else if (f.state === 'sentence_start') {
        appendAssistant(f.text || '') // 同一轮多句合并到同一条消息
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

// 页面加载/重新进入时：若此前处于“想连接”状态则自动恢复连接。
export function bootstrap() {
  if (state.wantsConnected && !ws && !state.connecting) {
    push('system', '正在恢复连接…')
    connect()
  }
}

// 模块被 import 时即尝试恢复（App 启动会加载本模块），无需等组件挂载。
bootstrap()
