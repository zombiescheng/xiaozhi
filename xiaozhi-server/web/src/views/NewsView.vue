<script setup>
import { ref, reactive, computed, onMounted } from 'vue'
import { api } from '../api'

// 新闻数据源配置：修改即自动保存并热切换（同 LLM 配置页）。
const form = reactive({
  provider: 'chinanews',
  categories: [],
  cache_minutes: 10,
  max_items: 8,
  api_key: '',
  api_key_env: '',
})
const view = ref(null)
const allCategories = ref([])
const providers = ref(['chinanews'])
const saving = ref(false)
const error = ref('')
const testCat = ref('all')
const testLimit = ref(5)
const testDetail = ref('summary')
const testResult = ref(null)
const testing = ref(false)
const detailOptions = [
  { value: 'brief', label: '仅标题（最快）' },
  { value: 'summary', label: '标题+导语摘要（默认）' },
  { value: 'full', label: '抓取正文全文（较慢）' },
]
const dirty = computed(() => !saving.value)

let saveTimer = null
let saveQueued = false

function scheduleSave() {
  error.value = ''
  if (saveTimer) clearTimeout(saveTimer)
  saveTimer = setTimeout(() => doSave(), 300)
}

async function doSave() {
  if (saving.value) { saveQueued = true; return }
  saving.value = true
  error.value = ''
  try {
    const r = await api.newsSave({
      provider: form.provider,
      categories: [...form.categories],
      cache_minutes: Number(form.cache_minutes) || 10,
      max_items: Number(form.max_items) || 8,
      api_key: form.api_key,
      api_key_env: form.api_key_env,
    })
    if (r.ok) {
      form.api_key = ''
      await load()
      if (saveQueued) { saveQueued = false; setTimeout(doSave, 50) }
    } else {
      error.value = r.error || '保存失败'
      saveQueued = false
    }
  } catch (e) {
    error.value = String(e)
    saveQueued = false
  } finally {
    saving.value = false
  }
}

function toggleCategory(key) {
  const i = form.categories.indexOf(key)
  if (i >= 0) form.categories.splice(i, 1)
  else form.categories.push(key)
  scheduleSave()
}

function clearCategories() {
  form.categories = []
  scheduleSave()
}

async function load() {
  try {
    const v = await api.news()
    view.value = v
    form.provider = v.provider || 'chinanews'
    form.categories = Array.isArray(v.categories) ? [...v.categories] : []
    form.cache_minutes = v.cache_minutes || 10
    form.max_items = v.max_items || 8
    form.api_key_env = v.api_key_env || ''
    if (Array.isArray(v.all_categories)) allCategories.value = v.all_categories
    if (Array.isArray(v.providers)) providers.value = v.providers
  } catch (e) { /* 轮询会重试 */ }
}

async function testQuery() {
  testing.value = true
  testResult.value = null
  try {
    const r = await api.newsTest({ category: testCat.value, limit: Number(testLimit.value) || 5, detail: testDetail.value })
    testResult.value = r.ok
      ? { ok: true, titles: r.titles || [], summaries: r.summaries || [], speech: r.speech || '', count: r.count || 0, category: r.category, detail: r.detail }
      : { ok: false, text: r.error || '测试失败' }
  } catch (e) {
    testResult.value = { ok: false, text: String(e) }
  } finally {
    testing.value = false
  }
}

onMounted(load)
</script>

