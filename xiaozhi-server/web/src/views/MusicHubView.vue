<script setup>
import { ref, computed, onMounted } from 'vue'
import { api } from '../api'

// ===== 顶部概览 / 服务状态 =====
const status = ref({ online: false, configured: false })
const streams = ref([])
// 历史上命令行测试用错编码写过一条歌名全是 U+FFFD 的坏会话，
// 展示层直接过滤掉，避免再看到一排问号；服务端重启后这条也会随内存态一起消失。
const cleanStreams = computed(() =>
  (streams.value || []).filter((p) => !/\uFFFD/.test(`${p.name || ''}${p.singer || ''}`)),
)
const stats = ref({ today: 0, today_ok: 0, today_fail: 0, success_rate: 0, total: 0, hot_songs: [], fail_reasons: {} })
const summary = ref({ total: 0, enabled: 0, loaded: 0 })

// ===== 标签页 =====
const tab = ref('calls')
const tabs = [
  { key: 'calls', label: '调用日志', hint: '新增' },
  { key: 'test', label: '音源测试' },
  { key: 'sources', label: '音源配置' },
  { key: 'about', label: '链路说明' },
]

// ===== 调用日志 =====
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
const previewId = ref('') // 正在试听的 stream_id
const audioUrl = ref('')
const audioEl = ref(null)
const msg = ref('')
const msgType = ref('')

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

// ===== 试听 =====
// rec 支持三种来源：
//   1) 调用日志行：{ stream_id, keyword, song, singer, platform }
//   2) 音源测试搜索结果：{ info_key, songmid, id, name, singer, platform, source }
//   3) 当前播放会话：调用处转成 { stream_id: p.id }
const previewLoading = ref('')
async function preview(rec) {
  if (!rec) return
  const mark = rec.info_key || rec.stream_id || rec.id || rec.keyword || ''
  previewLoading.value = mark
  // 是不是「音源测试」的搜索结果：有 name 且带 id/songmid/info_key 之一。
  // 注意：网易官方搜索结果没有 info_key（只有 id），不能靠 info_key 判断，
  // 否则关键词和歌曲 ID 都会丢，后端就报「请提供 stream_id、info_key 或 keyword」。
  const isSongResult = !!(rec.name && (rec.id || rec.songmid || rec.info_key))
  // 网易官方结果的 source 是 'netease'，音源服务内部平台 key 是 'wy'
  const plat = rec.platform || (rec.source === 'netease' ? 'wy' : rec.source) || ''
  try {
    const r = await api.musicPreview({
      stream_id: rec.stream_id || undefined,
      keyword: rec.keyword || rec.name || rec.song || undefined,
      platform: plat || undefined,
      quality: rec.quality || prefs.value.default_quality || undefined,
      info_key: rec.info_key || undefined,
      song_id: isSongResult ? (rec.songmid || rec.id) : undefined,
      song_name: isSongResult ? rec.name : undefined,
      singer: rec.singer || undefined,
    })
    if (!r.ok) throw new Error(r.error || '试听失败')
    audioUrl.value = r.play_url
    previewId.value = r.stream_id
    setTimeout(() => {
      if (audioEl.value) {
        audioEl.value.src = r.play_url
        audioEl.value.play().catch((e) => setMsg('浏览器阻止了自动播放：' + e.message, 'err'))
      }
    }, 30)
    setMsg(`试听：${r.song || rec.song || rec.name || rec.keyword}${r.singer ? ' - ' + r.singer : ''}`, 'ok')
    // 试听会新建播放会话，顺手刷新右侧列表
    api.musicStreams().then((s) => { streams.value = s.streams || [] }).catch(() => {})
  } catch (e) {
    setMsg('试听失败：' + e.message, 'err')
  } finally {
    previewLoading.value = ''
  }
}

// ===== 音乐偏好（默认平台 / 默认音质）=====
const prefs = ref({ default_platform: 'wy', default_quality: '320k', platforms: [], qualities: [] })
const prefsSaving = ref(false)
const PLAT_LABEL_FALLBACK = { wy: '网易', kg: '酷狗', kw: '酷我', tx: 'QQ', qs: 'QQ', mg: '咪咕', sd: 'QQ', bilibili: 'B站', joox: 'JOOX' }
function platLabel(key) {
  if (!key) return '全部平台'
  const p = (prefs.value.platforms || []).find((x) => x.key === key)
  return p ? p.label : (PLAT_LABEL_FALLBACK[key] || String(key).toUpperCase())
}
async function loadSettings() {
  try {
    const r = await api.musicSettings()
    if (r.ok) prefs.value = r
  } catch (e) { /* 偏好加载失败不影响主功能 */ }
}
async function savePrefs() {
  prefsSaving.value = true
  try {
    const r = await api.musicSettingsUpdate({
      default_platform: prefs.value.default_platform,
      default_quality: prefs.value.default_quality,
    })
    if (!r.ok) throw new Error(r.error || '保存失败')
    setMsg(`已保存偏好：默认 ${platLabel(prefs.value.default_platform)} · ${prefs.value.default_quality}`, 'ok')
    prefs.value = r
  } catch (e) {
    setMsg('保存偏好失败：' + e.message, 'err')
  } finally { prefsSaving.value = false }
}

