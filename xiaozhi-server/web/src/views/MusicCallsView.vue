<script setup>
import { ref, onMounted } from 'vue'
import { api } from '../api'

// ===== 歌曲调用日志（原「音源与音乐 → 调用日志」标签页）=====
const calls = ref([])
const callTotal = ref(0)
const callLimit = 20
const callOffset = ref(0)
const filterStatus = ref('')
const filterDevice = ref('')
const filterKeyword = ref('')
const devices = ref([])
const expanded = ref(new Set())
const logLoading = ref(false)
const previewLoading = ref('')
const audioEl = ref(null)
const msg = ref('')
const msgType = ref('')
const stats = ref({ today: 0, today_ok: 0, today_fail: 0, success_rate: 0, hot_songs: [] })

function setMsg(text, type = 'info') {
  msg.value = text
  msgType.value = type
  if (text) setTimeout(() => { if (msg.value === text) msg.value = '' }, 5000)
}

function fmtTime(t) {
  if (!t) return '-'
  const d = new Date(t)
  const p = (n) => String(n).padStart(2, '0')
  return `${p(d.getMonth() + 1)}-${p(d.getDate())} ${p(d.getHours())}:${p(d.getMinutes())}:${p(d.getSeconds())}`
}
function fmtDur(ms) {
  if (!ms && ms !== 0) return '-'
  if (ms < 1000) return ms + 'ms'
  return (ms / 1000).toFixed(1) + 's'
}
const FAIL_LABEL = {
  empty_keyword: '空关键词',
  search_error: '搜索失败',
  no_result: '无结果',
  resolve_failed: '解析失败',
  tool_error: '工具异常',
}
function sourceLabel(sourceFrom, platform) {
  const from = {
    lx: '外部源', custom: '自定义源', netease: '网易官方',
  }[sourceFrom]
  const plat = (platform || '').toUpperCase()
  if (from && plat) return `${from} · ${plat}`
  return from || plat || '-'
}

async function loadCalls() {
  logLoading.value = true
  try {
    const params = new URLSearchParams()
    if (filterStatus.value) params.set('status', filterStatus.value)
    if (filterDevice.value) params.set('device', filterDevice.value)
    if (filterKeyword.value.trim()) params.set('keyword', filterKeyword.value.trim())
    params.set('limit', String(callLimit))
    params.set('offset', String(callOffset.value))
    const [list, st, dv] = await Promise.all([
      api.musicCalls(params.toString()),
      api.musicCallsStats(),
      api.musicCallsDevices(),
    ])
    calls.value = list.records || []
    callTotal.value = list.total || 0
    stats.value = st || stats.value
    devices.value = dv.devices || []
  } catch (e) {
    setMsg('加载调用日志失败：' + e.message, 'err')
  } finally {
    logLoading.value = false
  }
}

function applyFilter() {
  callOffset.value = 0
  expanded.value = new Set()
  loadCalls()
}
function toggleExpand(id) {
  const s = new Set(expanded.value)
  s.has(id) ? s.delete(id) : s.add(id)
  expanded.value = s
}
function clearCalls() {
  if (!confirm('确定清空全部音乐调用日志？此操作不可撤销，且不影响对话记录。')) return
  api.musicCallsClear().then(() => {
    setMsg('已清空音乐调用日志', 'ok')
    callOffset.value = 0
    loadCalls()
  }).catch((e) => setMsg('清空失败：' + e.message, 'err'))
}

async function preview(rec) {
  if (!rec) return
  const mark = rec.info_key || rec.stream_id || rec.id || rec.keyword || ''
  previewLoading.value = mark
  const isSongResult = !!(rec.name && (rec.id || rec.songmid || rec.info_key))
  const plat = rec.platform || (rec.source === 'netease' ? 'wy' : rec.source) || ''
  try {
    const r = await api.musicPreview({
      stream_id: rec.stream_id || undefined,
      keyword: rec.keyword || rec.name || rec.song || undefined,
      platform: plat || undefined,
      quality: rec.quality || undefined,
      info_key: rec.info_key || undefined,
      song_id: isSongResult ? (rec.songmid || rec.id) : undefined,
      song_name: isSongResult ? rec.name : undefined,
      singer: rec.singer || undefined,
    })
    if (!r.ok) throw new Error(r.error || '试听失败')
    setTimeout(() => {
      if (audioEl.value) {
        audioEl.value.src = r.play_url
        audioEl.value.play().catch((e) => setMsg('浏览器阻止了自动播放：' + e.message, 'err'))
      }
    }, 30)
    setMsg(`试听：${r.song || rec.song || rec.name || rec.keyword}${r.singer ? ' - ' + r.singer : ''}`, 'ok')
  } catch (e) {
    setMsg('试听失败：' + e.message, 'err')
  } finally {
    previewLoading.value = ''
  }
}

onMounted(loadCalls)
</script>

