<script setup>
import { ref, computed, onMounted, onUnmounted, nextTick } from 'vue'
import { state, setScrollHook, connect, disconnect, send, abort, clearLog, bootstrap } from '../textchat'

// 文字调试台：模拟一台设备连到真实 WS 端点，用文字代替说话。
// 连接与消息由 textchat.js 的全局单例维护，切页面/刷新都不会丢失。

const logEnd = ref(null)

function roleLabel(role) {
  return { system: '系统', user: '我', assistant: '小智', tool: '工具' }[role] || role
}

const input = ref('')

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

onMounted(() => {
  setScrollHook(() => { if (state.autoScroll) scrollToEnd() })
  bootstrap()
  scrollToEnd()
})

onUnmounted(() => {
  // 只注销滚动钩子；连接交给全局单例，离开页面不关闭
  setScrollHook(null)
})

const wsHint = computed(() =>
  state.connected ? '设备在线' : (state.connecting ? '连接中…' : (state.wantsConnected ? '重连中…' : '未连接'))
)
</script>

<template>
  <div class="chat-wrap">
    <!-- 连接配置条 -->
    <div class="card panel">
      <h2>文字调试台 <span class="tag">模拟设备 · 文字对话</span></h2>
      <div class="connbar">
        <label class="fld">
          <span>WS 地址</span>
          <input v-model="state.wsBase" type="text" spellcheck="false" :disabled="state.connected || state.connecting" placeholder="ws://127.0.0.1:8000/xiaozhi/v1/" />
        </label>
        <button v-if="!state.connected && !state.wantsConnected" class="btn" type="button" :disabled="state.connecting" @click="connect">
          {{ state.connecting ? '连接中…' : '连接设备' }}
        </button>
        <button v-else class="btn btn-ghost" type="button" @click="disconnect">断开</button>
        <span class="connstate" :class="state.connected ? 'on' : ''">
          <i class="dot" :class="state.connected ? 'on' : ''"></i>{{ wsHint }}
        </span>
      </div>
      <div v-if="state.lastError" class="errline">{{ state.lastError }}</div>
      <div class="note">
        这个页面模拟一台设备：连接后自动握手，你输入的文字会替代麦克风语音，走
        <b>STT → LLM → 工具 → TTS</b> 的完整后台链路。发一句「今天天气怎么样」可验证工具调用与播报。
        下行音频帧（Opus）只统计不播放。对话记录与连接状态会保留，切换页面或刷新后自动恢复。
      </div>
      <div class="statrow">
        <div class="mini"><span>上行帧</span><b>{{ state.stats.up }}</b></div>
        <div class="mini"><span>下行音频</span><b>{{ state.stats.down }}</b></div>
        <div class="mini"><span>文本帧</span><b>{{ state.stats.text }}</b></div>
        <div class="mini"><span>STT</span><b>{{ state.stats.stt }}</b></div>
        <div class="mini"><span>设备工具</span><b>{{ state.stats.tool }}</b></div>
      </div>
    </div>

    <!-- 对话区 -->
    <div class="card panel chatpanel">
      <div class="chathead">
        <h2 style="margin:0">对话流</h2>
        <div class="chathead-r">
          <label class="chk"><input type="checkbox" v-model="state.autoScroll" /> 自动滚动</label>
          <button class="btn btn-ghost btn-sm" type="button" @click="clearLog">清空</button>
        </div>
      </div>
      <div class="log" @scroll="onLogScroll">
        <div v-if="!state.messages.length" class="empty">
          <div class="big">⌨</div>
          连接设备后，在下方输入文字对话<br />
          <span class="sub">例如：你好，介绍一下你自己 / 今天天气怎么样 / 播放周杰伦的歌</span>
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
          :placeholder="state.connected ? (state.busy ? '回复中…可输入下一句，或点「打断」' : '输入文字，回车发送…') : '请先连接设备'"
          @keydown="onKey" />
        <button v-if="state.busy" class="btn btn-abort" type="button" @click="abort">■ 打断</button>
        <button v-else class="btn" type="button" :disabled="!state.connected || !input.trim()" @click="doSend">发送</button>
      </div>
    </div>
  </div>
