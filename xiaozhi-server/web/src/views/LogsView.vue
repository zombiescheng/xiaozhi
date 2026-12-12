<script setup>
import { ref, computed, onMounted, onUnmounted, watch, nextTick } from 'vue'
import { api } from '../api'

const lines = ref([])
const total = ref(0)
const uptime = ref(0)
const keyword = ref('')
const limit = ref(300)
const autoScroll = ref(true)
const error = ref('')
const lastUpdate = ref(null)
const box = ref(null)
let timer = null

async function load() {
  try {
    const d = await api.logs(limit.value)
    lines.value = d.lines || []
    total.value = d.total || 0
    uptime.value = d.uptime_sec || 0
    lastUpdate.value = new Date()
    error.value = ''
    if (autoScroll.value) {
      await nextTick()
      if (box.value) box.value.scrollTop = box.value.scrollHeight
    }
  } catch (e) {
    error.value = '读取日志失败：' + e.message
  }
}

async function clear() {
  try {
    await api.logsClear()
    await load()
  } catch (e) {
    error.value = '清空失败：' + e.message
  }
}

const filtered = computed(() => {
  const k = keyword.value.trim().toLowerCase()
  if (!k) return lines.value
  return lines.value.filter((l) => l.toLowerCase().includes(k))
})

function fmtUptime(s) {
  if (!s) return '刚刚'
  if (s < 60) return s + ' 秒'
  if (s < 3600) return Math.floor(s / 60) + ' 分 ' + (s % 60) + ' 秒'
  return Math.floor(s / 3600) + ' 小时 ' + Math.floor((s % 3600) / 60) + ' 分'
}

// 按关键事件着色，方便一眼定位设备报到与 VAD 判停。
function lineClass(line) {
  if (/\[耗时\]/.test(line)) return 'cost'
  if (/\[http\]|\[ota\]|\[ws\]/.test(line)) return 'evt'
  if (/\[vad\]/.test(line)) return 'vad'
  if (/STT|stt/.test(line)) return 'stt'
  if (/TTS|tts/.test(line)) return 'tts'
  if (/error|失败|403|500|panic|错误/.test(line)) return 'err'
  return ''
}

watch(limit, load)
onMounted(() => {
  load()
  timer = setInterval(load, 1500)
})
onUnmounted(() => {
  if (timer) clearInterval(timer)
})
</script>

<template>
  <div class="card panel logpage">
    <div class="head">
      <h2>运行日志 <span class="tag">实时</span></h2>
      <div class="meta">
        <span>缓存 {{ total }} 行</span>
        <span>运行 {{ fmtUptime(uptime) }}</span>
        <span v-if="lastUpdate">{{ lastUpdate.toLocaleTimeString() }} 更新</span>
      </div>
    </div>

    <div class="note" style="margin-top:0">
      设备报到看 <b>[http] POST /xiaozhi/ota/</b>；唤醒判停看 <b>[vad] 判停</b>；识别与回复看
      <b>STT / TTS</b>。每轮对话的阶段耗时看 <b>[耗时]</b>（末行「本轮汇总」一眼看全瓶颈）。每 1.5 秒自动刷新。
    </div>

    <div class="tools">
      <input v-model="keyword" class="search" placeholder="过滤关键词，如 判停 / STT / 设备ID" />
      <select v-model.number="limit" class="sel">
        <option :value="100">最近 100 行</option>
        <option :value="300">最近 300 行</option>
        <option :value="1000">最近 1000 行</option>
        <option :value="3000">最近 3000 行</option>
      </select>
      <label class="chk"><input type="checkbox" v-model="autoScroll" /> 自动滚动</label>
      <button class="btn ghost" @click="clear">清空</button>
    </div>

    <div v-if="error" class="errmsg">{{ error }}</div>

    <div class="terminal" ref="box">
      <div v-if="!filtered.length" class="emptyterm">暂无日志（或没有匹配的行）</div>
      <div v-for="(l, i) in filtered" :key="i" class="line" :class="lineClass(l)">
        <span class="ln">{{ i + 1 }}</span><span class="txt">{{ l }}</span>
      </div>
    </div>

    <div class="foot">显示 {{ filtered.length }} / {{ lines.length }} 行 · 日志同时写入 logs/server.log</div>
  </div>
</template>

<style scoped>
.logpage .head { display: flex; align-items: center; justify-content: space-between; gap: 12px; flex-wrap: wrap; }
.logpage h2 { margin: 0; }
.meta { display: flex; gap: 14px; font-size: 11.5px; color: var(--muted); }
.tools { display: flex; gap: 10px; align-items: center; margin: 14px 0 12px; flex-wrap: wrap; }
.search { flex: 1; min-width: 200px; border: 1px solid var(--line); border-radius: 8px; padding: 8px 11px; font-size: 13px; outline: none; }
.search:focus { border-color: var(--brand); }
.sel { border: 1px solid var(--line); border-radius: 8px; padding: 8px 10px; font-size: 13px; background: #fff; }
.chk { font-size: 12.5px; color: var(--muted); display: flex; align-items: center; gap: 5px; cursor: pointer; }
.btn.ghost { background: #fff; color: var(--ink); border: 1px solid var(--line); padding: 8px 14px; }
.btn.ghost:hover { background: #f8fafc; }
.errmsg { color: var(--err); font-size: 12px; margin-bottom: 10px; }
.terminal {
  height: min(62vh, 620px); overflow: auto; background: #0d1117; border-radius: 10px;
  padding: 12px 0; font-family: "SF Mono", Consolas, "Courier New", monospace;
  font-size: 12px; line-height: 1.65;
}
.line { display: flex; padding: 1px 14px; white-space: pre-wrap; word-break: break-all; color: #c9d1d9; }
.line:hover { background: #161b22; }
.ln { color: #484f58; width: 38px; flex: 0 0 38px; user-select: none; }
.txt { flex: 1; }
.line.evt .txt { color: #58a6ff; }
.line.cost .txt { color: #7ee787; font-weight: 600; }
.line.vad .txt { color: #d29922; font-weight: 600; }
.line.stt .txt { color: #bc8cff; }
.line.tts .txt { color: #3fb950; }
.line.err .txt { color: #f85149; font-weight: 600; }
.emptyterm { color: #8b949e; text-align: center; padding: 40px; }
.foot { font-size: 11px; color: var(--muted); margin-top: 9px; text-align: right; }
</style>
