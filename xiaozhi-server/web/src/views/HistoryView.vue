<script setup>
import { computed, ref, onMounted, onUnmounted } from 'vue'
import { api } from '../api'

const records = ref([])
const total = ref(0)
const stats = ref({ total: 0, today: 0, tool_calls: 0, interrupted: 0, avg_latency_ms: 0, devices: [] })
const keyword = ref('')
const deviceFilter = ref('')
const limit = 20
const offset = ref(0)
const loading = ref(true)
const refreshing = ref(false)
const clearConfirm = ref(false)
const msg = ref('')
const activationDevices = ref([])

function isVirtual(id) {
  return typeof id === 'string' && id.startsWith('webchat:')
}
function deviceLabel(id) {
  if (!id) return '未知设备'
  if (isVirtual(id)) return '虚拟设备（客服对话）'
  return id
}
// 设备下拉：以设备管理中的设备为准（含内置虚拟设备），并补充历史记录里已不存在的设备。
const deviceOptions = computed(() => {
  const seen = new Set()
  const out = []
  for (const d of activationDevices.value) {
    if (!d.device_id || seen.has(d.device_id)) continue
    seen.add(d.device_id)
    out.push({ id: d.device_id, virtual: !!d.virtual || isVirtual(d.device_id), label: deviceLabel(d.device_id) })
  }
  for (const id of stats.value.devices || []) {
    if (!id || seen.has(id)) continue
    seen.add(id)
    out.push({ id, virtual: isVirtual(id), label: deviceLabel(id) })
  }
  return out
})

// silent=true 用于后台轮询/手动刷新：不进入整页 loading 态，保留已渲染列表，
// 避免 v-if 切换把列表节点卸载重建导致滚动条回弹。
async function load({ silent = false } = {}) {
  if (silent) refreshing.value = true
  else loading.value = true
  try {
    const params = new URLSearchParams({
      limit: String(limit),
      offset: String(offset.value),
    })
    if (keyword.value.trim()) params.set('keyword', keyword.value.trim())
    if (deviceFilter.value) params.set('device_id', deviceFilter.value)
    const [list, st, act] = await Promise.all([
      api.history(params.toString()),
      api.historyStats(),
      api.activation().catch(() => null),
    ])
    records.value = list.records || []
    total.value = list.total || 0
    stats.value = st
    if (act && act.devices) activationDevices.value = act.devices
  } catch (e) {
    msg.value = '加载失败：' + e.message
  } finally {
    if (silent) refreshing.value = false
    else loading.value = false
  }
}

function search() {
  offset.value = 0
  load()
}

function nextPage() {
  if (offset.value + limit < total.value) {
    offset.value += limit
    load()
  }
}
function prevPage() {
  if (offset.value >= limit) {
    offset.value -= limit
    load()
  }
}

async function clearAll() {
  try {
    const r = await api.historyClear()
    if (r.ok) {
      msg.value = '对话记录已清空'
      clearConfirm.value = false
      offset.value = 0
      load()
    }
  } catch (e) {
    msg.value = '清空失败：' + e.message
  }
}

function fmtTime(t) {
  if (!t) return '-'
  const d = new Date(t)
  const pad = (n) => String(n).padStart(2, '0')
  return `${pad(d.getMonth() + 1)}-${pad(d.getDate())} ${pad(d.getHours())}:${pad(d.getMinutes())}:${pad(d.getSeconds())}`
}
function fmtLatency(ms) {
  if (!ms) return '-'
  return ms >= 1000 ? (ms / 1000).toFixed(2) + 's' : ms + 'ms'
}

let timer = null
function onVisible() {
  // 从后台切回来时补一次刷新
  if (!document.hidden) load({ silent: true })
}
onMounted(() => {
  load()
  // 真机对话完成后记录是实时写入的；页面停留时自动刷新，避免看不到最新一轮
  timer = setInterval(() => {
    if (document.hidden) return
    load({ silent: true })
  }, 5000)
  document.addEventListener('visibilitychange', onVisible)
})
onUnmounted(() => {
  if (timer) clearInterval(timer)
  document.removeEventListener('visibilitychange', onVisible)
})
</script>