<template>
  <div class="card panel music-logs">
    <div class="head-row">
      <div>
        <h2 style="margin:0">歌曲调用日志 <span class="tag">服务端链路判定</span></h2>
        <div class="sub" style="margin-top:4px">记录每次 music_play 调用：谁点了什么、播了哪首、成功还是失败。日志单独存储，不影响对话记录。</div>
      </div>
      <button class="btn danger" @click="clearCalls">清空日志</button>
    </div>

    <div v-if="msg" class="toast" :class="msgType">{{ msg }}</div>
    <audio ref="audioEl" style="display:none" controls />

    <div class="mini-stats">
      <div class="ms brand"><div class="k">今日调用</div><div class="v">{{ stats.today || 0 }}</div></div>
      <div class="ms ok"><div class="k">成功</div><div class="v">{{ stats.today_ok || 0 }}</div></div>
      <div class="ms bad"><div class="k">失败</div><div class="v">{{ stats.today_fail || 0 }}</div></div>
      <div class="ms"><div class="k">热门歌曲</div><div class="v hot">
        <span v-if="(stats.hot_songs || []).length">{{ stats.hot_songs.slice(0, 3).map(s => s.song).join(' · ') }}</span>
        <span v-else>-</span>
      </div></div>
    </div>

    <div class="filters">
      <select v-model="filterStatus" @change="applyFilter">
        <option value="">全部状态</option><option value="ok">成功</option><option value="fail">失败</option>
      </select>
      <select v-model="filterDevice" @change="applyFilter">
        <option value="">全部设备</option>
        <option v-for="d in devices" :key="d" :value="d">{{ d }}</option>
      </select>
      <input v-model="filterKeyword" class="input grow" placeholder="搜索用户原话 / 歌曲 / 歌手" @keyup.enter="applyFilter" />
      <button class="btn" @click="applyFilter">刷新</button>
    </div>

    <div v-if="logLoading" class="empty" style="padding:24px">加载中…</div>
    <div v-else-if="calls.length === 0" class="empty" style="padding:30px">
      <div style="font-size:24px;opacity:.4">♫</div>
      <div class="sub" style="margin-top:8px">暂无调用日志。设备点歌后，这里会记录每次 music_play 的结果。</div>
    </div>
    <div v-else class="log-table-wrap">
      <table>
        <thead><tr>
          <th>时间</th><th>设备</th><th>用户原话</th><th>播放歌曲</th><th>音源</th>
          <th>结果</th><th>耗时</th><th></th>
        </tr></thead>
        <tbody>
          <template v-for="c in calls" :key="c.id">
            <tr>
              <td class="nowrap">{{ fmtTime(c.time) }}</td>
              <td>{{ c.device_id || '-' }}</td>
              <td class="user-say" :title="c.user_text">{{ c.user_text || '-' }}</td>
              <td>
                <template v-if="c.success"><b>{{ c.song }}</b> <span class="singer">{{ c.singer }}</span></template>
                <template v-else><span class="muted">未播放</span></template>
              </td>
              <td><span v-if="c.success" class="pill">{{ sourceLabel(c.source_from, c.platform) }}</span><span v-else class="muted">-</span></td>
              <td>
                <span v-if="c.success" class="status ok">● 成功</span>
                <span v-else class="status fail">● 失败</span>
              </td>
              <td>{{ fmtDur(c.duration_ms) }}</td>
              <td class="nowrap">
                <button v-if="c.success" class="detail-btn" :disabled="!!previewLoading" @click="preview(c)">
                  {{ previewLoading === (c.stream_id || c.id) ? '试听中…' : '▶ 试听' }}
                </button>
                <button class="detail-btn" @click="toggleExpand(c.id)">{{ expanded.has(c.id) ? '收起' : '详情' }}</button>
              </td>
            </tr>
            <tr v-if="expanded.has(c.id)" class="detail-row">
              <td colspan="8">
                <div class="detail-grid">
                  <div><div class="k">用户原话</div><div class="v">{{ c.user_text || '-' }}</div></div>
                  <div><div class="k">识别关键词</div><div class="v">{{ c.keyword || '-' }}</div></div>
                  <div><div class="k">命中歌曲</div><div class="v">{{ c.song ? c.song + (c.singer ? ' / ' + c.singer : '') : '-' }}</div></div>
                  <div><div class="k">音源</div><div class="v">{{ sourceLabel(c.source_from, c.platform) }}</div></div>
                  <div><div class="k">play_url</div><div class="v">{{ c.play_url || '—（未生成）' }}</div></div>
                  <div><div class="k">耗时</div><div class="v">{{ fmtDur(c.duration_ms) }}</div></div>
                  <div><div class="k">会话 ID</div><div class="v">{{ c.session_id || '-' }}</div></div>
                  <div><div class="k">设备 ID</div><div class="v">{{ c.device_id || '-' }}</div></div>
                </div>
                <div v-if="!c.success" class="reason">
                  ✕ {{ FAIL_LABEL[c.fail_reason] || c.fail_reason || '失败' }}<span v-if="c.error">：{{ c.error }}</span>
                </div>
                <div v-if="c.success && c.play_url" class="reason-ok">
                  ✓ 服务端链路成功：已解析直链并下发 play_url
                </div>
              </td>
            </tr>
          </template>
        </tbody>
      </table>
    </div>
    <div class="hint">
      共 {{ callTotal }} 条 · 每页 {{ callLimit }} 条
      <button class="detail-btn" :disabled="callOffset === 0" @click="callOffset = Math.max(0, callOffset - callLimit); loadCalls()">上一页</button>
      <button class="detail-btn" :disabled="callOffset + callLimit >= callTotal" @click="callOffset += callLimit; loadCalls()">下一页</button>
    </div>
  </div>
