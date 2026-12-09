<script setup>
import { ref, reactive, onMounted } from 'vue'
import { api } from '../api'
import { state } from '../store'

const icons = {
  asr: '耳朵 · 声音→文字',
  llm: '大脑 · 对话决策',
  tts: '嘴 · 文字→声音',
}

const presets = [
  { key: 'deepseek', name: 'DeepSeek', base_url: 'https://api.deepseek.com/v1', model: 'deepseek-chat', hint: '便宜 · 中文好' },
  { key: 'qwen', name: '通义千问', base_url: 'https://dashscope.aliyuncs.com/compatible-mode/v1', model: 'qwen-plus', hint: '阿里云兼容模式' },
  { key: 'silicon', name: '硅基流动', base_url: 'https://api.siliconflow.cn/v1', model: 'Qwen/Qwen2.5-7B-Instruct', hint: '模型丰富' },
  { key: 'moonshot', name: 'Moonshot', base_url: 'https://api.moonshot.cn/v1', model: 'moonshot-v1-8k', hint: '长上下文' },
  { key: 'openai', name: 'OpenAI', base_url: 'https://api.openai.com/v1', model: 'gpt-4o-mini', hint: '官方接口' },
]

const form = reactive({ provider: 'openai', base_url: '', model: '', api_key: '' })
const view = ref(null)
const busy = ref(false)
const result = ref(null)
const activePreset = ref('')

function applyPreset(p) {
  activePreset.value = p.key
  form.provider = 'openai'
  form.base_url = p.base_url
  form.model = p.model
  result.value = null
}

async function load() {
  try {
    view.value = await api.llm()
    form.provider = view.value.provider || 'openai'
    form.base_url = view.value.base_url || ''
    form.model = view.value.model || ''
    // Key 只显示脱敏值，绝不用它回填输入框（否则会把星号当真 Key 保存）
    const match = presets.find((p) => p.base_url === form.base_url)
    activePreset.value = match ? match.key : ''
  } catch (e) { /* 轮询会重试 */ }
}

async function testConn() {
  busy.value = true
  result.value = null
  try {
    const r = await api.llmTest({
      base_url: form.base_url,
      model: form.model,
      api_key: form.api_key,
    })
    result.value = r.ok
      ? { ok: true, text: `连接成功（${r.latency_ms} ms）｜模型回复：${r.reply || '（空）'}` }
      : { ok: false, text: r.error || '测试失败' }
  } catch (e) {
    result.value = { ok: false, text: String(e) }
  } finally {
    busy.value = false
  }
}

async function save() {
  busy.value = true
  result.value = null
  try {
    const r = await api.llmSave({
      provider: form.provider,
      base_url: form.base_url,
      model: form.model,
      api_key: form.api_key,
    })
    result.value = r.ok
      ? { ok: true, text: r.message }
      : { ok: false, text: r.error || '保存失败' }
    if (r.ok) {
      form.api_key = ''
      await load()
    }
  } catch (e) {
    result.value = { ok: false, text: String(e) }
  } finally {
    busy.value = false
  }
}

async function useMock() {
  form.provider = 'mock'
  await save()
}

onMounted(load)
</script>

