<script setup>
import { ref, computed, onMounted, onUnmounted, watch } from 'vue'
import { api } from '../api'

const rows = ref([])
const total = ref(0)
const selectedId = ref('')
const detail = ref(null)
const detailError = ref('')
const error = ref('')
const lastUpdate = ref(null)

const keyword = ref('')
const source = ref('')
const status = ref('')
const round = ref('')
const limit = ref(50)
const autoRefresh = ref(true)

let timer = null

function query() {
  const p = []
  if (source.value) p.push('source=' + encodeURIComponent(source.value))
  if (status.value) p.push('status=' + encodeURIComponent(status.value))
  if (round.value) p.push('round=' + encodeURIComponent(round.value))
  p.push('limit=' + limit.value)
  return p.join('&')
}

async function load() {
  try {
    const d = await api.llmLogs(query())
    rows.value = d.entries || []
    total.value = d.total || 0
    lastUpdate.value = new Date()
    error.value = ''
  } catch (e) {
    error.value = '读取调用日志失败：' + e.message
  }
}

async function openDetail(id) {
  selectedId.value = id
  detail.value = null
  detailError.value = ''
  try {
    const d = await api.llmLog(id)
    if (!d.ok) {
      detailError.value = d.error || '读取失败'
      return
    }
    detail.value = d.entry
  } catch (e) {
    detailError.value = e.message
  }
}

async function clear() {
  if (!window.confirm('确定清空内存中的 LLM 调用日志吗？')) return
  try {
    await api.llmLogsClear()
    selectedId.value = ''
    detail.value = null
    await load()
  } catch (e) {
    error.value = '清空失败：' + e.message
  }
}

const filtered = computed(() => {
  const k = keyword.value.trim().toLowerCase()
  if (!k) return rows.value
  return rows.value.filter((e) =>
    [e.session_id, e.model, e.response, e.error, e.base_url, e.status, e.channel, e.role]
      .join(' ')
      .toLowerCase()
      .includes(k)
  )
})

const prettyRequest = computed(() => {
  if (!detail.value || !detail.value.request) return ''
  try {
    return JSON.stringify(detail.value.request, null, 2)
  } catch (e) {
    return String(detail.value.request)
  }
})

const prettyTools = computed(() => {
  if (!detail.value || !detail.value.tool_calls || !detail.value.tool_calls.length) return ''
  return JSON.stringify(detail.value.tool_calls, null, 2)
})

function fmtTime(t) {
  if (!t) return '—'
  const d = new Date(t)
  return d.toLocaleTimeString('zh-CN', { hour12: false }) + '.' + String(d.getMilliseconds()).padStart(3, '0')
}

function fmtMS(ms) {
  if (ms === null || ms === undefined) return '—'
  return ms >= 1000 ? (ms / 1000).toFixed(2) + 's' : ms + 'ms'
}

function durClass(ms) {
  if (ms >= 8000) return 'bad'
  if (ms >= 4000) return 'warn'
  return 'good'
}

function statusClass(s) {
  if (s === 'ok') return 'on'
  if (s === 'error') return 'err'
  return 'off'
}

function sourceLabel(s) {
  return s === 'pipeline' ? '设备对话' : s === 'admin-test' ? '后台测试' : s || '未知'
}
function roleLabel(r) {
  return r === 'primary' ? '主用' : r === 'backup' ? '备用接管' : r === 'test' ? '测试' : r || ''
}

function roundLabel(n) {
  if (n === 1) return '首轮·带工具'
  if (n === 2) return '第二轮·润色'
  return n ? '第 ' + n + ' 轮' : '—'
}

function short(s, n) {
  if (!s) return '—'
  return s.length > n ? s.slice(0, n) + '…' : s
}

watch([source, status, round, limit], () => load())

onMounted(() => {
  load()
  timer = setInterval(() => {
    if (autoRefresh.value) load()
  }, 2000)
})
onUnmounted(() => {
  if (timer) clearInterval(timer)
})
</script>

