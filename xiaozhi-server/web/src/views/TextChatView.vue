<script setup>
import { ref, computed, onMounted, onUnmounted, nextTick } from 'vue'
import { state, setScrollHook, send, abort, clearLog, bootstrap } from '../textchat'

// 网页对话内容：作为全局客服弹窗的内嵌面板。
// 连接与消息由 textchat.js 的全局单例维护，默认自动连接，无需绑定设备。

const logEnd = ref(null)
const input = ref('')

function roleLabel(role) {
  return { system: '系统', user: '我', assistant: '小智', tool: '工具' }[role] || role
}

// 连接、握手、重连等协议日志收拢成一行状态，不再作为消息气泡刷屏。
const statusText = computed(() => {
  if (state.authExpired) return state.statusNote || '登录已失效，请重新登录'
  if (state.connected) {
    const sid = (state.sessionId || '').slice(0, 8)
    return sid ? `在线 · 会话 ${sid}` : '在线'
  }
  if (state.connecting) return '连接中…'
  if (state.reconnecting) return '连接中断，正在重连…'
  return state.statusNote || '离线'
})
const statusTitle = computed(() => {
  if (state.authExpired) return state.statusNote || '登录已失效，请重新登录'
  if (state.connected && state.sessionId) return '会话 ID：' + state.sessionId
  return state.lastError || ''
})

function doSend() {
  // 回复中直接发送 = 先打断再发下一句，贴近真机“唤醒词打断后说话”。
  if (state.busy) abort()
  if (send(input.value)) input.value = ''
}

function onKey(e) {
  if (e.key === 'Enter' && !e.shiftKey) {
    e.preventDefault()
    doSend()
  }
}

function onLogScroll(e) {
  const el = e.target
  const nearBottom = el.scrollHeight - el.scrollTop - el.clientHeight < 40
  state.autoScroll = nearBottom
}

function scrollToEnd() {
  nextTick(() => logEnd.value?.scrollIntoView({ behavior: 'smooth' }))
}

defineExpose({ focusInput: () => nextTick(() => input.value) })

onMounted(() => {
  setScrollHook(() => { if (state.autoScroll) scrollToEnd() })
  bootstrap()
  scrollToEnd()
})

onUnmounted(() => {
  // 只注销滚动钩子；连接交给全局单例，关闭弹窗不关闭连接
  setScrollHook(null)
})
</script>

<template>
  <div class="chat-body">
    <div class="chathead">
      <div class="chat-title">
        <span class="avatar">智</span>
        <div>
          <b>小智助手</b>
          <span class="subtitle" :class="{ warn: state.authExpired }" :title="statusTitle">
            <i class="dot" :class="state.connected ? 'on' : ((state.connecting || state.reconnecting) ? 'wait' : '')"></i>
            {{ statusText }}
          </span>
        </div>
      </div>
      <button class="clear-btn" type="button" title="清空对话" @click="clearLog">清空</button>
    </div>

    <div class="log" @scroll="onLogScroll">
      <div v-if="!state.messages.length" class="empty">
        <div class="big">👋</div>
        你好，我是小智<br />
        <span class="sub">直接输入文字和我对话，就像对设备说话一样</span>
      </div>
      <div v-for="m in state.messages" :key="m.id" class="msg" :class="'r-' + m.role">
        <span class="who">{{ roleLabel(m.role) }}</span>
        <div class="bubble" :class="m.tone">{{ m.text || '（空）' }}</div>
      </div>
      <div v-if="state.busy" class="msg r-system"><span class="who">状态</span><div class="bubble thinking">小智思考/回复中…</div></div>
      <div ref="logEnd"></div>
    </div>

    <div class="composer">
      <input
        v-model="input" type="text" :disabled="!state.connected"
        :placeholder="state.connected ? (state.busy ? '回复中…可输入下一句' : '输入文字，回车发送…') : '连接中，请稍候…'"
        @keydown="onKey" />
      <button v-if="state.busy" class="send abort" type="button" @click="abort">■</button>
      <button v-else class="send" type="button" :disabled="!state.connected || !input.trim()" @click="doSend">➤</button>
    </div>
  </div>
</template>

<style scoped>
.chat-body { display: flex; flex-direction: column; height: 100%; min-height: 0; }
.chathead { display: flex; align-items: center; justify-content: space-between; padding: 14px 16px; border-bottom: 1px solid var(--line); }
.chat-title { display: flex; align-items: center; gap: 10px; }
.avatar { width: 38px; height: 38px; border-radius: 50%; background: var(--brand); color: #fff; display: flex; align-items: center; justify-content: center; font-size: 16px; font-weight: 700; }
.chat-title b { display: block; font-size: 14px; line-height: 1.3; }
.subtitle { display: flex; align-items: center; gap: 5px; font-size: 11.5px; color: var(--muted); margin-top: 2px; }
.dot { width: 7px; height: 7px; border-radius: 50%; background: #cbd5e1; display: inline-block; flex-shrink: 0; }
.dot.on { background: #16a34a; }
.dot.wait { background: #f59e0b; }
.subtitle.warn { color: var(--err, #dc2626); }
.clear-btn { background: transparent; border: 1px solid var(--line); color: var(--muted); border-radius: 7px; padding: 5px 10px; font-size: 12px; cursor: pointer; }
.clear-btn:hover { color: var(--ink); border-color: #94a3b8; }
.log { flex: 1; min-height: 0; overflow-y: auto; padding: 14px 16px; display: flex; flex-direction: column; gap: 12px; background: #fbfcfe; }
.empty { margin: auto; text-align: center; color: var(--muted); font-size: 13px; line-height: 1.7; }
.empty .big { font-size: 34px; margin-bottom: 6px; }
.empty .sub { font-size: 12px; opacity: .8; }
.msg { display: flex; flex-direction: column; gap: 4px; max-width: 85%; }
.msg.r-user { align-self: flex-end; align-items: flex-end; }
.msg.r-assistant, .msg.r-system, .msg.r-tool { align-self: flex-start; align-items: flex-start; }
.who { font-size: 11px; color: var(--muted); padding: 0 3px; }
.bubble { padding: 9px 13px; border-radius: 11px; font-size: 13.5px; line-height: 1.6; white-space: pre-wrap; word-break: break-word; }
.r-user .bubble { background: var(--brand); color: #fff; border-bottom-right-radius: 3px; }
.r-assistant .bubble { background: #fff; border: 1px solid var(--line); border-bottom-left-radius: 3px; }
.r-system .bubble { background: #f1f5f9; color: var(--muted); font-size: 12px; }
.r-tool .bubble { background: #fdf3e3; color: #92400e; font-size: 12.5px; font-family: "SF Mono", Consolas, monospace; }
.bubble.thinking { color: var(--muted); font-style: italic; }
.composer { display: flex; gap: 8px; padding: 12px; border-top: 1px solid var(--line); background: #fff; }
.composer input { flex: 1; min-width: 0; background: #fff; border: 1px solid var(--line); border-radius: 9px; padding: 9px 12px; font-size: 13px; color: var(--ink); outline: none; }
.composer input:focus { border-color: var(--brand); }
.composer input:disabled { background: #f8fafc; color: var(--muted); }
.send { width: 40px; border: none; border-radius: 9px; background: var(--brand); color: #fff; font-size: 16px; cursor: pointer; }
.send:disabled { opacity: .5; cursor: not-allowed; }
.send.abort { background: var(--err, #dc2626); font-size: 13px; }
</style>
