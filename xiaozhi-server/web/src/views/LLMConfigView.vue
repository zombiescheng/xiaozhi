<script setup>
import { ref, reactive, computed, onMounted } from 'vue'
import { api } from '../api'

// 供应商预设：选中后自动填入协议 / Base URL / 模型名，仍可手动修改
const providerPresets = [
  { key: 'zhipu', label: '智谱', hint: 'GLM 系列', protocol: 'openai', base_url: 'https://open.bigmodel.cn/api/paas/v4', model: 'glm-4-flash' },
  { key: 'deepseek', label: 'DeepSeek', hint: '中文强 · 性价比高', protocol: 'openai', base_url: 'https://api.deepseek.com/v1', model: 'deepseek-chat' },
  { key: 'qwen', label: '通义千问', hint: 'DashScope 兼容模式', protocol: 'openai', base_url: 'https://dashscope.aliyuncs.com/compatible-mode/v1', model: 'qwen-plus' },
  { key: 'custom', label: '自定义', hint: 'OpenAI / Anthropic 协议', protocol: 'openai', base_url: '', model: '' },
]
const providerLabel = { zhipu: '智谱', deepseek: 'DeepSeek', qwen: '通义千问', custom: '自定义', mock: 'Mock 自检' }
const protocolLabel = { openai: 'OpenAI 协议', anthropic: 'Anthropic 协议', mock: 'Mock 回声' }

const view = ref(null)
const channels = ref([])       // 草稿列表
const primaryId = ref('')
const backupId = ref('')
const loading = ref(true)
const saving = ref(false)
const result = ref(null)       // 页面级保存结果 { ok, text }
const baseline = ref('')       // 已保存状态快照，用于判断是否有未保存修改

const editorOpen = ref(false)
const editorIndex = ref(-1)    // -1 = 新增
const editorBusy = ref(false)
const editError = ref('')
const editResult = ref(null)
const editor = reactive({
  preset: 'deepseek', channelId: '',
  id: '', name: '', provider: 'deepseek', protocol: 'openai',
  base_url: '', model: '', api_key: '', api_key_set: false, api_key_masked: '',
})

const rowTesting = reactive({}) // channelId -> bool
const rowResult = reactive({})  // channelId -> { ok, text }

function snapshot() {
  return JSON.stringify({
    primary: primaryId.value,
    backup: backupId.value,
    channels: channels.value.map((c) => ({
      id: c.id, name: c.name, provider: c.provider, protocol: c.protocol,
      base_url: c.base_url, model: c.model, api_key: c.api_key || '',
    })),
  })
}
const dirty = computed(() => !loading.value && snapshot() !== baseline.value)

function applyServer(v) {
  view.value = v
  channels.value = (v.channels || []).map((c) => ({
    id: c.id, name: c.name, provider: c.provider, protocol: c.protocol,
    base_url: c.base_url, model: c.model,
    api_key: '',
    api_key_set: !!c.api_key_set,
    api_key_masked: c.api_key || '',
  }))
  primaryId.value = v.primary || ''
  backupId.value = v.backup || ''
  baseline.value = snapshot()
}

async function load() {
  try {
    applyServer(await api.llm())
    result.value = null
  } catch (e) {
    result.value = { ok: false, text: '读取 LLM 配置失败：' + e.message }
  } finally {
    loading.value = false
  }
}

function roleOf(ch) {
  if (ch.id === primaryId.value) return 'primary'
  if (ch.id === backupId.value) return 'backup'
  return ''
}
const primaryChannel = computed(() => channels.value.find((c) => c.id === primaryId.value) || null)
const backupChannel = computed(() => channels.value.find((c) => c.id === backupId.value) || null)

function setPrimary(ch) {
  if (primaryId.value === ch.id) return
  if (backupId.value === ch.id) backupId.value = ''
  primaryId.value = ch.id
  result.value = null
  scheduleAutoSave()
}