<template>
  <div>
    <div class="cards">
      <div class="card stat">
        <div class="lab">◷ 累计对话</div>
        <div class="val">{{ stats.total }}<small>轮</small></div>
        <div class="foot">今日新增 {{ stats.today }} 轮</div>
      </div>
      <div class="card stat">
        <div class="lab">⚒ 工具调用</div>
        <div class="val">{{ stats.tool_calls }}<small>次</small></div>
        <div class="foot">含音乐点播等</div>
      </div>
      <div class="card stat">
        <div class="lab">⏱ 平均响应</div>
        <div class="val">{{ stats.avg_latency_ms }}<small>ms</small></div>
        <div class="foot">语音→回复完成</div>
      </div>
      <div class="card stat">
        <div class="lab">▣ 设备数</div>
        <div class="val">{{ (stats.devices || []).length }}<small>台</small></div>
        <div class="foot">打断 {{ stats.interrupted }} 次</div>
      </div>
    </div>

    <div class="card panel">
      <h2>对话记录 <span class="tag">M3</span></h2>

      <div class="filters">
        <input v-model="keyword" @keyup.enter="search" placeholder="搜索对话内容…" class="input" />
        <select v-model="deviceFilter" @change="search" class="input">
          <option value="">全部设备</option>
          <option v-for="d in deviceOptions" :key="d.id" :value="d.id">{{ d.label }}</option>
        </select>
        <button class="btn" @click="search">搜索</button>
        <button class="btn ghost" @click="load({ silent: true })">刷新</button>
        <span class="auto-tip">{{ refreshing ? '刷新中…' : '每 5 秒自动刷新' }}</span>
        <button class="btn ghost" @click="clearConfirm = !clearConfirm">清空</button>
      </div>

      <div v-if="clearConfirm" class="confirm">
        确定清空全部对话记录？此操作不可恢复。
        <button class="btn danger" @click="clearAll">确定清空</button>
        <button class="btn ghost" @click="clearConfirm = false">取消</button>
      </div>
      <div v-if="msg" class="hint">{{ msg }}</div>

      <div v-if="loading && records.length === 0" class="empty">加载中…</div>
      <div v-else-if="records.length === 0" class="empty">
        <div class="big">◷</div>暂无对话记录<br />
        <span class="sub">设备完成一轮对话后会自动记录</span>
      </div>
      <div v-else>
        <div v-for="r in records" :key="r.id" class="record">
          <div class="rec-head">
            <span class="rec-time">{{ fmtTime(r.time) }}</span>
            <span class="pill on" :class="{ virtual: isVirtual(r.device_id) }">{{ deviceLabel(r.device_id) }}</span>
            <span v-if="r.speaker_id" class="pill">{{ r.speaker_id }}</span>
            <span v-if="r.interrupted" class="pill warn">已打断</span>
            <span class="rec-latency">{{ fmtLatency(r.latency_ms) }}</span>
          </div>
          <div class="turn">
            <span class="who user">你</span>
            <span class="bubble user">{{ r.user_text || '(空)' }}</span>
          </div>
          <div class="turn">
            <span class="who bot">智</span>
            <span class="bubble bot">{{ r.assistant_text || '(无回复)' }}</span>
          </div>
          <div v-if="r.tool_calls && r.tool_calls.length" class="tools">
            <span v-for="(tc, i) in r.tool_calls" :key="i" class="tool-chip">
              ⚒ {{ tc.name }}
              <span v-if="tc.error" class="tool-err">· 失败</span>
              <span v-else-if="tc.result" class="tool-ok">· {{ tc.result.slice(0, 40) }}</span>
            </span>
          </div>
        </div>

        <div class="pager">
          <button class="btn ghost" :disabled="offset === 0" @click="prevPage">上一页</button>
          <span class="page-info">第 {{ offset + 1 }}–{{ Math.min(offset + limit, total) }} 条 / 共 {{ total }} 条</span>
          <button class="btn ghost" :disabled="offset + limit >= total" @click="nextPage">下一页</button>
        </div>
      </div>
    </div>
  </div>
</template>

<style scoped>
.filters { display: flex; gap: 10px; margin-bottom: 14px; flex-wrap: wrap; }
.input { border: 1px solid var(--line); border-radius: 8px; padding: 9px 12px; font-size: 13px; background: #fff; color: var(--ink); }
.input:focus { outline: 2px solid var(--brand-soft); border-color: var(--brand); }
.filters .input:first-child { flex: 1; min-width: 180px; }
.btn.ghost { background: #f1f3f7; color: var(--ink); }
.btn.ghost:hover { background: #e5e9f0; }
.btn.ghost:disabled { opacity: .4; cursor: not-allowed; }
.btn.danger { background: var(--err); }
.confirm { background: #fef2f2; border: 1px solid #fecaca; border-radius: 8px; padding: 12px 14px; margin-bottom: 14px; font-size: 13px; display: flex; align-items: center; gap: 10px; flex-wrap: wrap; }
.hint { font-size: 12px; color: var(--brand); margin-bottom: 12px; }
.auto-tip { font-size: 11.5px; color: var(--muted); align-self: center; }
.record { border: 1px solid var(--line); border-radius: 10px; padding: 13px 15px; margin-bottom: 12px; background: #fcfdff; }
.rec-head { display: flex; align-items: center; gap: 8px; margin-bottom: 10px; flex-wrap: wrap; }
.rec-time { font-family: "SF Mono", Consolas, monospace; font-size: 12px; color: var(--muted); }
.rec-latency { margin-left: auto; font-size: 11.5px; color: #9ca3af; font-family: "SF Mono", Consolas, monospace; }
.rec-head .pill.virtual { background: #f5f3ff; color: #6d28d9; }
.turn { display: flex; align-items: flex-start; gap: 9px; margin-bottom: 7px; }
.who { flex: 0 0 24px; height: 24px; border-radius: 7px; display: flex; align-items: center; justify-content: center; font-size: 11px; font-weight: 700; color: #fff; }
.who.user { background: #64748b; }
.who.bot { background: var(--brand); }
.bubble { padding: 7px 11px; border-radius: 9px; font-size: 13px; max-width: calc(100% - 40px); line-height: 1.6; word-break: break-word; }
.bubble.user { background: #f1f3f7; color: #334155; border-top-left-radius: 2px; }
.bubble.bot { background: var(--brand-soft); color: #1e3a8a; border-top-left-radius: 2px; }
.tools { display: flex; gap: 7px; flex-wrap: wrap; margin-top: 9px; padding-left: 33px; }
.tool-chip { font-size: 11px; background: #f5f3ff; color: var(--down); border: 1px solid #ede9fe; padding: 3px 9px; border-radius: 6px; }
.tool-ok { color: var(--up); }
.tool-err { color: var(--err); }
.pager { display: flex; align-items: center; justify-content: center; gap: 14px; margin-top: 16px; }
.page-info { font-size: 12px; color: var(--muted); }
</style>