</template>

<style scoped>
/* 本页占满 content 可用高度，对话区随窗口伸缩（只影响含 .chat-wrap 的页面） */
:global(.content:has(> .chat-wrap)) { overflow: hidden; }
.chat-wrap { display: flex; flex-direction: column; gap: 16px; height: 100%; min-height: 0; }
.connbar { display: flex; align-items: flex-end; gap: 12px; flex-wrap: wrap; }
.fld { display: flex; flex-direction: column; gap: 5px; flex: 1; min-width: 260px; }
.fld span { font-size: 12px; color: var(--muted); }
.fld input, .composer input {
  background: #fff; border: 1px solid var(--line); border-radius: 8px;
  padding: 9px 12px; font-size: 13px; color: var(--ink); outline: none;
}
.fld input:focus, .composer input:focus { border-color: var(--brand); }
.fld input:disabled { background: #f8fafc; color: var(--muted); }
.btn-ghost { background: #fff; color: var(--muted); border: 1px solid var(--line); }
.btn-ghost:hover { color: var(--ink); border-color: #94a3b8; }
.btn-sm { padding: 6px 11px; font-size: 12px; }
.btn:disabled { opacity: .5; cursor: not-allowed; }
.btn-abort { background: var(--err, #dc2626); color: #fff; border: 1px solid var(--err, #dc2626); }
.btn-abort:hover { opacity: .88; }
.connstate { display: flex; align-items: center; gap: 6px; font-size: 12.5px; color: var(--muted); padding-bottom: 9px; }
.connstate.on { color: var(--up); }
.errline { margin-top: 10px; color: var(--err); font-size: 12px; }
.statrow { display: flex; gap: 10px; margin-top: 14px; flex-wrap: wrap; }
.mini { flex: 1; min-width: 90px; background: #f8fafc; border: 1px solid var(--line); border-radius: 9px; padding: 9px 12px; display: flex; flex-direction: column; gap: 3px; }
.mini span { font-size: 11px; color: var(--muted); }
.mini b { font-size: 18px; font-family: "SF Mono", Consolas, monospace; }
.chatpanel { padding-bottom: 16px; flex: 1; min-height: 0; display: flex; flex-direction: column; }
.chathead { display: flex; align-items: center; justify-content: space-between; margin-bottom: 14px; }
.chathead-r { display: flex; align-items: center; gap: 14px; }
.chk { font-size: 12px; color: var(--muted); display: flex; align-items: center; gap: 5px; }
.log {
  flex: 1; min-height: 240px; overflow-y: auto; border: 1px solid var(--line); border-radius: 10px;
  background: #fbfcfe; padding: 16px; display: flex; flex-direction: column; gap: 12px;
}
.msg { display: flex; flex-direction: column; gap: 4px; max-width: 82%; }
.msg.r-user { align-self: flex-end; align-items: flex-end; }
.msg.r-assistant, .msg.r-system, .msg.r-tool { align-self: flex-start; align-items: flex-start; }
.who { font-size: 11px; color: var(--muted); padding: 0 3px; }
.bubble { padding: 9px 13px; border-radius: 10px; font-size: 13.5px; line-height: 1.6; white-space: pre-wrap; word-break: break-word; }
.r-user .bubble { background: var(--brand); color: #fff; border-bottom-right-radius: 3px; }
.r-assistant .bubble { background: #fff; border: 1px solid var(--line); border-bottom-left-radius: 3px; }
.r-system .bubble { background: #f1f5f9; color: var(--muted); font-size: 12px; }
.r-tool .bubble { background: #fdf3e3; color: #92400e; font-size: 12.5px; font-family: "SF Mono", Consolas, monospace; }
.bubble.thinking { color: var(--muted); font-style: italic; }
.composer { display: flex; gap: 10px; margin-top: 14px; }
.composer input { flex: 1; }
</style>