// ===== 音源测试 =====
const keyword = ref('稻香')
const searchPlatform = ref('') // 空=跟随默认平台
const results = ref([])
const searching = ref(false)
const searchMsg = ref('')
async function doSearch() {
  if (!keyword.value.trim()) return
  searching.value = true
  searchMsg.value = ''
  try {
    const r = await api.musicSearch(keyword.value.trim(), searchPlatform.value)
    if (r.ok) {
      results.value = r.songs || []
      const plat = searchPlatform.value || prefs.value.default_platform || 'wy'
      searchMsg.value = `${platLabel(plat)} · 命中 ${r.count} 首`
    } else {
      results.value = []
      searchMsg.value = '搜索失败：' + (r.error || '未知错误')
    }
  } catch (e) {
    searchMsg.value = '搜索失败：' + e.message
  } finally {
    searching.value = false
  }
}

// ===== 音源配置（原自定义源管理）=====
const sources = ref([])
const srcSummary = ref({ total: 0, enabled: 0, loaded: 0 })
const selected = ref(new Set())
const srcLoading = ref(false)
const busy = ref(false)
const dialog = ref(null)
const form = ref({ code: '', fileName: '', url: '', visibility: 'public' })
const editId = ref('')

const PLATFORM_LABELS = { wy: '网易', tx: 'QQ', qs: 'QQ', kg: '酷狗', kw: '酷我', mg: '咪咕', sd: 'QQ' }
function platformLabel(k) { return PLATFORM_LABELS[k] || String(k || '').toUpperCase() }
function platformColor(k) {
  return ({
    wy: ['#fde8e8', '#c0392b'], kg: ['#e8f0fd', '#2b6cb0'], kw: ['#fef0e0', '#c05621'],
    tx: ['#e8f7ee', '#2f855a'], mg: ['#f3e8fd', '#6b46c1'], qs: ['#e8f7ee', '#2f855a'],
  })[k] || ['#eef1f5', '#4a5568']
}
function formatSize(bytes) {
  if (!bytes) return '0 KB'
  if (bytes < 1024) return bytes + ' B'
  if (bytes < 1024 * 1024) return (bytes / 1024).toFixed(1) + ' KB'
  return (bytes / 1024 / 1024).toFixed(1) + ' MB'
}