function toggleBackup(ch) {
  if (primaryId.value === ch.id) return
  backupId.value = backupId.value === ch.id ? '' : ch.id
  result.value = null
  scheduleAutoSave()
}

function maskKey(v) {
  if (!v) return ''
  if (v.length <= 8) return '*'.repeat(v.length)
  return v.slice(0, 4) + '****' + v.slice(-4)
}

function newChannelId() {
  return 'ch-' + Date.now().toString(36) + Math.random().toString(36).slice(2, 6)
}

function resetEditor(preset) {
  editError.value = ''
  editResult.value = null
  editorBusy.value = false
  editor.preset = preset
  editor.provider = preset
  editor.protocol = 'openai'
  editor.api_key = ''
  editor.api_key_set = false
  editor.api_key_masked = ''
}

function openAdd() {
  resetEditor('deepseek')
  const p = providerPresets.find((x) => x.key === 'deepseek')
  Object.assign(editor, {
    channelId: '', id: '', name: p.label,
    base_url: p.base_url, model: p.model,
  })
  editorIndex.value = -1
  editorOpen.value = true
}

function openEdit(ch, idx) {
  const presetKeys = providerPresets.map((p) => p.key)
  resetEditor(presetKeys.includes(ch.provider) ? ch.provider : 'custom')
  Object.assign(editor, {
    channelId: ch.id,
    id: ch.id,
    name: ch.name,
    provider: ch.provider,
    protocol: ch.protocol,
    base_url: ch.base_url,
    model: ch.model,
    api_key: ch.api_key || '',
    api_key_set: !!ch.api_key_set,
    api_key_masked: ch.api_key_masked || '',
  })
  editorIndex.value = idx
  editorOpen.value = true
}

function applyPreset(p) {
  editor.preset = p.key
  editor.provider = p.key
  editResult.value = null
  editError.value = ''
  if (p.key === 'custom') {
    editor.name = '自定义渠道'
    editor.protocol = 'openai'
    editor.base_url = ''
    editor.model = ''
  } else {
    editor.protocol = 'openai'
    editor.name = p.label
    editor.base_url = p.base_url
    editor.model = p.model
  }
}

function confirmEditor() {
  editError.value = ''
  const name = editor.name.trim()
  const base = editor.base_url.trim()
  const model = editor.model.trim()
  const key = editor.api_key.trim()
  if (!name) { editError.value = '请填写渠道名称'; return }
  if (!base) { editError.value = '请填写 Base URL'; return }
  if (!model) { editError.value = '请填写模型名'; return }
  if (editor.protocol !== 'mock' && !key && !editor.api_key_set) {
    editError.value = '请填写 API Key'
    return
  }
  const data = {
    id: editor.id || (editorIndex.value >= 0 ? channels.value[editorIndex.value].id : newChannelId()),
    name, provider: editor.provider, protocol: editor.protocol,
    base_url: base, model,
    api_key: key,
  }
  if (editorIndex.value >= 0) {
    const prev = channels.value[editorIndex.value]
    channels.value.splice(editorIndex.value, 1, {
      ...prev, ...data,
      api_key_set: prev.api_key_set || !!key,
      api_key_masked: key ? maskKey(key) : prev.api_key_masked,
    })
  } else {
    channels.value.push({
      ...data,
      api_key_set: !!key,
      api_key_masked: key ? maskKey(key) : '',
    })
    if (!primaryId.value) primaryId.value = data.id // 第一个渠道默认设为主用
  }
  editorOpen.value = false
  result.value = null
  scheduleAutoSave()
}

function removeChannel(ch, idx) {
  if (!window.confirm(`确定删除渠道「${ch.name}」吗？`)) return
  channels.value.splice(idx, 1)
  if (primaryId.value === ch.id) primaryId.value = channels.value[0]?.id || ''
  if (backupId.value === ch.id) backupId.value = ''
  delete rowResult[ch.id]
  delete rowTesting[ch.id]
  if (editorOpen.value) editorOpen.value = false
  result.value = null
  scheduleAutoSave()
}