<template>
  <div class="page">
    <div class="card panel">
      <h2>新闻资讯 <span class="tag">可插拔 provider · 修改后自动保存</span></h2>
      <div class="current-bar">
        <span class="pill" :class="view?.running ? 'on' : 'warn'">
          新闻服务：{{ view?.running ? '已就绪' : view ? '未配置' : '读取中…' }}
        </span>
        <span class="cur-item"><b>数据源</b> {{ view?.provider || '-' }}</span>
        <span class="cur-item"><b>启用分类</b> {{ form.categories.length ? form.categories.length + ' 个' : '全部' }}</span>
        <span class="cur-item"><b>缓存</b> {{ form.cache_minutes }} 分钟</span>
        <span v-if="saving" class="saving-tip">正在自动保存…</span>
      </div>

      <div class="note">
        对设备说「今天有什么新闻」「看点财经新闻」即可触发播报；说「详细说说第1条」「念全文」时，
        工具会抓取正文展开。默认播报<b>标题 + 导语摘要</b>，信息比纯标题丰富。当前默认源为
        <b>中新网 RSS</b>（免费、无需密钥、开箱即用）。接口已预留付费聚合源，
        将来接入时前端无需改动。配置修改后<strong>自动保存并立即生效</strong>，无需重启。
      </div>

      <div class="section-label">① 数据源</div>
      <div class="form-grid">
        <label class="field">
          <span>Provider</span>
          <select v-model="form.provider" class="field-input" @change="scheduleSave">
            <option v-for="p in providers" :key="p" :value="p">{{ p }}（中新网 RSS，免费）</option>
          </select>
        </label>
        <label class="field">
          <span>缓存分钟数 <em>（减少重复请求官方源）</em></span>
          <input v-model.number="form.cache_minutes" type="number" min="1" max="1440" @change="scheduleSave" />
        </label>
        <label class="field">
          <span>单次最多条数 <em>（1-20）</em></span>
          <input v-model.number="form.max_items" type="number" min="1" max="20" @change="scheduleSave" />
        </label>
        <label class="field">
          <span>付费源 API Key <em>（预留；RSS 不需要。留空 = 沿用已有）</em></span>
          <input v-model="form.api_key" type="password" autocomplete="off"
                 :placeholder="view?.api_key_set ? '已设置，留空不覆盖' : '将来接付费源时填写'"
                 @change="scheduleSave" />
        </label>
      </div>

      <div class="section-label">② 启用分类 <em class="hint">（不勾选 = 全部启用；用户说「国际新闻」「财经新闻」时按分类抓取）</em></div>
      <div class="cat-grid">
        <label v-for="c in allCategories" :key="c.key" class="cat-item" :class="{ checked: form.categories.includes(c.key) }">
          <input type="checkbox" :checked="form.categories.includes(c.key)" @change="toggleCategory(c.key)" />
          <span>{{ c.name_cn }}</span>
          <code>{{ c.key }}</code>
        </label>
      </div>
      <button v-if="form.categories.length" type="button" class="link-btn" @click="clearCategories">清空选择 = 全部启用</button>

      <div v-if="error" class="result err"><b>✕</b> {{ error }}</div>

      <div class="section-label">③ 测试查询（真实抓取一次，不改运行配置）</div>
      <div class="actions">
        <select v-model="testCat" class="city-input">
          <option value="all">综合最新</option>
          <option v-for="c in allCategories" :key="c.key" :value="c.key">{{ c.name_cn }}</option>
        </select>
        <input v-model.number="testLimit" class="city-input short" type="number" min="1" max="20" placeholder="条数" />
        <select v-model="testDetail" class="city-input">
          <option v-for="d in detailOptions" :key="d.value" :value="d.value">{{ d.label }}</option>
        </select>
        <button type="button" class="btn" :disabled="testing || !view?.running" @click="testQuery">
          {{ testing ? '查询中…' : '测试查询' }}
        </button>
      </div>

      <div v-if="testResult?.ok" class="test-result ok">
        <div class="test-head">成功 · {{ testResult.category }} · {{ testResult.count }} 条 · {{ detailOptions.find(d => d.value === testResult.detail)?.label || testResult.detail }}</div>
        <ol v-if="testResult.detail === 'brief'" class="title-list">
          <li v-for="(t, i) in testResult.titles" :key="i">{{ t }}</li>
        </ol>
        <div v-else class="summary-list">
          <div v-for="(s, i) in testResult.summaries" :key="i" class="summary-item">{{ s }}</div>
        </div>
        <div class="speech-preview"><b>播报文案：</b>{{ testResult.speech }}</div>
      </div>
      <div v-else-if="testResult" class="result err"><b>✕</b> {{ testResult.text }}</div>

      <div class="note">
        <b>数据源说明：</b>中新网官方 RSS 提供时政/国际/财经/社会/体育/健康等分类，免密钥、按时间缓存。
        若要对公众播报，请注意新闻转载许可与稿源署名要求；本工具已在播报末尾注明「来自中新网」。
      </div>
    </div>
  </div>