async function loadSources() {
  srcLoading.value = true
  try {
    const r = await api.musicSources()
    sources.value = r.sources || []
    srcSummary.value = r.summary || srcSummary.value
    const ids = new Set(sources.value.map((s) => s.id))
    selected.value = new Set([...selected.value].filter((id) => ids.has(id)))
  } catch (e) {
    setMsg('加载音源配置失败：' + e.message, 'err')
  } finally {
    srcLoading.value = false
  }
}
function toggleSelect(id) {
  const s = new Set(selected.value)
  s.has(id) ? s.delete(id) : s.add(id)
  selected.value = s
}
function toggleAll() {
  if (selected.value.size === sources.value.length) selected.value = new Set()
  else selected.value = new Set(sources.value.map((x) => x.id))
}
function openUpload() { form.value = { code: '', fileName: '', visibility: 'public' }; dialog.value = 'upload' }
function openUrl() { form.value = { url: '', visibility: 'public' }; dialog.value = 'url' }
async function openEdit(id) {
  busy.value = true
  try {
    const r = await api.musicSourceCode(id)
    editId.value = id
    form.value = { code: r.code || '', fileName: '', visibility: 'public' }
    dialog.value = 'edit'
  } catch (e) {
    setMsg('读取脚本失败：' + e.message, 'err')
  } finally { busy.value = false }
}
function closeDialog() { dialog.value = null }
async function onFileChange(e) {
  const file = e.target.files?.[0]
  if (!file) return
  if (file.size > 2 * 1024 * 1024) return setMsg('文件超过 2MB 上限', 'err')
  form.value.code = await file.text()
  if (!form.value.fileName) form.value.fileName = file.name
}
async function doValidate() {
  if (!form.value.code.trim()) return setMsg('请先选择或粘贴脚本内容', 'err')
  busy.value = true
  try {
    const r = await api.musicSourceValidate(form.value.code)
    setMsg(`校验通过：${r.name} ${r.version ? 'v' + r.version : ''} · ${(r.platforms || []).map(platformLabel).join('/')}`, 'ok')
  } catch (e) { setMsg('校验失败：' + e.message, 'err') } finally { busy.value = false }
}
async function submitUpload() {
  if (!form.value.code.trim()) return setMsg('请先选择或粘贴脚本内容', 'err')
  busy.value = true
  try {
    const r = await api.musicSourceUpload({ code: form.value.code, fileName: form.value.fileName || undefined, visibility: form.value.visibility })
    if (!r.ok) throw new Error(r.error || '上传失败')
    setMsg(`已添加：${r.source.name}`, 'ok'); closeDialog(); await loadSources()
  } catch (e) { setMsg('上传失败：' + e.message, 'err') } finally { busy.value = false }
}
async function submitUrl() {
  if (!form.value.url.trim()) return setMsg('请输入脚本 URL', 'err')
  busy.value = true
  try {
    const r = await api.musicSourceImportUrl({ url: form.value.url.trim(), visibility: form.value.visibility })
    if (!r.ok) throw new Error(r.error || '导入失败')
    setMsg(`已导入：${r.source.name}`, 'ok'); closeDialog(); await loadSources()
  } catch (e) { setMsg('导入失败：' + e.message, 'err') } finally { busy.value = false }
}
async function submitEdit() {
  if (!form.value.code.trim()) return setMsg('脚本内容为空', 'err')
  busy.value = true
  try {
    const r = await api.musicSourceUpdate({ id: editId.value, code: form.value.code })
    if (!r.ok) throw new Error(r.error || '保存失败')
    setMsg(`已保存：${r.source.name}`, 'ok'); closeDialog(); await loadSources()
  } catch (e) { setMsg('保存失败：' + e.message, 'err') } finally { busy.value = false }
}
async function batch(action) {
  if (selected.value.size === 0) return setMsg('请先选择源', 'err')
  const label = { enable: '启用', disable: '禁用', delete: '删除' }[action]
  if (action === 'delete' && !confirm(`确定删除选中的 ${selected.value.size} 个源？此操作不可撤销。`)) return
  busy.value = true
  try {
    const r = await api.musicSourceBatch({ ids: [...selected.value], action })
    if (!r.ok) throw new Error(r.error || '操作失败')
    setMsg(`已${label} ${selected.value.size} 个源`, 'ok'); selected.value = new Set(); await loadSources()
  } catch (e) { setMsg('操作失败：' + e.message, 'err') } finally { busy.value = false }
}
async function removeOne(id, name) {
  if (!confirm(`确定删除「${name}」？`)) return
  busy.value = true
  try {
    await api.musicSourceDelete({ id })
    setMsg(`已删除：${name}`, 'ok'); await loadSources()
  } catch (e) { setMsg('删除失败：' + e.message, 'err') } finally { busy.value = false }
}

onMounted(async () => {
  await Promise.all([loadCalls(), loadSources(), loadSettings()])
  try {
    const st = await api.musicStatus()
    status.value = st
  } catch (e) { /* 概览失败不影响主功能 */ }
  try {
    const sm = await api.musicStreams()
    streams.value = sm.streams || []
  } catch (e) { /* ignore */ }
})
</script>