async function testEditor() {
  editorBusy.value = true
  editResult.value = null
  editError.value = ''
  try {
    const r = await api.llmTest({
      channel_id: editor.channelId || editor.id || '',
      provider: editor.provider,
      protocol: editor.protocol,
      base_url: editor.base_url.trim(),
      model: editor.model.trim(),
      api_key: editor.api_key.trim(),
    })
    editResult.value = r.ok
      ? { ok: true, text: `连接成功（${r.latency_ms} ms）· ${protocolLabel[r.protocol] || r.protocol} ｜ 模型回复：${r.reply || '（空）'}` }
      : { ok: false, text: r.error || '测试失败' }
  } catch (e) {
    editResult.value = { ok: false, text: String(e) }
  } finally {
    editorBusy.value = false
  }
}

async function testRow(ch) {
  rowTesting[ch.id] = true
  rowResult[ch.id] = null
  try {
    const r = await api.llmTest({
      channel_id: ch.id,
      provider: ch.provider,
      protocol: ch.protocol,
      base_url: ch.base_url,
      model: ch.model,
      api_key: ch.api_key || '',
    })
    rowResult[ch.id] = r.ok
      ? { ok: true, text: `连接成功（${r.latency_ms} ms）· ${protocolLabel[r.protocol] || r.protocol} ｜ 模型回复：${r.reply || '（空）'}` }
      : { ok: false, text: r.error || '测试失败' }
  } catch (e) {
    rowResult[ch.id] = { ok: false, text: String(e) }
  } finally {
    rowTesting[ch.id] = false
  }
}

// 自动保存：任何配置改动后延迟 200ms 合并写入，无需手动点保存。
// 保存进行中又有新改动时排队等待，避免 load() 覆盖正在编辑的草稿。
let autoSaveTimer = null
function scheduleAutoSave() {
  if (loading.value) return
  if (autoSaveTimer) clearTimeout(autoSaveTimer)
  autoSaveTimer = setTimeout(() => {
    autoSaveTimer = null
    if (saving.value) { scheduleAutoSave(); return }
    save()
  }, 200)
}

async function save() {
  result.value = null
  if (!channels.value.length) {
    result.value = { ok: false, text: '请至少添加一个渠道' }
    return
  }
  if (!primaryChannel.value) {
    result.value = { ok: false, text: '必须指定一个主用渠道（必选）' }
    return
  }
  saving.value = true
  try {
    const r = await api.llmSave({
      primary: primaryId.value,
      backup: backupId.value || '',
      channels: channels.value.map((c) => ({
        id: c.id, name: c.name, provider: c.provider, protocol: c.protocol,
        base_url: c.base_url, model: c.model, api_key: c.api_key || '',
      })),
    })
    if (r.ok) {
      for (const k of Object.keys(rowResult)) delete rowResult[k]
      await load() // 成功静默：load 内部已清 result，不再弹绿色成功提示
    } else {
      result.value = { ok: false, text: r.error || '保存失败' }
    }
  } catch (e) {
    result.value = { ok: false, text: String(e) }
  } finally {
    saving.value = false
  }
}

onMounted(load)
</script>