<template>
  <div class="card panel llmpage">
    <div class="head">
      <h2>LLM 调用日志 <span class="tag">诊断</span></h2>
      <div class="meta">
        <span>累计 {{ total }} 次</span>
        <span v-if="lastUpdate">{{ lastUpdate.toLocaleTimeString() }} 更新</span>
      </div>
    </div>

    <div class="note" style="margin-top:0">
      记录每次真实 LLM 调用的原始请求、回复、工具调用与分段耗时。<b>响应头</b>越久说明网关排队/建连越慢；<b>首字</b>体现模型推理；
      工具调用后的第二轮（<b>润色</b>）在这里能直接看到请求里到底带了哪些历史消息。日志保存在 SQLite，重启服务后仍可查看。
    </div>

    <div class="tools">
      <input v-model="keyword" class="search" placeholder="过滤会话 ID / 模型 / 回复内容" />
      <select v-model="source" class="sel">
        <option value="">全部来源</option>
        <option value="pipeline">设备对话</option>
        <option value="admin-test">后台测试</option>
      </select>
      <select v-model="status" class="sel">
        <option value="">全部状态</option>
        <option value="ok">成功</option>
        <option value="error">失败</option>
        <option value="canceled">取消</option>
      </select>
      <select v-model="round" class="sel">
        <option value="">全部轮次</option>
        <option value="1">首轮·带工具</option>
        <option value="2">第二轮·润色</option>
      </select>
      <select v-model.number="limit" class="sel">
        <option :value="20">最近 20 次</option>
        <option :value="50">最近 50 次</option>
        <option :value="100">最近 100 次</option>
        <option :value="200">最近 200 次</option>
      </select>
      <label class="chk"><input type="checkbox" v-model="autoRefresh" /> 自动刷新</label>
      <button class="btn ghost" @click="load">刷新</button>
      <button class="btn ghost" @click="clear">清空</button>
    </div>

    <div v-if="error" class="errmsg">{{ error }}</div>

    <div class="tablewrap">
      <table>
        <thead>
          <tr>
            <th>时间</th>
            <th>来源 / 轮次</th>
            <th>会话</th>
            <th>状态</th>
            <th>响应头</th>
            <th>首字</th>
            <th>总耗时</th>
            <th>数据</th>
            <th>回复 / 错误摘要</th>
          </tr>
        </thead>
        <tbody>
          <tr
            v-for="e in filtered"
            :key="e.id"
            :class="{ picked: e.id === selectedId }"
            @click="openDetail(e.id)"
          >
            <td class="mono">{{ fmtTime(e.started_at) }}</td>
            <td>
              <span class="pill soft">{{ sourceLabel(e.source) }}</span>
              <div class="sub">{{ roundLabel(e.round) }}<span v-if="e.attempt > 1"> · 重试×{{ e.attempt - 1 }}</span></div>
              <div v-if="e.channel" class="sub">
                {{ e.channel }}<span v-if="e.role === 'backup'" class="fallback-tag"> · 备用接管</span>
              </div>
            </td>
            <td class="mono sub">{{ short(e.session_id || '—', 12) }}</td>
            <td><span class="pill" :class="statusClass(e.status)">{{ e.status }}</span></td>
            <td class="mono" :class="durClass(e.headers_ms)">{{ fmtMS(e.headers_ms) }}</td>
            <td class="mono" :class="durClass(e.first_chunk_ms)">{{ fmtMS(e.first_chunk_ms) }}</td>
            <td class="mono" :class="durClass(e.total_ms)">{{ fmtMS(e.total_ms) }}</td>
            <td class="sub">
              {{ e.events }} 事件 / {{ e.bytes }}B<br />
              <span v-if="e.tool_calls && e.tool_calls.length" class="toolhit">
                工具 × {{ e.tool_calls.length }}
              </span>
            </td>
            <td class="summary">{{ short(e.error || e.response || '（无文本输出）', 46) }}</td>
          </tr>
          <tr v-if="!filtered.length">
            <td colspan="9" class="empty">暂无调用记录。发起一次对话或后台「模型测试」后即可看到。</td>
          </tr>
        </tbody>
      </table>
    </div>

    <div v-if="selectedId" class="detail">
      <div class="head">
        <h3>调用详情 <span class="sub mono">{{ selectedId }}</span></h3>
        <button class="btn ghost small" @click="openDetail(selectedId)">重新加载</button>
      </div>
      <div v-if="detailError" class="errmsg">{{ detailError }}</div>
      <template v-if="detail">
        <div class="facts">
          <div><span>模型</span><b>{{ detail.model }}</b></div>
          <div><span>接口</span><b class="mono">{{ detail.base_url }}</b></div>
          <div v-if="detail.channel"><span>渠道</span><b>{{ detail.channel }}<template v-if="detail.role"> · {{ roleLabel(detail.role) }}</template></b></div>
          <div><span>响应头</span><b :class="durClass(detail.headers_ms)">{{ fmtMS(detail.headers_ms) }}</b></div>
          <div><span>首字</span><b :class="durClass(detail.first_chunk_ms)">{{ fmtMS(detail.first_chunk_ms) }}</b></div>
          <div><span>总耗时</span><b :class="durClass(detail.total_ms)">{{ fmtMS(detail.total_ms) }}</b></div>
          <div><span>finish_reason</span><b>{{ detail.finish_reason || '—' }}</b></div>
          <div v-if="detail.attempt > 1"><span>尝试次数</span><b>第 {{ detail.attempt }} 次（重试 {{ detail.attempt - 1 }} 次）</b></div>
        </div>

        <div class="blocks">
          <div>
            <h4>请求报文 <span class="sub">（发给模型的 messages / tools 原文）</span></h4>
            <pre class="code">{{ prettyRequest }}</pre>
          </div>
          <div>
            <h4>模型回复</h4>
            <pre class="code">{{ detail.response || '（无文本输出）' }}</pre>
            <h4 v-if="prettyTools">工具调用</h4>
            <pre v-if="prettyTools" class="code">{{ prettyTools }}</pre>
            <h4 v-if="detail.error">错误</h4>
            <pre v-if="detail.error" class="code errtext">{{ detail.error }}</pre>
          </div>
        </div>
      </template>
    </div>

    <div class="foot">显示 {{ filtered.length }} / {{ rows.length }} 条 · 每次点击行可展开完整请求与回复</div>
  </div>