<template>
  <div>
    <!-- 顶部概览：5 张卡 -->
    <div class="cards overview">
      <div class="card stat">
        <div class="lab">♫ 音源服务</div>
        <div class="val" :style="{ color: status.online ? 'var(--up)' : 'var(--err)' }">
          {{ status.online ? '在线' : (status.configured ? '离线' : '未配置') }}
        </div>
        <div class="foot">启动 music-source 服务</div>
      </div>
      <div class="card stat">
        <div class="lab">⚒ 音乐工具</div>
        <div class="val" :style="{ color: status.tool_enabled ? 'var(--up)' : 'var(--warn)' }" style="font-size:23px">
          {{ status.tool_enabled ? '已启用' : '未启用' }}
        </div>
        <div class="foot">music_play function_call</div>
      </div>
      <div class="card stat">
        <div class="lab">🎵 今日点歌</div>
        <div class="val">{{ stats.today || 0 }}<small>次</small></div>
        <div class="foot">成功 {{ stats.today_ok || 0 }} · 失败 {{ stats.today_fail || 0 }}</div>
      </div>
      <div class="card stat">
        <div class="lab">✓ 成功率</div>
        <div class="val" :style="{ color: (stats.success_rate || 0) >= 0.8 ? 'var(--up)' : 'var(--warn)' }">
          {{ Math.round((stats.success_rate || 0) * 100) }}<small>%</small>
        </div>
        <div class="foot">今日按服务端链路判定</div>
      </div>
      <div class="card stat">
        <div class="lab">▦ 音源配置</div>
        <div class="val">{{ srcSummary.enabled || 0 }}<small>/{{ srcSummary.total || 0 }}</small></div>
        <div class="foot">已启用 / 总数</div>
      </div>
    </div>

    <div v-if="msg" class="toast" :class="msgType">{{ msg }}</div>

    <!-- 试听播放器：放在标签页之外，切换 tab 时不会被销毁 -->
    <audio ref="audioEl" style="display:none" controls />

    <!-- 标签页 -->
    <div class="tabs">
      <div v-for="t in tabs" :key="t.key" class="tab" :class="{ active: tab === t.key }" @click="tab = t.key">
        {{ t.label }} <span v-if="t.hint" class="tab-new">{{ t.hint }}</span>
      </div>
    </div>

    <!-- ① 调用日志 -->
    <div v-if="tab === 'calls'" class="card panel">
      <div class="head-row">
        <div>
          <h2 style="margin:0">音乐工具调用日志 <span class="tag">服务端链路判定</span></h2>
          <div class="sub" style="margin-top:4px">记录每次 music_play 调用：谁点了什么、播了哪首、成功还是失败。日志单独存储，不影响对话记录。</div>
        </div>
        <button class="btn danger" @click="clearCalls">清空日志</button>
      </div>

      <div class="mini-stats">
        <div class="ms brand"><div class="k">今日调用</div><div class="v">{{ stats.today || 0 }}</div></div>
        <div class="ms ok"><div class="k">成功</div><div class="v">{{ stats.today_ok || 0 }}</div></div>
        <div class="ms bad"><div class="k">失败</div><div class="v">{{ stats.today_fail || 0 }}</div></div>
        <div class="ms"><div class="k">热门歌曲</div><div class="v hot">
          <span v-if="(stats.hot_songs || []).length">{{ stats.hot_songs.slice(0,3).map(s => s.song).join(' · ') }}</span>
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

    <!-- ② 音源测试 -->
    <div v-if="tab === 'test'" class="grid2">
      <div class="card panel">
        <h2>音源搜索测试 <span class="tag">实时</span></h2>
        <div class="filters">
          <select v-model="searchPlatform" class="input plat-select">
            <option value="">全部平台（跟随默认）</option>
            <option v-for="p in prefs.platforms" :key="p.key" :value="p.key">{{ p.label }}</option>
          </select>
          <input v-model="keyword" class="input grow" placeholder="输入歌名或歌手" @keyup.enter="doSearch" />
          <button class="btn primary" :disabled="searching" @click="doSearch">{{ searching ? '搜索中…' : '搜索' }}</button>
        </div>
        <div v-if="searchMsg" class="hint">{{ searchMsg }}</div>
        <div v-if="results.length" class="song-list">
          <div v-for="s in results" :key="s.info_key || s.id" class="song-row" :class="{ 'is-playing': previewLoading === (s.info_key || s.id) }">
            <span class="nm">{{ s.name }}</span><span class="singer">{{ s.singer }}</span><span class="pill">{{ platLabel(s.platform || s.source) }}</span>
            <button class="detail-btn preview-btn" :disabled="!!previewLoading" @click="preview(s)">
              {{ previewLoading === (s.info_key || s.id) ? '试听中…' : '▶ 试听' }}
            </button>
          </div>
        </div>
        <div v-else class="empty" style="padding:18px"><span class="sub">搜一首歌，验证音源链路是否正常</span></div>
      </div>
      <div class="card panel">
        <h2>当前播放会话 <span class="tag">可直接试听</span></h2>
        <div v-if="cleanStreams.length === 0" class="empty" style="padding:18px"><span class="sub">设备点歌或试听后，会在这里出现拉流会话</span></div>
        <div v-else>
          <div v-for="p in cleanStreams" :key="p.id" class="stream-row">
            <div>
              <b>{{ p.name }}</b> <span class="sub">- {{ p.singer }}</span>
              <button class="detail-btn preview-btn" :disabled="!!previewLoading" @click="preview({ stream_id: p.id, quality: p.quality })">
                {{ previewLoading === p.id ? '试听中…' : '▶ 试听' }}
              </button>
            </div>
            <div class="sub">{{ platLabel(p.source) }} · {{ p.quality || '默认音质' }} · 命中 {{ p.hits }} 次</div>
            <code class="stream-url">/api/stream/{{ p.id }}</code>
          </div>
        </div>
      </div>
    </div>

    <!-- ③ 音源配置 -->
    <div v-if="tab === 'sources'">
      <!-- 偏好设置：默认平台 / 默认音质 -->
      <div class="card panel prefs-card">
        <div class="src-head">
          <div>
            <h2 style="margin:0">默认偏好 <span class="tag">点歌与测试均生效</span></h2>
            <div class="sub" style="margin-top:4px">设置默认搜索平台与音质，设备点歌和音源测试都会按此执行</div>
          </div>
          <button class="btn primary" :disabled="prefsSaving" @click="savePrefs">{{ prefsSaving ? '保存中…' : '保存设置' }}</button>
        </div>
        <div class="prefs-row">
          <label class="pref-item">
            <span class="pref-lab">默认平台</span>
            <select v-model="prefs.default_platform" class="input">
              <option v-for="p in prefs.platforms" :key="p.key" :value="p.key">{{ p.label }}（{{ p.key }}）</option>
            </select>
          </label>
          <label class="pref-item">
            <span class="pref-lab">默认音质</span>
            <select v-model="prefs.default_quality" class="input">
              <option v-for="q in prefs.qualities" :key="q" :value="q">{{ q }}</option>
            </select>
          </label>
        </div>
        <div class="hint">部分平台需要先在下方启用支持该平台的音源脚本；所选音质以音源实际支持为准，不支持时会自动降级。</div>
      </div>

      <div class="card panel" style="margin-top:14px">
      <div class="src-head">
        <div>
          <h2 style="margin:0">自定义源管理 <span class="tag">可热更新 · 无需重启</span></h2>
          <div class="sub" style="margin-top:4px">管理和配置第三方音乐源脚本（LX Music 格式）</div>
        </div>
        <div class="head-badge">公开</div>
      </div>

      <div class="import-row">
        <button class="btn-import green" @click="openUpload"><span>⬆</span> 上传脚本文件</button>
        <button class="btn-import blue" @click="openUrl"><span>🔗</span> 从 URL 导入</button>
      </div>

      <div class="batch-bar">
        <label class="sel-count">
          <input type="checkbox" :checked="sources.length > 0 && selected.size === sources.length" @change="toggleAll" />
          已选 {{ selected.size }} 项
        </label>
        <div class="batch-actions">
          <button class="btn-mini" :disabled="selected.size === 0 || busy" @click="batch('enable')">✓ 批量启用</button>
          <button class="btn-mini warn" :disabled="selected.size === 0 || busy" @click="batch('disable')">⊘ 批量禁用</button>
          <button class="btn-mini danger" :disabled="selected.size === 0 || busy" @click="batch('delete')">🗑 批量删除</button>
          <button class="btn-mini ghost" :disabled="selected.size === 0" @click="selected = new Set()">✕ 取消选择</button>
        </div>
      </div>

      <div v-if="srcLoading" class="empty" style="padding:30px">加载中…</div>
      <div v-else-if="sources.length === 0" class="empty" style="padding:36px">
        <div style="font-size:26px;opacity:.4">▦</div>
        <div class="sub" style="margin-top:8px">还没有自定义源，点击上方按钮上传脚本或从 URL 导入</div>
      </div>
      <div v-else class="src-list">
        <div v-for="s in sources" :key="s.id" class="src-card" :class="{ off: !s.enabled }">
          <input type="checkbox" :checked="selected.has(s.id)" @change="toggleSelect(s.id)" class="src-check" />
          <div class="src-main">
            <div class="src-title">
              <span class="src-icon">▣</span><b>{{ s.name }}</b>
              <span v-if="s.visibility === 'public'" class="chip-public">公开</span>
              <span class="src-status" :class="s.enabled ? (s.status === 'ok' ? 'on' : 'err') : 'off'">
                {{ !s.enabled ? '已禁用' : (s.status === 'ok' ? '正常' : '异常') }}
              </span>
            </div>
            <div class="src-meta">
              <span>◷ {{ s.author || '未知作者' }}</span>
              <span>▤ {{ formatSize(s.size) }}</span>
              <span v-if="s.version">v{{ s.version }}</span>
              <span class="src-origin">{{ s.origin === 'url' ? 'URL 导入' : '本地上传' }}</span>
              <span v-if="s.lastError" class="src-err" :title="s.lastError">上次解析失败</span>
            </div>
            <div class="src-platforms">
              <span v-for="p in s.platforms" :key="p" class="plat" :style="{ background: platformColor(p)[0], color: platformColor(p)[1] }">{{ platformLabel(p) }}</span>
              <span v-if="!s.platforms.length" class="sub">未声明平台</span>
            </div>
          </div>
          <div class="src-ops">
            <button class="ic-btn" title="编辑脚本" :disabled="busy" @click="openEdit(s.id)">✎</button>
            <button class="ic-btn del" title="删除" :disabled="busy" @click="removeOne(s.id, s.name)">🗑</button>
          </div>
        </div>
      </div>

      <div class="note" style="margin-top:16px">
        <b>脚本格式</b>：支持 LX Music 自定义源脚本（含 <code>@name/@version/@author</code> 注释头与 <code>globalThis.lx</code> 初始化）。
        解析顺序为「外部源 → 自定义源 → 网易官方」，任一成功即返回播放直链。Key 等敏感信息随脚本保存在服务端，不会下发到浏览器。
      </div>
      </div>
    </div>

    <!-- ④ 链路说明 -->
    <div v-if="tab === 'about'" class="card panel">
      <h2>链路与固件说明</h2>
      <div class="note">
        <b>当前链路</b>：你说「播放稻香」→ LLM 调用 <code>music_play</code> 工具 → 音源服务搜索并解析直链 →
        后台缓存直链、下发 <code>/api/stream/{id}</code> 给设备 → 设备从后台拉流播放。<br /><br />
        <b>设备侧要求</b>：ESP32 需烧录支持 <code>play_url</code> 的音乐固件（xiaozhi-esp32-music-player），
        建议 PSRAM ≥ 8MB。M1/M2 阶段用现有官方固件即可，M3 播放才需要重烧。<br /><br />
        <b>启动音源服务</b>：<code>cd music-source && node server.mjs</code>（或双击「启动音源服务.bat」），端口 8010。<br /><br />
        <b>调用日志</b>：每次点歌单独记录到 <code>data/music_calls.jsonl</code>，与对话历史分离，可独立清空。
      </div>
    </div>

    <!-- 弹窗 -->
    <div v-if="dialog" class="modal-mask" @click.self="closeDialog">
      <div class="modal">
        <div class="modal-head">
          <h3>{{ dialog === 'upload' ? '上传脚本文件' : (dialog === 'url' ? '从 URL 导入' : '编辑脚本') }}</h3>
          <button class="modal-close" @click="closeDialog">✕</button>
        </div>
        <div class="modal-body">
          <template v-if="dialog === 'upload'">
            <div class="field">
              <label>选择 .js 脚本文件</label>
              <input type="file" accept=".js,text/javascript,application/javascript" @change="onFileChange" />
            </div>
            <div class="field">
              <label>或直接粘贴脚本文本</label>
              <textarea v-model="form.code" rows="11" placeholder="粘贴 LX 音源脚本内容…"></textarea>
            </div>
            <div class="field">
              <label>可见性</label>
              <select v-model="form.visibility"><option value="public">公开</option><option value="private">私有</option></select>
            </div>
          </template>
          <template v-else-if="dialog === 'url'">
            <div class="field">
              <label>脚本 URL（http/https）</label>
              <input v-model="form.url" class="input" placeholder="https://example.com/source.js" />
            </div>
            <div class="field">
              <label>可见性</label>
              <select v-model="form.visibility"><option value="public">公开</option><option value="private">私有</option></select>
            </div>
            <div class="note">服务端会下载该 URL 的脚本文本并解析元信息，URL 需返回纯 JS 脚本内容。</div>
          </template>
          <template v-else>
            <div class="field"><label>脚本文本</label><textarea v-model="form.code" rows="14"></textarea></div>
          </template>
        </div>
        <div class="modal-foot">
          <button v-if="dialog === 'upload'" class="btn-mini" :disabled="busy" @click="doValidate">校验脚本</button>
          <span class="spacer"></span>
          <button class="btn-mini ghost" @click="closeDialog">取消</button>
          <button v-if="dialog === 'upload'" class="btn-mini primary" :disabled="busy" @click="submitUpload">确认上传</button>
          <button v-else-if="dialog === 'url'" class="btn-mini primary" :disabled="busy" @click="submitUrl">确认导入</button>
          <button v-else class="btn-mini primary" :disabled="busy" @click="submitEdit">保存修改</button>
        </div>
      </div>
    </div>
  </div>