<template>
  <div class="page">
    <!-- 主备槽位与运行状态 -->
    <div class="card panel">
      <h2>LLM 多渠道路由 <span class="tag">主用必选 · 备用可选 · 修改后自动保存生效</span></h2>

      <div class="slots">
        <div class="slot primary">
          <div class="slot-label">主用 <span class="req">必选</span></div>
          <template v-if="primaryChannel">
            <div class="slot-name">{{ primaryChannel.name }}</div>
            <div class="slot-meta">
              {{ providerLabel[primaryChannel.provider] || primaryChannel.provider }}
              · {{ protocolLabel[primaryChannel.protocol] || primaryChannel.protocol }}
            </div>
            <div class="slot-meta mono">{{ primaryChannel.model || '-' }}</div>
          </template>
          <div v-else class="slot-empty">未选择（保存前必须指定）</div>
        </div>

        <div class="slot-arrow">
          <span>失败自动切换</span>
          <span class="arrow">→</span>
        </div>

        <div class="slot backup" :class="{ off: !backupChannel }">
          <div class="slot-label">备用 <span class="opt">可选</span></div>
          <template v-if="backupChannel">
            <div class="slot-name">{{ backupChannel.name }}</div>
            <div class="slot-meta">
              {{ providerLabel[backupChannel.provider] || backupChannel.provider }}
              · {{ protocolLabel[backupChannel.protocol] || backupChannel.protocol }}
            </div>
            <div class="slot-meta mono">{{ backupChannel.model || '-' }}</div>
          </template>
          <div v-else class="slot-empty">未设置（仅使用主用，不自动切换）</div>
        </div>
      </div>

      <div v-if="view?.runtime" class="runtime-bar">
        <span class="pill on">运行中：主用 {{ view.runtime.primary }}</span>
        <span class="pill" :class="view.runtime.backup ? 'on' : 'off'">备用 {{ view.runtime.backup || '未设置' }}</span>
        <span v-if="view.runtime.fallback_count" class="cur-item">
          已自动切换备用 <b>{{ view.runtime.fallback_count }}</b> 次
          <template v-if="view.runtime.last_fallback_at">（最近 {{ view.runtime.last_fallback_at }}）</template>
        </span>
        <span v-else class="cur-item">尚未发生主用失败切换</span>
        <span v-if="view.runtime.last_error" class="cur-item err-text">最近主用错误：{{ view.runtime.last_error }}</span>
      </div>

      <div class="note" style="margin-top: 14px">
        同一时间只能有一个<b>主用</b>（必选，必填）和一个<b>备用</b>（可选）。支持智谱 / DeepSeek / 通义千问以及自定义渠道，
        自定义渠道可选 <b>OpenAI 协议</b>（<code>/chat/completions</code>）或 <b>Anthropic 协议</b>（<code>/v1/messages</code>）。
        主用调用失败（网络错误、超时、非 2xx）时自动切换到备用重试一次；用户主动打断不会切换。
      </div>
    </div>

    <!-- 渠道列表 -->
    <div class="card panel">
      <div class="head-row">
        <h2>渠道列表 <span class="tag">{{ channels.length }} 个渠道</span></h2>
        <button type="button" class="btn" @click="openAdd">＋ 添加渠道</button>
      </div>

      <!-- 新增 / 编辑面板 -->
      <div v-if="editorOpen" class="editor">
        <div class="editor-title">{{ editorIndex >= 0 ? '编辑渠道' : '添加渠道' }}</div>

        <div class="section-label">① 渠道类型（自动填入接口与模型，可修改）</div>
        <div class="presets">
          <button
            v-for="p in providerPresets"
            :key="p.key"
            type="button"
            class="preset"
            :class="{ active: editor.preset === p.key }"
            @click="applyPreset(p)"
          >
            <span class="preset-name">{{ p.label }}</span>
            <span class="preset-hint">{{ p.hint }}</span>
          </button>
        </div>

        <div class="section-label">② 填写参数</div>
        <div class="form-grid">
          <label class="field">
            <span>渠道名称</span>
            <input v-model="editor.name" type="text" placeholder="例如：DeepSeek 主力" spellcheck="false" />
          </label>
          <label class="field">
            <span>协议</span>
            <select v-if="editor.preset === 'custom'" v-model="editor.protocol" class="field-select">
              <option value="openai">OpenAI 协议（/chat/completions）</option>
              <option value="anthropic">Anthropic 协议（/v1/messages）</option>
            </select>
            <input v-else :value="protocolLabel[editor.protocol] || editor.protocol" type="text" disabled />
          </label>
          <label class="field wide">
            <span>
              Base URL
              <em v-if="editor.protocol === 'anthropic'">（填域名或 /v1 均可，自动拼接 /v1/messages）</em>
            </span>
            <input
              v-model="editor.base_url"
              type="text"
              :placeholder="editor.protocol === 'anthropic' ? 'https://api.anthropic.com' : 'https://api.deepseek.com/v1'"
              spellcheck="false"
            />
          </label>
          <label class="field">
            <span>模型名</span>
            <input
              v-model="editor.model"
              type="text"
              :placeholder="editor.protocol === 'anthropic' ? 'claude-sonnet-4-5' : 'deepseek-chat'"
              spellcheck="false"
            />
          </label>
          <label class="field">
            <span>
              API Key
              <em v-if="editor.api_key_set">（已保存：{{ editor.api_key_masked || '已设置' }}，留空 = 不修改）</em>
            </span>
            <input
              v-model="editor.api_key"
              type="password"
              autocomplete="new-password"
              :placeholder="editor.api_key_set ? '留空沿用已保存的 Key' : 'sk-…'"
            />
          </label>
        </div>

        <div class="actions">
          <button type="button" class="btn primary" @click="confirmEditor">
            {{ editorIndex >= 0 ? '保存修改' : '添加到列表' }}
          </button>
          <button type="button" class="btn" :disabled="editorBusy" @click="testEditor">
            {{ editorBusy ? '测试中…' : '测试连接' }}
          </button>
          <button type="button" class="btn ghost" @click="editorOpen = false">取消</button>
          <span class="hint-text">点「添加到列表 / 保存修改」后即自动写入配置并热切换，无需手动保存</span>
        </div>

        <div v-if="editError" class="result err"><b>✕</b> {{ editError }}</div>
        <div v-if="editResult" class="result" :class="editResult.ok ? 'ok' : 'err'">
          <b>{{ editResult.ok ? '✓' : '✕' }}</b> {{ editResult.text }}
        </div>
      </div>

      <div v-if="loading" class="note">正在读取 LLM 配置…</div>
      <div v-else-if="!channels.length && !editorOpen" class="empty">
        <div class="big">◈</div>
        还没有渠道，点击右上角「添加渠道」开始配置（至少需要一个主用渠道）
      </div>

      <div class="channel-list">
        <div
          v-for="(ch, idx) in channels"
          :key="ch.id"
          class="channel"
          :class="roleOf(ch)"
        >
          <div class="channel-main">
            <div class="channel-head">
              <b class="channel-name">{{ ch.name }}</b>
              <span class="pill soft">{{ providerLabel[ch.provider] || ch.provider }}</span>
              <span class="pill soft">{{ protocolLabel[ch.protocol] || ch.protocol }}</span>
              <span v-if="roleOf(ch) === 'primary'" class="pill role-p">主用</span>
              <span v-else-if="roleOf(ch) === 'backup'" class="pill role-b">备用</span>
              <span v-else class="pill off">未启用</span>
            </div>
            <div class="channel-meta">
              <span><b>模型</b> {{ ch.model || '-' }}</span>
              <span><b>接口</b> <code>{{ ch.base_url || '-' }}</code></span>
              <span><b>Key</b> {{ ch.api_key_set ? (ch.api_key_masked || '已设置') : '未设置' }}</span>
            </div>
            <div v-if="rowResult[ch.id]" class="result" :class="rowResult[ch.id].ok ? 'ok' : 'err'">
              <b>{{ rowResult[ch.id].ok ? '✓' : '✕' }}</b> {{ rowResult[ch.id].text }}
            </div>
          </div>
          <div class="channel-actions">
            <button
              type="button"
              class="btn small"
              :disabled="roleOf(ch) === 'primary'"
              @click="setPrimary(ch)"
            >{{ roleOf(ch) === 'primary' ? '当前主用' : '设为主用' }}</button>
            <button
              type="button"
              class="btn small ghost"
              :disabled="roleOf(ch) === 'primary'"
              :title="roleOf(ch) === 'primary' ? '主用渠道不能同时设为备用' : ''"
              @click="toggleBackup(ch)"
            >{{ roleOf(ch) === 'backup' ? '取消备用' : '设为备用' }}</button>
            <button
              type="button"
              class="btn small ghost"
              :disabled="rowTesting[ch.id]"
              @click="testRow(ch)"
            >{{ rowTesting[ch.id] ? '测试中…' : '测试' }}</button>
            <button type="button" class="btn small ghost" @click="openEdit(ch, idx)">编辑</button>
            <button type="button" class="btn small danger" @click="removeChannel(ch, idx)">删除</button>
          </div>
        </div>
      </div>

      <div v-if="saving" class="result saving-tip"><b>●</b> 正在自动保存…</div>

      <div v-if="result && !result.ok" class="result err">
        <b>✕</b> {{ result.text }}
      </div>

      <div class="note">
        <b>说明：</b>渠道配置与 Key 保存在本地 <code>config.yaml</code> 的 <code>capabilities.llm</code> 下，管理台只显示脱敏值。
        任何修改（新增 / 编辑 / 删除渠道、切换主备）都会自动保存并热替换路由，下一轮对话即生效，无需重启。
        「测试连接」会用当前表单参数真实请求一次，不会改动运行中的配置。
      </div>
    </div>
  </div>
