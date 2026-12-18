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

// ===== 标签页（歌曲调用日志已并入「系统日志」）=====
const tab = ref('test')
const tabs = [
  { key: 'test', label: '音源测试' },
  { key: 'sources', label: '音源配置' },
]

// ===== 试听 =====
const previewLoading = ref('')
const audioUrl = ref('')
const audioEl = ref(null)
const msg = ref('')
const msgType = ref('')

function setMsg(text, type = 'info') {
  msg.value = text
  msgType.value = type
  if (text) setTimeout(() => { if (msg.value === text) msg.value = '' }, 5000)
}

// ===== 概览统计 =====
async function loadStats() {
  try {
    const st = await api.musicCallsStats()
    if (st) stats.value = st
  } catch (e) { /* 统计失败不影响主功能 */ }
}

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
    const ids = new Set(selectableSources.value.map((s) => s.id))
    selected.value = new Set([...selected.value].filter((id) => ids.has(id)))
  } catch (e) {
    setMsg('加载音源配置失败：' + e.message, 'err')
  } finally {
    srcLoading.value = false
  }
}
// 内置音源只读展示，不可勾选/编辑/删除
const selectableSources = computed(() => sources.value.filter((s) => !s.builtin))
function toggleSelect(id) {
  if (!selectableSources.value.some((s) => s.id === id)) return
  const s = new Set(selected.value)
  s.has(id) ? s.delete(id) : s.add(id)
  selected.value = s
}
function toggleAll() {
  const list = selectableSources.value
  if (list.length > 0 && selected.value.size === list.length) selected.value = new Set()
  else selected.value = new Set(list.map((x) => x.id))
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
  await Promise.all([loadStats(), loadSources(), loadSettings()])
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

    <!-- ① 音源测试 -->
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
          <input type="checkbox" :checked="selectableSources.length > 0 && selected.size === selectableSources.length" @change="toggleAll" />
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
        <div v-for="s in sources" :key="s.id" class="src-card" :class="{ off: !s.enabled, builtin: s.builtin }">
          <input v-if="!s.builtin" type="checkbox" :checked="selected.has(s.id)" @change="toggleSelect(s.id)" class="src-check" />
          <span v-else class="src-lock" title="系统内置音源">🔒</span>
          <div class="src-main">
            <div class="src-title">
              <span class="src-icon">▣</span><b>{{ s.name }}</b>
              <span v-if="s.builtin" class="chip-builtin">内置</span>
              <span v-if="!s.builtin && s.visibility === 'public'" class="chip-public">公开</span>
              <span class="src-status" :class="s.enabled ? (s.status === 'ok' ? 'on' : 'err') : 'off'">
                {{ !s.enabled ? '已禁用' : (s.status === 'ok' ? '正常' : '异常') }}
              </span>
            </div>
            <div class="src-meta">
              <span>◷ {{ s.author || '未知作者' }}</span>
              <span v-if="!s.builtin">▤ {{ formatSize(s.size) }}</span>
              <span v-if="s.version">v{{ s.version }}</span>
              <span class="src-origin">{{ s.builtin ? '系统内置' : (s.origin === 'url' ? 'URL 导入' : '本地上传') }}</span>
              <span v-if="s.lastError" class="src-err" :title="s.lastError">上次解析失败</span>
            </div>
            <div class="src-platforms">
              <span v-for="p in s.platforms" :key="p" class="plat" :style="{ background: platformColor(p)[0], color: platformColor(p)[1] }">{{ platformLabel(p) }}</span>
              <span v-if="!s.platforms.length" class="sub">未声明平台</span>
            </div>
          </div>
          <div class="src-ops" v-if="!s.builtin">
            <button class="ic-btn" title="编辑脚本" :disabled="busy" @click="openEdit(s.id)">✎</button>
            <button class="ic-btn del" title="删除" :disabled="busy" @click="removeOne(s.id, s.name)">🗑</button>
          </div>
          <span v-else class="sub">只读</span>
        </div>
      </div>

      <div class="note" style="margin-top:16px">
        <b>脚本格式</b>：支持 LX Music 自定义源脚本（含 <code>@name/@version/@author</code> 注释头与 <code>globalThis.lx</code> 初始化）。
        解析顺序为「外部源 → 自定义源 → 网易官方」，任一成功即返回播放直链。Key 等敏感信息随脚本保存在服务端，不会下发到浏览器。
      </div>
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
.src-lock { margin-top: 2px; width: 16px; flex: 0 0 16px; text-align: center; font-size: 12px; opacity: .7; cursor: default; }
.src-card.builtin { background: #f7fbff; border-color: #cfe3ff; }
.chip-builtin { font-size: 10px; color: #0b63c5; background: #e0efff; padding: 1px 7px; border-radius: 5px; font-weight: 600; }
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