</template>

<style scoped>
/* 概览微调 */
.overview .val { font-size: 25px; }
.tabs { display: flex; gap: 4px; border-bottom: 1px solid var(--line); margin-bottom: 16px; flex-wrap: wrap; }
.tab { padding: 9px 15px; font-size: 13.5px; color: var(--muted); cursor: pointer; border-bottom: 2px solid transparent; font-weight: 600; }
.tab:hover { color: var(--ink); }
.tab.active { color: var(--brand); border-bottom-color: var(--brand); }
.tab-new { font-size: 9px; background: #fee2e2; color: #dc2626; padding: 1px 5px; border-radius: 5px; font-weight: 700; }
.head-row { display: flex; justify-content: space-between; align-items: flex-start; gap: 12px; margin-bottom: 14px; }
.tag { font-size: 10px; font-weight: 600; color: var(--brand); background: var(--brand-soft); padding: 2px 7px; border-radius: 5px; }
.sub { font-size: 11.5px; color: var(--muted); }
.muted { color: var(--muted); }
.btn { border: 1px solid var(--line); background: #fff; color: var(--ink); border-radius: 8px; padding: 8px 13px; font-size: 12.5px; font-weight: 600; cursor: pointer; }
.btn:hover { border-color: var(--brand); color: var(--brand); }
.btn.primary { background: var(--brand); color: #fff; border-color: var(--brand); }
.btn.danger { color: var(--err); border-color: #fecaca; }
.toast { padding: 10px 14px; border-radius: 9px; margin-bottom: 14px; font-size: 13px; }
.toast.ok { background: #e7f8f1; color: var(--up); }
.toast.err { background: #fde8e8; color: var(--err); }
.toast.info { background: var(--brand-soft); color: var(--brand); }

/* 调用日志 */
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
.plat-select { min-width: 170px; flex: 0 0 auto; }
.prefs-card .src-head { align-items: center; }
.prefs-row { display: flex; gap: 18px; flex-wrap: wrap; margin: 16px 0 10px; }
.pref-item { display: flex; flex-direction: column; gap: 6px; min-width: 190px; }
.pref-item select { width: 100%; }
.pref-lab { font-size: 12px; font-weight: 600; color: var(--muted); }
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
.note { background: #f8fafc; border: 1px solid var(--line); border-radius: 9px; padding: 12px 14px; font-size: 12px; color: #475569; line-height: 1.7; }
code { background: #f1f5f9; border-radius: 4px; padding: 1px 5px; font-size: 11.5px; color: #334155; }

/* 音源测试 */
.song-list { max-height: 260px; overflow-y: auto; }
.song-row { display: flex; align-items: center; gap: 9px; padding: 8px 0; border-bottom: 1px solid #f1f3f7; font-size: 12.5px; }
.song-row:last-child { border-bottom: 0; }
.song-row .nm { font-weight: 600; flex: 1; }
.song-row.is-playing { background: var(--brand-soft, #eef4ff); border-radius: 6px; }
.preview-btn { flex: 0 0 auto; margin-left: 8px; border: 1px solid #d6e4ff; background: var(--brand-soft, #eef4ff); border-radius: 6px; padding: 2px 9px; }
.preview-btn:hover:not(:disabled) { background: #dbe9ff; }
.preview-btn:disabled { opacity: .5; cursor: default; }
.stream-row { padding: 9px 0; border-bottom: 1px solid #f1f3f7; font-size: 12.5px; }
.stream-row:last-child { border-bottom: 0; }
.stream-url { display: inline-block; margin-top: 5px; color: var(--brand); }
.grid2 { display: grid; grid-template-columns: 1fr 1fr; gap: 16px; }
@media (max-width: 900px) { .grid2 { grid-template-columns: 1fr; } }

/* 音源配置 */
.src-head { display: flex; justify-content: space-between; align-items: flex-start; margin-bottom: 16px; }
.head-badge { font-size: 11px; color: var(--brand); background: var(--brand-soft); padding: 4px 12px; border-radius: 8px; font-weight: 600; }
.import-row { display: grid; grid-template-columns: 1fr 1fr; gap: 12px; margin-bottom: 16px; }
.btn-import { display: flex; align-items: center; justify-content: center; gap: 9px; padding: 15px; border-radius: 10px; font-size: 14px; font-weight: 600; cursor: pointer; border: 1px solid transparent; }
.btn-import span { font-size: 16px; }
.btn-import.green { background: #e7f8f1; color: var(--up); border-color: #c6ecdc; }
.btn-import.blue { background: var(--brand-soft); color: var(--brand); border-color: #d6e4ff; }
.batch-bar { display: flex; align-items: center; justify-content: space-between; flex-wrap: wrap; gap: 10px; background: #faf5ff; border: 1px solid #ede4ff; border-radius: 10px; padding: 10px 14px; margin-bottom: 14px; }
.sel-count { display: flex; align-items: center; gap: 7px; font-size: 12.5px; color: #7c3aed; font-weight: 600; cursor: pointer; }
.batch-actions { display: flex; gap: 7px; flex-wrap: wrap; }
.btn-mini { border: 1px solid var(--line); background: #fff; color: var(--ink); border-radius: 7px; padding: 6px 11px; font-size: 12px; cursor: pointer; font-weight: 600; }
.btn-mini:disabled { opacity: .45; cursor: not-allowed; }
.btn-mini.warn { color: var(--warn); border-color: #f5d9a8; }
.btn-mini.danger { color: #fff; background: #ef4444; border-color: #ef4444; }
.btn-mini.ghost { color: var(--muted); }
.btn-mini.primary { background: var(--brand); color: #fff; border-color: var(--brand); }
.src-list { display: flex; flex-direction: column; gap: 10px; }
.src-card { display: flex; align-items: flex-start; gap: 12px; padding: 15px; border: 1px solid var(--line); border-radius: 10px; background: #fff; }
.src-card.off { opacity: .68; background: #fafbfc; }
.src-check { margin-top: 4px; width: 16px; height: 16px; cursor: pointer; accent-color: #7c3aed; }
.src-main { flex: 1; min-width: 0; }
.src-title { display: flex; align-items: center; gap: 8px; flex-wrap: wrap; }
.src-title b { font-size: 14px; }
.src-icon { color: var(--up); font-size: 15px; }
.chip-public { font-size: 10px; color: var(--brand); background: var(--brand-soft); padding: 1px 7px; border-radius: 5px; font-weight: 600; }
.src-status { font-size: 11px; padding: 1px 8px; border-radius: 10px; font-weight: 600; }
.src-status.on { color: var(--up); background: #e7f8f1; }
.src-status.off { color: #9ca3af; background: #f1f3f7; }
.src-status.err { color: var(--err); background: #fde8e8; }
.src-meta { display: flex; gap: 14px; flex-wrap: wrap; margin-top: 8px; font-size: 11.5px; color: var(--muted); }
.src-origin { color: #9ca3af; }
.src-err { color: var(--err); }
.src-platforms { display: flex; gap: 6px; flex-wrap: wrap; margin-top: 9px; }
.plat { font-size: 11px; padding: 2px 9px; border-radius: 5px; font-weight: 600; }
.src-ops { display: flex; gap: 6px; }
.ic-btn { border: 1px solid var(--line); background: #fff; border-radius: 7px; width: 30px; height: 30px; cursor: pointer; color: var(--muted); font-size: 13px; }
.ic-btn.del:hover { color: var(--err); border-color: var(--err); }

/* 弹窗 */
.modal-mask { position: fixed; inset: 0; background: rgba(16,24,40,.45); display: flex; align-items: center; justify-content: center; z-index: 100; padding: 20px; }
.modal { background: #fff; border-radius: 14px; width: 100%; max-width: 640px; box-shadow: 0 20px 60px rgba(0,0,0,.25); overflow: hidden; }
.modal-head { display: flex; align-items: center; justify-content: space-between; padding: 18px 22px; border-bottom: 1px solid var(--line); }
.modal-head h3 { margin: 0; font-size: 16px; }
.modal-close { border: 0; background: none; font-size: 16px; cursor: pointer; color: var(--muted); }
.modal-body { padding: 20px 22px; max-height: 65vh; overflow-y: auto; }
.modal-foot { display: flex; align-items: center; gap: 8px; padding: 14px 22px; border-top: 1px solid var(--line); }
.spacer { flex: 1; }
.field { margin-bottom: 16px; }
.field label { display: block; font-size: 12.5px; color: var(--muted); margin-bottom: 7px; font-weight: 600; }
.field input[type=file], .field textarea, .field select, .field .input { width: 100%; border: 1px solid var(--line); border-radius: 8px; padding: 9px 11px; font-size: 13px; background: #fff; color: var(--ink); font-family: inherit; }
.field textarea { font-family: ui-monospace, Menlo, Consolas, monospace; font-size: 12px; resize: vertical; line-height: 1.5; }
</style>
