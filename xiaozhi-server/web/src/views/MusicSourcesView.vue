<script setup>
import { ref, computed, onMounted } from 'vue'
import { api } from '../api'

const sources = ref([])
const summary = ref({ total: 0, enabled: 0, loaded: 0 })
const selected = ref(new Set())
const loading = ref(false)
const msg = ref('')
const msgType = ref('')

// 弹窗状态：upload / url / edit / null
const dialog = ref(null)
const form = ref({ code: '', fileName: '', url: '', visibility: 'public' })
const editId = ref('')
const busy = ref(false)

const PLATFORM_LABELS = {
  wy: '网易', tx: 'QQ', qs: 'QQ', kg: '酷狗', kw: '酷我', mg: '咪咕', sd: 'QQ',
}
function platformLabel(k) {
  return PLATFORM_LABELS[k] || String(k || '').toUpperCase()
}
// 平台标签配色
function platformColor(k) {
  const map = {
    wy: ['#fde8e8', '#c0392b'], kg: ['#e8f0fd', '#2b6cb0'], kw: ['#fef0e0', '#c05621'],
    tx: ['#e8f7ee', '#2f855a'], mg: ['#f3e8fd', '#6b46c1'], qs: ['#e8f7ee', '#2f855a'],
  }
  return map[k] || ['#eef1f5', '#4a5568']
}

function setMsg(text, type = 'info') {
  msg.value = text
  msgType.value = type
  if (text) setTimeout(() => { if (msg.value === text) msg.value = '' }, 5000)
}