</template>

<style scoped>
.llmpage .head { display: flex; align-items: center; justify-content: space-between; gap: 12px; flex-wrap: wrap; }
.llmpage h2, .llmpage h3 { margin: 0; }
.meta { display: flex; gap: 14px; font-size: 11.5px; color: var(--muted); }
.tools { display: flex; gap: 9px; align-items: center; margin: 14px 0 12px; flex-wrap: wrap; }
.search { flex: 1; min-width: 210px; border: 1px solid var(--line); border-radius: 8px; padding: 8px 11px; font-size: 13px; outline: none; }
.search:focus { border-color: var(--brand); }
.sel { border: 1px solid var(--line); border-radius: 8px; padding: 8px 10px; font-size: 13px; background: #fff; }
.chk { font-size: 12.5px; color: var(--muted); display: flex; align-items: center; gap: 5px; cursor: pointer; }
.btn.ghost { background: #fff; color: var(--ink); border: 1px solid var(--line); padding: 8px 14px; }
.btn.ghost:hover { background: #f8fafc; }
.btn.small { padding: 5px 10px; font-size: 12px; }
.errmsg { color: var(--err); font-size: 12px; margin-bottom: 10px; }
.tablewrap { overflow: auto; max-height: 46vh; border: 1px solid var(--line); border-radius: 10px; }
table { width: 100%; border-collapse: collapse; font-size: 12.5px; }
th { text-align: left; color: var(--muted); font-weight: 600; padding: 9px 10px; background: #f8fafc; position: sticky; top: 0; z-index: 1; white-space: nowrap; }
td { padding: 9px 10px; border-top: 1px solid var(--line); vertical-align: top; }
tbody tr { cursor: pointer; }
tbody tr:hover { background: var(--brand-soft); }
tbody tr.picked { background: #e0ecff; }
.mono { font-family: "SF Mono", Consolas, monospace; font-size: 11.5px; }
.good { color: var(--up); }
.warn { color: var(--warn); font-weight: 600; }
.bad { color: var(--err); font-weight: 700; }
.summary { max-width: 280px; word-break: break-all; }
.toolhit { color: var(--brand); font-weight: 600; }
.fallback-tag { color: #b45309; font-weight: 600; }
.pill.soft { background: #eef2f7; color: #475569; }
.pill.err { background: #fee2e2; color: var(--err); }
.pill.off { background: #e5e7eb; color: #4b5563; }
.detail { margin-top: 16px; border: 1px solid var(--line); border-radius: 10px; padding: 14px; background: #fff; }
.facts { display: grid; grid-template-columns: repeat(auto-fit, minmax(130px, 1fr)); gap: 10px; margin: 12px 0; }
.facts div { background: #f8fafc; border-radius: 8px; padding: 8px 10px; }
.facts span { display: block; font-size: 11px; color: var(--muted); }
.facts b { font-size: 12.5px; word-break: break-all; }
.blocks { display: grid; grid-template-columns: 1fr 1fr; gap: 14px; }
@media (max-width: 980px) { .blocks { grid-template-columns: 1fr; } }
.blocks h4 { margin: 10px 0 6px; font-size: 12.5px; }
.blocks .code { max-height: 360px; overflow: auto; margin: 0; }
.errtext { color: var(--err); }
.foot { font-size: 11px; color: var(--muted); margin-top: 9px; text-align: right; }
</style>