</template>

<style scoped>
.head-row { display: flex; align-items: center; justify-content: space-between; gap: 12px; margin-bottom: 16px; }
.head-row h2 { margin: 0; }

.slots { display: flex; align-items: stretch; gap: 12px; flex-wrap: wrap; }
.slot {
  flex: 1 1 240px; min-width: 220px; border: 1px solid var(--line); border-radius: 10px;
  padding: 13px 15px; background: #f8fafc;
}
.slot.primary { border-color: #bfdbfe; background: #f5f9ff; }
.slot.backup.off { border-style: dashed; }
.slot-label { font-size: 11.5px; font-weight: 650; color: var(--muted); letter-spacing: .3px; margin-bottom: 6px; }
.slot-label .req { color: #dc2626; font-weight: 600; margin-left: 4px; }
.slot-label .opt { color: #6b7280; font-weight: 500; margin-left: 4px; }
.slot-name { font-size: 15px; font-weight: 700; color: var(--ink); }
.slot-meta { font-size: 12px; color: var(--muted); margin-top: 2px; }
.slot-meta.mono { font-family: "SF Mono", Consolas, monospace; }
.slot-empty { font-size: 12.5px; color: #9ca3af; padding: 6px 0; }
.slot-arrow {
  display: flex; flex-direction: column; align-items: center; justify-content: center;
  gap: 2px; font-size: 10.5px; color: #9ca3af; min-width: 74px;
}
.slot-arrow .arrow { font-size: 18px; color: var(--brand); line-height: 1; }

.runtime-bar {
  display: flex; flex-wrap: wrap; align-items: center; gap: 8px 16px;
  background: #f8fafc; border: 1px solid var(--line); border-radius: 9px;
  padding: 10px 13px; margin-top: 14px; font-size: 12.5px;
}
.cur-item { color: var(--muted); }
.cur-item b { color: var(--ink); }
.err-text { color: #b91c1c; word-break: break-all; }

.editor {
  border: 1px solid #bfdbfe; background: #f8fbff; border-radius: 11px;
  padding: 16px 16px 14px; margin-bottom: 16px;
}
.editor-title { font-size: 13.5px; font-weight: 700; color: var(--ink); margin-bottom: 4px; }
.section-label {
  font-size: 11.5px; font-weight: 650; color: var(--muted);
  letter-spacing: .3px; margin: 14px 0 9px;
}
.presets { display: flex; flex-wrap: wrap; gap: 9px; }
.preset {
  display: flex; flex-direction: column; align-items: flex-start; gap: 2px;
  min-width: 112px; padding: 9px 13px; border: 1px solid var(--line);
  border-radius: 9px; background: #fff; cursor: pointer; transition: .15s; text-align: left;
}
.preset:hover { border-color: #93b4f7; background: var(--brand-soft); }
.preset.active { border-color: var(--brand); background: var(--brand-soft); box-shadow: 0 0 0 2px rgba(37,99,235,.1); }
.preset-name { font-size: 13px; font-weight: 650; color: var(--ink); }
.preset.active .preset-name { color: var(--brand); }
.preset-hint { font-size: 10.5px; color: var(--muted); }

.form-grid { display: grid; grid-template-columns: 1fr 1fr; gap: 13px; }
@media (max-width: 900px) { .form-grid { grid-template-columns: 1fr; } }
.field { display: flex; flex-direction: column; gap: 5px; font-size: 12.5px; color: var(--muted); }
.field.wide { grid-column: 1 / -1; }
.field em { font-style: normal; font-size: 11px; color: #9ca3af; }
.field input, .field-select {
  border: 1px solid var(--line); border-radius: 8px; padding: 9px 11px;
  font-size: 13px; color: var(--ink); font-family: "SF Mono", Consolas, monospace;
  outline: none; transition: .15s; background: #fff; width: 100%;
}
.field-select { font-family: inherit; }
.field input:focus, .field-select:focus { border-color: var(--brand); box-shadow: 0 0 0 3px rgba(37,99,235,.1); }
.field input:disabled { background: #f1f5f9; color: var(--muted); }

.actions { display: flex; flex-wrap: wrap; align-items: center; gap: 10px; margin-top: 16px; }
.hint-text { font-size: 11.5px; color: #9ca3af; }
.btn { border: 0; background: var(--brand); color: #fff; padding: 9px 16px; border-radius: 8px; font-size: 13px; font-weight: 600; cursor: pointer; }
.btn:hover { background: #1d4ed8; }
.btn.primary { background: #0f9d6e; }
.btn.primary:hover { background: #0b8660; }
.btn.ghost { background: #f1f3f7; color: #4b5563; }
.btn.ghost:hover { background: #e5e9f0; }
.btn.danger { background: #fef2f2; color: #b91c1c; }
.btn.danger:hover { background: #fee2e2; }
.btn.small { padding: 6px 11px; font-size: 12px; border-radius: 7px; }
.btn:disabled { opacity: .5; cursor: not-allowed; }

.channel-list { display: flex; flex-direction: column; gap: 11px; }
.channel {
  display: flex; flex-wrap: wrap; align-items: flex-start; justify-content: space-between;
  gap: 10px 16px; border: 1px solid var(--line); border-radius: 10px;
  padding: 13px 15px; background: #fff;
}
.channel.primary { border-left: 3px solid #2563eb; background: #f8fbff; }
.channel.backup { border-left: 3px solid #d97706; }
.channel-main { flex: 1 1 340px; min-width: 0; }
.channel-head { display: flex; flex-wrap: wrap; align-items: center; gap: 7px; }
.channel-name { font-size: 14px; font-weight: 700; color: var(--ink); }
.channel-meta {
  display: flex; flex-wrap: wrap; gap: 4px 18px; margin-top: 7px;
  font-size: 12px; color: var(--muted);
}
.channel-meta b { color: #6b7280; font-weight: 600; margin-right: 4px; }
.channel-meta code { font-size: 11.5px; color: #334155; word-break: break-all; }
.channel-actions { display: flex; flex-wrap: wrap; gap: 6px; align-items: center; }

.pill.soft { background: #eef2f7; color: #475569; }
.pill.role-p { background: #dbeafe; color: #1d4ed8; }
.pill.role-b { background: #fef3c7; color: #b45309; }

.result {
  margin-top: 11px; padding: 10px 12px; border-radius: 8px;
  font-size: 12.5px; line-height: 1.6; word-break: break-all;
}
.result.ok { background: #e7f8f1; color: #0b7a55; border: 1px solid #bcebd8; }
.result.err { background: #fef2f2; color: #b91c1c; border: 1px solid #fecaca; }
.result.saving-tip { background: #eef2f7; color: #475569; border: 1px solid #dbe3ee; }
.result b { margin-right: 5px; }
</style>