</template>

<style scoped>
.head-row { display: flex; justify-content: space-between; align-items: flex-start; gap: 12px; margin-bottom: 14px; }
.tag { font-size: 10px; font-weight: 600; color: var(--brand); background: var(--brand-soft); padding: 2px 7px; border-radius: 5px; }
.sub { font-size: 11.5px; color: var(--muted); }
.muted { color: var(--muted); }
.btn { border: 1px solid var(--line); background: #fff; color: var(--ink); border-radius: 8px; padding: 8px 13px; font-size: 12.5px; font-weight: 600; cursor: pointer; }
.btn:hover { border-color: var(--brand); color: var(--brand); }
.btn.danger { color: var(--err); border-color: #fecaca; }
.toast { padding: 10px 14px; border-radius: 9px; margin-bottom: 14px; font-size: 13px; }
.toast.ok { background: #e7f8f1; color: var(--up); }
.toast.err { background: #fde8e8; color: var(--err); }
.toast.info { background: var(--brand-soft); color: var(--brand); }
.mini-stats { display: grid; grid-template-columns: repeat(4, 1fr); gap: 10px; margin-bottom: 14px; }
@media (max-width: 900px) { .mini-stats { grid-template-columns: repeat(2, 1fr); } }
.ms { background: #fafbfc; border: 1px solid var(--line); border-radius: 9px; padding: 11px 13px; }
.ms .k { font-size: 11px; color: var(--muted); }
.ms .v { font-size: 20px; font-weight: 700; margin-top: 3px; }
.ms.ok .v { color: var(--up); } .ms.bad .v { color: var(--err); } .ms.brand .v { color: var(--brand); }
.ms .v.hot { font-size: 14px; margin-top: 8px; }
.filters { display: flex; gap: 9px; flex-wrap: wrap; align-items: center; margin-bottom: 12px; }
.filters .grow { flex: 1; min-width: 180px; }
.input, select { border: 1px solid var(--line); border-radius: 8px; padding: 8px 11px; font-size: 12.5px; background: #fff; color: var(--ink); font-family: inherit; }
.input:focus, select:focus { outline: 2px solid var(--brand-soft); border-color: var(--brand); }
.log-table-wrap { overflow-x: auto; }
table { width: 100%; border-collapse: collapse; font-size: 12.5px; }
th { text-align: left; color: var(--muted); font-weight: 600; font-size: 11px; padding: 9px 10px; border-bottom: 1px solid var(--line); white-space: nowrap; }
td { padding: 10px; border-bottom: 1px solid #f1f3f7; vertical-align: middle; }
.nowrap { white-space: nowrap; }
.user-say { color: #334155; max-width: 190px; overflow: hidden; text-overflow: ellipsis; white-space: nowrap; }
.singer { color: var(--muted); font-size: 11.5px; }
.pill { font-size: 10.5px; background: #f1f5f9; color: #475569; padding: 2px 7px; border-radius: 5px; white-space: nowrap; }
.status { font-size: 11px; font-weight: 700; padding: 2px 8px; border-radius: 10px; white-space: nowrap; }
.status.ok { color: var(--up); background: #e7f8f1; } .status.fail { color: var(--err); background: #fde8e8; }
.detail-btn { border: 0; background: none; color: var(--brand); font-size: 11.5px; cursor: pointer; font-weight: 600; margin-right: 6px; }
.detail-btn:disabled { opacity: .45; cursor: not-allowed; }
.detail-row td { background: #fafbfc; padding: 12px 16px; }
.detail-grid { display: grid; grid-template-columns: repeat(4, 1fr); gap: 10px 18px; font-size: 11.5px; }
@media (max-width: 900px) { .detail-grid { grid-template-columns: repeat(2, 1fr); } }
.detail-grid .k { color: var(--muted); }
.detail-grid .v { color: #334155; margin-top: 2px; word-break: break-all; }
.reason { margin-top: 10px; font-size: 11.5px; color: var(--err); background: #fff5f5; border: 1px solid #fee2e2; border-radius: 7px; padding: 8px 11px; }
.reason-ok { margin-top: 10px; font-size: 11.5px; color: var(--up); background: #f0fdf6; border: 1px solid #c6ecdc; border-radius: 7px; padding: 8px 11px; }
.hint { font-size: 11.5px; color: var(--muted); margin-top: 10px; }
.empty { padding: 30px; text-align: center; color: var(--muted); font-size: 12.5px; }
</style>