<template>
  <div class="page">
    <div class="card panel">
      <h2>能力插件 <span class="tag">S1 插槽</span></h2>
      <table>
        <thead><tr><th>类型</th><th>当前启用</th><th>可选实现</th><th>状态</th></tr></thead>
        <tbody>
          <tr v-for="c in state.capabilities" :key="c.kind">
            <td><b>{{ c.kind.toUpperCase() }}</b><br /><span class="sub" style="color:#9ca3af">{{ icons[c.kind] || '' }}</span></td>
            <td><span class="pill on">{{ c.selected }}</span></td>
            <td>
              <span v-for="r in c.registered" :key="r" class="pill" :class="r === c.selected ? 'on' : 'off'" style="margin-right:5px">{{ r }}</span>
            </td>
            <td><span class="pill on">运行中</span></td>
          </tr>
        </tbody>
      </table>
      <div class="note">换实现只需改配置 <b>provider</b> 字段并重启，内核代码零改动——这就是 S1 插槽的价值。声纹 / 知识库的接口也已预留。</div>
    </div>

    <div class="card panel">
      <h2>接入云端 LLM <span class="tag">保存后立即生效 · 无需重启</span></h2>

      <div class="current-bar">
        <span class="pill" :class="view?.running === 'mock' ? 'warn' : 'on'">
          当前运行：{{ view?.running || '读取中…' }}
        </span>
        <span class="cur-item"><b>模型</b> {{ view?.model || '-' }}</span>
        <span class="cur-item"><b>接口</b> {{ view?.base_url || '-' }}</span>
        <span class="cur-item"><b>Key</b> {{ view?.api_key_set ? view.api_key : '未设置' }}</span>
      </div>

      <div class="section-label">① 选供应商（自动填入接口与模型）</div>
      <div class="presets">
        <button
          v-for="p in presets"
          :key="p.key"
          type="button"
          class="preset"
          :class="{ active: activePreset === p.key }"
          @click="applyPreset(p)"
        >
          <span class="preset-name">{{ p.name }}</span>
          <span class="preset-hint">{{ p.hint }}</span>
        </button>
      </div>

      <div class="section-label">② 填写参数</div>
      <div class="form-grid">
        <label class="field wide">
          <span>Base URL</span>
          <input v-model="form.base_url" type="text" placeholder="https://api.deepseek.com/v1" spellcheck="false" />
        </label>
        <label class="field">
          <span>模型名</span>
          <input v-model="form.model" type="text" placeholder="deepseek-chat" spellcheck="false" />
        </label>
        <label class="field">
          <span>API Key <em>（留空 = 沿用已有）</em></span>
          <input v-model="form.api_key" type="password" autocomplete="off" :placeholder="view?.api_key_set ? '当前：' + view.api_key + '（留空不覆盖）' : 'sk-…'" />
        </label>
      </div>

      <div class="actions">
        <button type="button" class="btn" :disabled="busy" @click="testConn">测试连通性</button>
        <button type="button" class="btn primary" :disabled="busy" @click="save">保存并生效</button>
        <button type="button" class="btn ghost" :disabled="busy" @click="useMock">切回 Mock（自检）</button>
        <span v-if="busy" class="busy">处理中…</span>
      </div>

      <div v-if="result" class="result" :class="result.ok ? 'ok' : 'err'">
        <b>{{ result.ok ? '✓' : '✕' }}</b> {{ result.text }}
      </div>

      <div class="note">
        <b>说明：</b>所有兼容 OpenAI Chat Completions 协议的供应商都能接入（DeepSeek / 通义 / 硅基流动 / Moonshot / OpenAI 等）。
        点击「测试连通性」会用填入的参数真实请求一次，<b>不会</b>改动当前运行配置；确认无误后再点「保存并生效」。
        Key 保存在本地 <code>config.yaml</code>，管理台只显示脱敏值；如需完全零本地安装，可把 ASR 也换成云端接口。
      </div>
    </div>
  </div>
</template>

<style scoped>
.current-bar {
  display: flex; flex-wrap: wrap; align-items: center; gap: 10px 18px;
  background: #f8fafc; border: 1px solid var(--line); border-radius: 9px;
  padding: 11px 14px; margin-bottom: 20px; font-size: 12.5px;
}
.cur-item { color: var(--muted); }
.cur-item b { color: var(--ink); margin-right: 5px; font-weight: 600; }
.section-label {
  font-size: 11.5px; font-weight: 650; color: var(--muted);
  letter-spacing: .3px; margin: 18px 0 9px;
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
.field input {
  border: 1px solid var(--line); border-radius: 8px; padding: 9px 11px;
  font-size: 13px; color: var(--ink); font-family: "SF Mono", Consolas, monospace;
  outline: none; transition: .15s; background: #fff;
}
.field input:focus { border-color: var(--brand); box-shadow: 0 0 0 3px rgba(37,99,235,.1); }
.actions { display: flex; flex-wrap: wrap; align-items: center; gap: 10px; margin-top: 19px; }
.btn { border: 0; background: var(--brand); color: #fff; padding: 9px 16px; border-radius: 8px; font-size: 13px; font-weight: 600; cursor: pointer; }
.btn.primary { background: #0f9d6e; }
.btn.ghost { background: #f1f3f7; color: var(--muted); }
.btn:disabled { opacity: .55; cursor: not-allowed; }
.busy { font-size: 12px; color: var(--muted); }
.result {
  margin-top: 15px; padding: 11px 13px; border-radius: 8px;
  font-size: 12.5px; line-height: 1.6; word-break: break-all;
}
.result.ok { background: #e7f8f1; color: #0b7a55; border: 1px solid #bcebd8; }
.result.err { background: #fef2f2; color: #b91c1c; border: 1px solid #fecaca; }
.result b { margin-right: 5px; }
</style>
