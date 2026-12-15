<script setup>
import { ref, onMounted, computed } from 'vue'
import { api } from '../api'

const engines = ref([])
const active = ref('')
const configured = ref('')
const voice = ref('')
const selected = ref('')
const previewText = ref('你好，我是小智。很高兴认识你，今天天气不错，我们一起来聊聊吧。')
const busy = ref(false)
const result = ref(null)
const audioSrc = ref('')
const loading = ref(true)

const selectedEngine = computed(() => engines.value.find((e) => e.id === selected.value))

async function load() {
  loading.value = true
  try {
    const r = await api.tts()
    if (r.ok) {
      engines.value = r.engines || []
      active.value = r.active || ''
      configured.value = r.configured_engine || ''
      voice.value = r.voice || ''
      selected.value = active.value || configured.value || engines.value[0]?.id || ''
    } else {
      result.value = { ok: false, text: r.error || '读取引擎列表失败' }
    }
  } catch (e) {
    result.value = { ok: false, text: String(e) }
  } finally {
    loading.value = false
  }
}

async function activate() {
  if (!selected.value || selected.value === active.value) return
  busy.value = true
  result.value = null
  try {
    const r = await api.ttsActivate({ engine: selected.value, voice: voice.value })
    result.value = r.ok
      ? { ok: true, text: r.message }
      : { ok: false, text: r.error || '切换失败' }
    if (r.ok) {
      active.value = r.active || selected.value
      await load()
    }
  } catch (e) {
    result.value = { ok: false, text: String(e) }
  } finally {
    busy.value = false
  }
}

async function preview() {
  if (!selected.value) return
  busy.value = true
  result.value = null
  audioSrc.value = ''
  try {
    const r = await api.ttsPreview({ engine: selected.value, text: previewText.value })
    if (r.ok && r.audio) {
      audioSrc.value = `data:${r.mime || 'audio/wav'};base64,${r.audio}`
      result.value = { ok: true, text: `试听生成成功（${r.latency_ms} ms）` }
    } else {
      result.value = { ok: false, text: r.error || '试听失败' }
    }
  } catch (e) {
    result.value = { ok: false, text: String(e) }
  } finally {
    busy.value = false
  }
}

function typeLabel(t) {
  return t === 'edge' ? '在线 · Edge TTS' : t === 'local' ? '离线 · 本地模型' : t
}

onMounted(load)
</script>

<template>
  <div class="page">
    <div class="card panel">
      <h2>语音合成引擎 <span class="tag">运行时切换 · 无需重启</span></h2>
      <div class="current-bar">
        <span class="pill on">当前生效：{{ active || '读取中…' }}</span>
        <span class="cur-item"><b>配置值</b> {{ configured || '-' }}</span>
        <span class="cur-item"><b>音色</b> {{ voice || '-' }}</span>
      </div>

      <div v-if="loading" class="note">正在读取可用引擎…</div>

      <div v-else class="engines">
        <div
          v-for="e in engines"
          :key="e.id"
          class="engine"
          :class="{ active: e.id === selected, running: e.id === active }"
          @click="selected = e.id"
        >
          <div class="engine-head">
            <b>{{ e.name }}</b>
            <span v-if="e.id === active" class="pill on">运行中</span>
            <span v-else-if="e.active" class="pill on">激活</span>
          </div>
          <div class="engine-meta">
            <span class="type">{{ typeLabel(e.type) }}</span>
            <span v-if="e.loaded" class="loaded">已加载</span>
            <span v-else class="lazy">懒加载</span>
          </div>
          <div class="engine-id">{{ e.id }}</div>
          <div v-if="e.note" class="engine-note">{{ e.note }}</div>
        </div>
      </div>

      <div v-if="engines.length === 0 && !loading" class="note">
        未发现可用引擎。请确认 TTS 服务（:8002）已启动，且 models/ 下放置了包含 model-steps-3.onnx + vocos*.onnx + tokens.txt 的模型目录。
      </div>

      <div class="section-label">音色（Edge 引擎） / 新音色</div>
      <div class="form-row">
        <label class="field">
          <span>音色标识</span>
          <input v-model="voice" type="text" placeholder="zh-CN-XiaoxiaoNeural" spellcheck="false" />
        </label>
      </div>

      <div class="actions">
        <button type="button" class="btn primary" :disabled="busy || !selected || selected === active" @click="activate">
          切换到选中引擎
        </button>
      </div>

      <div class="section-label">试听当前选中引擎</div>
      <div class="form-row">
        <label class="field wide">
          <span>试听文本（建议一整句，能听清音色与断句）</span>
          <textarea v-model="previewText" rows="3" placeholder="你好，我是小智。很高兴认识你，今天天气不错，我们一起来聊聊吧。"></textarea>
        </label>
      </div>
      <div class="actions">
        <button type="button" class="btn" :disabled="busy || !selected" @click="preview">生成试听</button>
        <span v-if="busy" class="busy">处理中…（本地模型首次加载可能需十几秒）</span>
      </div>

      <audio v-if="audioSrc" :src="audioSrc" controls class="audio" />

      <div v-if="result" class="result" :class="result.ok ? 'ok' : 'err'">
        <b>{{ result.ok ? '✓' : '✕' }}</b> {{ result.text }}
      </div>

      <div class="note">
        <b>说明：</b>切换在后台立即生效，下一句对话就用新引擎。本地引擎 Pocket 与 Matcha <b>同时可用</b>，可随时互切；均为<b>懒加载 + 切换时预热</b>，首次启用会花几秒加载，之后常驻内存。
        新增模型只需把模型目录放进 <code>models/</code>（含声学模型 + 声码器 + tokens.txt），刷新页面即可在列表中看到。
      </div>
    </div>
  </div>