</template>

<style scoped>
.current-bar {
  display: flex; flex-wrap: wrap; align-items: center; gap: 10px 18px;
  background: #f8fafc; border: 1px solid var(--line); border-radius: 9px;
  padding: 11px 14px; margin-bottom: 16px; font-size: 12.5px;
}
.cur-item { color: var(--muted); }
.cur-item b { color: var(--ink); margin-right: 5px; font-weight: 600; }
.saving-tip { font-size: 12px; color: var(--muted); }
.section-label {
  font-size: 11.5px; font-weight: 650; color: var(--muted);
  letter-spacing: .3px; margin: 18px 0 9px;
}
.section-label .hint { font-weight: 400; font-size: 11px; color: #9ca3af; }
.form-grid { display: grid; grid-template-columns: 1fr 1fr; gap: 13px; }
@media (max-width: 900px) { .form-grid { grid-template-columns: 1fr; } }
.field { display: flex; flex-direction: column; gap: 5px; font-size: 12.5px; color: var(--muted); }
.field em { font-style: normal; font-size: 11px; color: #9ca3af; }
.field input, .field select {
  border: 1px solid var(--line); border-radius: 8px; padding: 9px 11px;
  font-size: 13px; color: var(--ink); font-family: "SF Mono", Consolas, monospace;
  outline: none; transition: .15s; background: #fff;
}
.field input:focus, .field select:focus { border-color: var(--brand); box-shadow: 0 0 0 3px rgba(37,99,235,.1); }
.field-input { width: 100%; }
.cat-grid { display: flex; flex-wrap: wrap; gap: 9px; }
.cat-item {
  display: inline-flex; align-items: center; gap: 7px; cursor: pointer;
  border: 1px solid var(--line); border-radius: 8px; padding: 8px 12px;
  font-size: 12.5px; color: var(--ink); background: #fff; transition: .15s;
}
.cat-item.checked { border-color: var(--brand); background: #eff6ff; }
.cat-item input { accent-color: var(--brand); }
.cat-item code { font-size: 11px; color: var(--muted); }
.link-btn { border: 0; background: none; color: var(--brand); font-size: 12px; cursor: pointer; padding: 8px 0 0; }
.actions { display: flex; flex-wrap: wrap; align-items: center; gap: 10px; margin-top: 12px; }
.btn { border: 0; background: var(--brand); color: #fff; padding: 9px 16px; border-radius: 8px; font-size: 13px; font-weight: 600; cursor: pointer; }
.btn:disabled { opacity: .55; cursor: not-allowed; }
.city-input { border: 1px solid var(--line); border-radius: 8px; padding: 9px 11px; font-size: 13px; outline: none; background: #fff; }
.city-input.short { width: 90px; }
.result { margin-top: 14px; padding: 11px 13px; border-radius: 8px; font-size: 12.5px; line-height: 1.6; word-break: break-all; }
.result.err { background: #fef2f2; color: #b91c1c; border: 1px solid #fecaca; }
.test-result { margin-top: 14px; padding: 13px 15px; border-radius: 9px; font-size: 12.5px; }
.test-result.ok { background: #f0fdf9; border: 1px solid #bcebd8; color: var(--ink); }
.test-head { font-weight: 600; color: #0b7a55; margin-bottom: 8px; }
.title-list { margin: 0 0 10px; padding-left: 20px; line-height: 1.8; }
.summary-list { margin: 0 0 10px; max-height: 220px; overflow-y: auto; }
.summary-item { padding: 7px 10px; border-bottom: 1px dashed var(--line); line-height: 1.6; white-space: pre-wrap; word-break: break-word; }
.summary-item:last-child { border-bottom: 0; }
.speech-preview { padding: 9px 11px; background: #fff; border: 1px solid var(--line); border-radius: 7px; line-height: 1.7; }
.speech-preview b { color: var(--muted); margin-right: 6px; }
</style>