async function load() {
  loading.value = true
  try {
    const r = await api.musicSources()
    sources.value = r.sources || []
    summary.value = r.summary || summary.value
    // 清理已不存在的选中项
    const ids = new Set(sources.value.map((s) => s.id))
    selected.value = new Set([...selected.value].filter((id) => ids.has(id)))
  } catch (e) {
    setMsg('加载失败：' + e.message, 'err')
  } finally {
    loading.value = false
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

function openUpload() {
  form.value = { code: '', fileName: '', visibility: 'public' }
  dialog.value = 'upload'
}
function openUrl() {
  form.value = { url: '', visibility: 'public' }
  dialog.value = 'url'
}
async function openEdit(id) {
  busy.value = true
  try {
    const r = await api.musicSourceCode(id)
    editId.value = id
    form.value = { code: r.code || '', fileName: '', visibility: 'public' }
    dialog.value = 'edit'
  } catch (e) {
    setMsg('读取脚本失败：' + e.message, 'err')
  } finally {
    busy.value = false
  }
}
function closeDialog() {
  dialog.value = null
}

// 文件选择：读取为文本
async function onFileChange(e) {
  const file = e.target.files?.[0]
  if (!file) return
  if (file.size > 2 * 1024 * 1024) {
    setMsg('文件超过 2MB 上限', 'err')
    return
  }
  form.value.code = await file.text()
  if (!form.value.fileName) form.value.fileName = file.name
}

async function doValidate() {
  if (!form.value.code.trim()) return setMsg('请先选择或粘贴脚本内容', 'err')
  busy.value = true
  try {
    const r = await api.musicSourceValidate(form.value.code)
    setMsg(`校验通过：${r.name} ${r.version ? 'v' + r.version : ''} · ${(r.platforms || []).map(platformLabel).join('/')}`, 'ok')
  } catch (e) {
    setMsg('校验失败：' + e.message, 'err')
  } finally {
    busy.value = false
  }
}

async function submitUpload() {
  if (!form.value.code.trim()) return setMsg('请先选择或粘贴脚本内容', 'err')
  busy.value = true
  try {
    const r = await api.musicSourceUpload({
      code: form.value.code,
      fileName: form.value.fileName || undefined,
      visibility: form.value.visibility,
    })
    if (!r.ok) throw new Error(r.error || '上传失败')
    setMsg(`已添加：${r.source.name}`, 'ok')
    closeDialog()
    await load()
  } catch (e) {
    setMsg('上传失败：' + e.message, 'err')
  } finally {
    busy.value = false
  }
}

async function submitUrl() {
  if (!form.value.url.trim()) return setMsg('请输入脚本 URL', 'err')
  busy.value = true
  try {
    const r = await api.musicSourceImportUrl({ url: form.value.url.trim(), visibility: form.value.visibility })
    if (!r.ok) throw new Error(r.error || '导入失败')
    setMsg(`已导入：${r.source.name}`, 'ok')
    closeDialog()
    await load()
  } catch (e) {
    setMsg('导入失败：' + e.message, 'err')
  } finally {
    busy.value = false
  }
}

async function submitEdit() {
  if (!form.value.code.trim()) return setMsg('脚本内容为空', 'err')
  busy.value = true
  try {
    const r = await api.musicSourceUpdate({ id: editId.value, code: form.value.code })
    if (!r.ok) throw new Error(r.error || '保存失败')
    setMsg(`已保存：${r.source.name}`, 'ok')
    closeDialog()
    await load()
  } catch (e) {
    setMsg('保存失败：' + e.message, 'err')
  } finally {
    busy.value = false
  }
}

async function batch(action) {
  if (selected.value.size === 0) return setMsg('请先选择源', 'err')
  const label = { enable: '启用', disable: '禁用', delete: '删除' }[action]
  if (action === 'delete' && !confirm(`确定删除选中的 ${selected.value.size} 个源？此操作不可撤销。`)) return
  busy.value = true
  try {
    const r = await api.musicSourceBatch({ ids: [...selected.value], action })
    if (!r.ok) throw new Error(r.error || '操作失败')
    setMsg(`已${label} ${selected.value.size} 个源`, 'ok')
    selected.value = new Set()
    await load()
  } catch (e) {
    setMsg('操作失败：' + e.message, 'err')
  } finally {
    busy.value = false
  }
}

async function removeOne(id, name) {
  if (!confirm(`确定删除「${name}」？`)) return
  busy.value = true
  try {
    await api.musicSourceDelete({ id })
    setMsg(`已删除：${name}`, 'ok')
    await load()
  } catch (e) {
    setMsg('删除失败：' + e.message, 'err')
  } finally {
    busy.value = false
  }
}

function formatSize(bytes) {
  if (!bytes) return '0 KB'
  if (bytes < 1024) return bytes + ' B'
  if (bytes < 1024 * 1024) return (bytes / 1024).toFixed(1) + ' KB'
  return (bytes / 1024 / 1024).toFixed(1) + ' MB'
}

onMounted(load)
</script>

<template>
  <div>
    <div class="cards">
      <div class="card stat">
        <div class="lab">▦ 自定义源总数</div>
        <div class="val">{{ summary.total || 0 }}<small>个</small></div>
        <div class="foot">后台上传 / URL 导入的音源脚本</div>
      </div>
      <div class="card stat">
        <div class="lab">✓ 已启用</div>
        <div class="val" style="color:var(--up)">{{ summary.enabled || 0 }}<small>个</small></div>
        <div class="foot">参与点歌直链解析</div>
      </div>
      <div class="card stat">
        <div class="lab">⚡ 已加载</div>
        <div class="val">{{ summary.loaded || 0 }}<small>个</small></div>
        <div class="foot">运行时已初始化的源实例</div>
      </div>
      <div class="card stat">
        <div class="lab">ⓘ 解析顺序</div>
        <div class="val" style="font-size:15px;line-height:1.9">外部源 → 自定义源 → 网易</div>
        <div class="foot">任一环节成功即返回播放直链</div>
      </div>
    </div>

    <div v-if="msg" class="toast" :class="msgType">{{ msg }}</div>

    <div class="card panel">
      <div class="src-head">
        <div>
          <h2 style="margin:0">自定义源管理 <span class="tag">可热更新 · 无需重启</span></h2>
          <div class="sub" style="margin-top:4px">管理和配置第三方音乐源脚本（LX Music 格式）</div>
        </div>
        <div class="head-badge">公开</div>
      </div>

      <div class="import-row">
        <button class="btn-import green" @click="openUpload">
          <span>⬆</span> 上传脚本文件
        </button>
        <button class="btn-import blue" @click="openUrl">
          <span>🔗</span> 从 URL 导入
        </button>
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

      <div v-if="loading" class="empty" style="padding:30px">加载中…</div>
      <div v-else-if="sources.length === 0" class="empty" style="padding:36px">
        <div style="font-size:26px;opacity:.4">▦</div>
        <div class="sub" style="margin-top:8px">还没有自定义源，点击上方按钮上传脚本或从 URL 导入</div>
      </div>
      <div v-else class="src-list">
        <div v-for="s in sources" :key="s.id" class="src-card" :class="{ off: !s.enabled }">
          <input type="checkbox" :checked="selected.has(s.id)" @change="toggleSelect(s.id)" class="src-check" />
          <div class="src-main">
            <div class="src-title">
              <span class="src-icon">▣</span>
              <b>{{ s.name }}</b>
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
              <span
                v-for="p in s.platforms" :key="p"
                class="plat"
                :style="{ background: platformColor(p)[0], color: platformColor(p)[1] }"
              >{{ platformLabel(p) }}</span>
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
        启用后的源会在点歌时按列表顺序尝试解析播放直链，全部失败自动降级到网易官方接口。
        Key 等敏感信息随脚本保存在服务端，不会下发到浏览器。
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
              <textarea v-model="form.code" rows="12" placeholder="粘贴 LX 音源脚本内容…"></textarea>
            </div>
            <div class="field">
              <label>可见性</label>
              <select v-model="form.visibility">
                <option value="public">公开</option>
                <option value="private">私有</option>
              </select>
            </div>
          </template>

          <template v-else-if="dialog === 'url'">
            <div class="field">
              <label>脚本 URL（http/https）</label>
              <input v-model="form.url" class="input" placeholder="https://example.com/source.js" />
            </div>
            <div class="field">
              <label>可见性</label>
              <select v-model="form.visibility">
                <option value="public">公开</option>
                <option value="private">私有</option>
              </select>
            </div>
            <div class="note">服务端会下载该 URL 的脚本文本并解析元信息，URL 需返回纯 JS 脚本内容。</div>
          </template>

          <template v-else>
            <div class="field">
              <label>脚本文本</label>
              <textarea v-model="form.code" rows="14"></textarea>
            </div>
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
.tag { font-size: 10px; font-weight: 600; color: var(--brand); background: var(--brand-soft); padding: 2px 7px; border-radius: 5px; }
.src-head { display: flex; justify-content: space-between; align-items: flex-start; margin-bottom: 16px; }
.head-badge { font-size: 11px; color: var(--brand); background: var(--brand-soft); padding: 4px 12px; border-radius: 8px; font-weight: 600; }
.import-row { display: grid; grid-template-columns: 1fr 1fr; gap: 12px; margin-bottom: 16px; }
.btn-import {
  display: flex; align-items: center; justify-content: center; gap: 9px;
  padding: 15px; border-radius: 10px; font-size: 14px; font-weight: 600; cursor: pointer;
  border: 1px solid transparent; transition: .15s;
}
.btn-import span { font-size: 16px; }
.btn-import.green { background: #e7f8f1; color: var(--up); border-color: #c6ecdc; }
.btn-import.green:hover { background: #d6f2e6; }
.btn-import.blue { background: var(--brand-soft); color: var(--brand); border-color: #d6e4ff; }
.btn-import.blue:hover { background: #e2ecff; }
.batch-bar {
  display: flex; align-items: center; justify-content: space-between; flex-wrap: wrap; gap: 10px;
  background: #faf5ff; border: 1px solid #ede4ff; border-radius: 10px; padding: 10px 14px; margin-bottom: 14px;
}
.sel-count { display: flex; align-items: center; gap: 7px; font-size: 12.5px; color: #7c3aed; font-weight: 600; cursor: pointer; }
.batch-actions { display: flex; gap: 7px; flex-wrap: wrap; }
.btn-mini { border: 1px solid var(--line); background: #fff; color: var(--ink); border-radius: 7px; padding: 6px 11px; font-size: 12px; cursor: pointer; font-weight: 600; }
.btn-mini:hover:not(:disabled) { border-color: var(--brand); color: var(--brand); }
.btn-mini:disabled { opacity: .45; cursor: not-allowed; }
.btn-mini.warn { color: var(--warn); border-color: #f5d9a8; }
.btn-mini.danger { color: #fff; background: #ef4444; border-color: #ef4444; }
.btn-mini.ghost { color: var(--muted); }
.btn-mini.primary { background: var(--brand); color: #fff; border-color: var(--brand); }
.src-list { display: flex; flex-direction: column; gap: 10px; }
.src-card {
  display: flex; align-items: flex-start; gap: 12px; padding: 15px;
  border: 1px solid var(--line); border-radius: 10px; background: #fff; transition: .15s;
}
.src-card:hover { border-color: #cbd5e1; box-shadow: var(--shadow); }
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
.ic-btn:hover:not(:disabled) { color: var(--brand); border-color: var(--brand); }
.ic-btn.del:hover:not(:disabled) { color: var(--err); border-color: var(--err); }
.toast { padding: 10px 14px; border-radius: 9px; margin-bottom: 14px; font-size: 13px; }
.toast.ok { background: #e7f8f1; color: var(--up); }
.toast.err { background: #fde8e8; color: var(--err); }
.toast.info { background: var(--brand-soft); color: var(--brand); }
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
.field input[type=file], .field textarea, .field select, .field .input {
  width: 100%; border: 1px solid var(--line); border-radius: 8px; padding: 9px 11px; font-size: 13px; background: #fff; color: var(--ink); font-family: inherit;
}
.field textarea { font-family: ui-monospace, Menlo, Consolas, monospace; font-size: 12px; resize: vertical; line-height: 1.5; }
.field input:focus, .field textarea:focus, .field select:focus { outline: 2px solid var(--brand-soft); border-color: var(--brand); }
</style>