</template>

<style scoped>
.current-bar {
  display: flex; flex-wrap: wrap; align-items: center; gap: 10px 18px;
  background: #f8fafc; border: 1px solid var(--line); border-radius: 9px;
  padding: 11px 14px; margin-bottom: 18px; font-size: 12.5px;
}
.cur-item { color: var(--muted); }
.cur-item b { color: var(--ink); margin-right: 5px; font-weight: 600; }
.engines { display: grid; grid-template-columns: repeat(auto-fill, minmax(210px, 1fr)); gap: 12px; }
.engine {
  border: 1px solid var(--line); border-radius: 11px; padding: 13px 15px;
  cursor: pointer; transition: .15s; background: #fff;
}
.engine:hover { border-color: #93b4f7; }
.engine.active { border-color: var(--brand); box-shadow: 0 0 0 2px rgba(37,99,235,.1); }
.engine.running { background: var(--brand-soft); }
.engine-head { display: flex; align-items: center; gap: 8px; flex-wrap: wrap; }
.engine-head b { font-size: 13.5px; color: var(--ink); }
.engine-meta { display: flex; align-items: center; gap: 8px; margin-top: 9px; font-size: 11.5px; }
.engine-meta .type { color: var(--muted); }
.engine-meta .loaded { color: #0b7a55; }
.engine-meta .lazy { color: #9ca3af; }
.engine-id { margin-top: 7px; font-family: "SF Mono", Consolas, monospace; font-size: 11px; color: var(--muted); }
.engine-note { margin-top: 4px; font-size: 11px; color: #9ca3af; }
.section-label {
  font-size: 11.5px; font-weight: 650; color: var(--muted);
  letter-spacing: .3px; margin: 20px 0 9px;
}
.form-row { display: flex; gap: 13px; }
.field { display: flex; flex-direction: column; gap: 5px; font-size: 12.5px; color: var(--muted); flex: 1; }
.field.wide { flex: 2; }
.field input, .field textarea {
  border: 1px solid var(--line); border-radius: 8px; padding: 9px 11px;
  font-size: 13px; color: var(--ink); font-family: inherit;
  outline: none; transition: .15s; background: #fff; resize: vertical;
}
.field input:focus, .field textarea:focus { border-color: var(--brand); box-shadow: 0 0 0 3px rgba(37,99,235,.1); }
.actions { display: flex; flex-wrap: wrap; align-items: center; gap: 10px; margin-top: 15px; }
.btn { border: 0; background: var(--brand); color: #fff; padding: 9px 16px; border-radius: 8px; font-size: 13px; font-weight: 600; cursor: pointer; }
.btn.primary { background: #0f9d6e; }
.btn:disabled { opacity: .55; cursor: not-allowed; }
.busy { font-size: 12px; color: var(--muted); }
.audio { display: block; width: 100%; margin-top: 15px; }
.result {
  margin-top: 15px; padding: 11px 13px; border-radius: 8px;
  font-size: 12.5px; line-height: 1.6; word-break: break-all;
}
.result.ok { background: #e7f8f1; color: #0b7a55; border: 1px solid #bcebd8; }
.result.err { background: #fef2f2; color: #b91c1c; border: 1px solid #fecaca; }
.result b { margin-right: 5px; }
</style>
