<script setup>
import { ref, reactive, computed, onMounted } from 'vue'
import { api } from '../api'

const form = reactive({
  default_provider: 'qweather',
  api_host: '', api_key: '', api_key_env: 'QWEATHER_API_KEY',
  auth: 'key', key_id: '', developer_id: '', project_id: '', private_key: '',
  openmeteo_api_host: '',
  default_city: '北京', timezone: 'Asia/Shanghai',
})
const view = ref(null)
const busy = ref(false)
const result = ref(null)
const testCity = ref('')
const testProvider = ref('')

// 两个源的申请 / 文档外链，点击卡片上的图标可直接打开
const SOURCE_LINKS = {
  qweather: { url: 'https://console.qweather.com/', tip: '打开和风天气控制台（申请 Key / 查看 API Host）' },
  openmeteo: { url: 'https://open-meteo.com/en/docs', tip: '查看 Open-Meteo API 文档' },
}
const sources = computed(() => {
  const list = view.value?.providers?.length ? view.value.providers : [
    { name: 'qweather', label: '和风天气', configured: false, default: true, note: '中文现象、预警齐全，需申请 Key' },
    { name: 'openmeteo', label: 'Open-Meteo', configured: true, default: false, note: '免密钥、开箱即用，免费层限非商用' },
  ]
  return list.map(p => ({ ...p, link: SOURCE_LINKS[p.name] || null }))
})

async function load() {
  try {
    view.value = await api.weather()
    form.default_provider = view.value.default_provider || view.value.provider || 'qweather'
    form.api_host = view.value.api_host || ''
    form.api_key_env = view.value.api_key_env || 'QWEATHER_API_KEY'
    form.auth = view.value.auth || 'key'
    form.key_id = view.value.key_id || ''
    form.developer_id = view.value.developer_id || ''
    form.project_id = view.value.project_id || ''
    form.openmeteo_api_host = view.value.openmeteo_api_host || ''
    form.default_city = view.value.default_city || '北京'
    form.timezone = view.value.timezone || 'Asia/Shanghai'
    // 密钥只显示脱敏状态，绝不用脱敏值回填输入框
    if (!testCity.value) testCity.value = view.value.detected_city || view.value.default_city || ''
  } catch (e) { /* 轮询会重试 */ }
}

async function testConn() {
  busy.value = true
  result.value = null
  try {
    const r = await api.weatherTest({ city: testCity.value, provider: testProvider.value })
    result.value = r.ok
      ? { ok: true, text: `查询成功｜${r.provider} · ${r.city} ${r.text} ${r.temp}℃（体感 ${r.feels_like}℃，湿度 ${r.humidity}%）` }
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
    const r = await api.weatherSave({ ...form })
    result.value = r.ok
      ? { ok: true, text: r.message }
      : { ok: false, text: r.error || '保存失败' }
    if (r.ok) {
      form.api_key = ''
      form.private_key = ''
      await load()
    }
  } catch (e) {
    result.value = { ok: false, text: String(e) }
  } finally {
    busy.value = false
  }
}

onMounted(load)
</script>

<template>
  <div class="page">
    <div class="card panel">
      <h2>天气与报时 <span class="tag">双源可选 · 单选默认</span></h2>
      <div class="current-bar">
        <span class="pill" :class="view?.running ? 'on' : 'warn'">
          天气服务：{{ view?.running ? '已就绪' : view ? '未配置' : '读取中…' }}
        </span>
        <span class="cur-item"><b>默认源</b> {{ sources.find(s => s.default)?.label || form.default_provider }}</span>
        <span class="cur-item"><b>定位城市</b> {{ view?.detected_city || view?.default_city || '-' }}</span>
      </div>

      <div class="note">
        对设备说「今天天气怎么样」「现在几点」即可触发。城市没说时自动按后台公网 IP 定位；
        报时零依赖随时可用。两个数据源可分别配置，但<b>只能选一个作为默认源</b>，对话时只用默认源查询。
      </div>

      <div class="section-label">① 默认数据源（单选）</div>
      <div class="source-list">
        <label v-for="p in sources" :key="p.name" class="source-card" :class="{ active: form.default_provider === p.name }">
          <input type="radio" name="weather-default" :value="p.name" v-model="form.default_provider" />
          <div class="src-body">
            <div class="src-title">
              <b>{{ p.label }}</b>
              <a v-if="p.link" class="ext-link" :href="p.link.url" :title="p.link.tip"
                 target="_blank" rel="noopener noreferrer" @click.stop>↗</a>
              <span class="pill" :class="p.configured ? 'on' : 'warn'">{{ p.configured ? '已就绪' : '待配置' }}</span>
              <span v-if="p.default" class="default-tag">当前默认</span>
            </div>
            <div class="src-note">{{ p.note }}</div>
          </div>
        </label>
      </div>

      <!-- 配置区随默认源单选切换：只显示当前默认源的配置 -->
      <template v-if="form.default_provider === 'qweather'">
        <div class="section-label">② 和风天气配置
          <a class="ext-link" href="https://console.qweather.com/" target="_blank" rel="noopener noreferrer"
             title="打开和风天气控制台（申请 Key / 查看 API Host）">↗ 控制台</a>
        </div>
        <div class="form-grid">
          <label class="field wide">
            <span>API Host <em>（控制台「设置」页，形如 abc123.qweatherapi.com；旧 devapi.qweather.com 已停用）</em></span>
            <input v-model="form.api_host" type="text" placeholder="abc123.qweatherapi.com" spellcheck="false" />
          </label>
          <label class="field">
            <span>认证方式</span>
            <select v-model="form.auth" class="field-input">
              <option value="key">API Key（简单，先用这个）</option>
              <option value="jwt">JWT（更安全，需 Ed25519 密钥对）</option>
            </select>
          </label>
          <label class="field" v-if="form.auth === 'key'">
            <span>API Key <em>（留空 = 沿用已有）</em>
              <a class="ext-link" href="https://console.qweather.com/" target="_blank" rel="noopener noreferrer"
                 title="前往和风控制台创建 API Key">↗ 获取 Key</a>
            </span>
            <input v-model="form.api_key" type="password" autocomplete="off"
                   :placeholder="view?.api_key_set ? '当前：' + view.api_key + '（留空不覆盖）' : '粘贴和风 Key'" />
          </label>
        </div>

        <div v-if="form.auth === 'jwt'" class="jwt-box">
          <div class="section-label">JWT 参数（私钥不入库，仅在本地生效）</div>
          <div class="form-grid">
            <label class="field"><span>凭据 ID (kid)</span><input v-model="form.key_id" type="text" /></label>
            <label class="field"><span>开发者 ID (iss)</span><input v-model="form.developer_id" type="text" /></label>
            <label class="field"><span>项目 ID (sub)</span><input v-model="form.project_id" type="text" /></label>
            <label class="field wide">
              <span>Ed25519 私钥 PEM <em>（留空 = 沿用已有）</em></span>
              <textarea v-model="form.private_key" rows="3" :placeholder="view?.private_key_set ? '已设置，留空不覆盖' : '-----BEGIN PRIVATE KEY-----…'"></textarea>
            </label>
          </div>
        </div>

        <div class="note">
          <b>申请步骤：</b>注册和风天气控制台 → 项目管理创建项目 → 添加凭据（API KEY 或 JWT）→
          复制「设置」页的 API Host 与凭据值填到上方。免费额度每月 5 万次，个人使用足够。
          Key 与私钥仅保存在本地配置，页面只显示脱敏值；也可用环境变量 <code>QWEATHER_API_KEY</code>。
        </div>
      </template>

      <template v-else>
        <div class="section-label">② Open-Meteo 配置（免密钥）
          <a class="ext-link" href="https://open-meteo.com/en/docs" target="_blank" rel="noopener noreferrer"
             title="查看 Open-Meteo API 文档">↗ API 文档</a>
        </div>
        <div class="form-grid">
          <label class="field wide">
            <span>API 地址 <em>（留空 = 官方 https://api.open-meteo.com；也可填国内反代地址）</em></span>
            <input v-model="form.openmeteo_api_host" type="text" placeholder="https://api.open-meteo.com" spellcheck="false" />
          </label>
        </div>
        <div class="note">
          Open-Meteo 无需注册和密钥，保存后即可查询；实况含温度、体感、湿度、天气现象与风力，预报 3 天。
          天气现象由 WMO 代码映射为中文。免费层限非商用，商用需订阅；如需预警/AQI 等能力请切换为和风天气。
        </div>
      </template>

      <div class="section-label">③ 公共设置</div>
      <div class="form-grid">
        <label class="field">
          <span>兜底城市</span>
          <input v-model="form.default_city" type="text" placeholder="北京" />
        </label>
        <label class="field">
          <span>报时时区 <em>（同时用于 Open-Meteo 预报）</em></span>
          <input v-model="form.timezone" type="text" placeholder="Asia/Shanghai" />
        </label>
      </div>

      <div class="actions">
        <button type="button" class="btn" :disabled="busy" @click="testConn">测试查询</button>
        <button type="button" class="btn primary" :disabled="busy" @click="save">保存并生效</button>
        <select v-model="testProvider" class="city-input" title="测试查询使用的源">
          <option value="">跟随默认源</option>
          <option value="qweather">和风天气</option>
          <option value="openmeteo">Open-Meteo</option>
        </select>
        <input v-model="testCity" class="city-input" type="text" placeholder="测试城市，如 北京" />
        <span v-if="busy" class="busy">处理中…</span>
      </div>

      <div v-if="result" class="result" :class="result.ok ? 'ok' : 'err'">
        <b>{{ result.ok ? '✓' : '✕' }}</b> {{ result.text }}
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
.section-label {
  font-size: 11.5px; font-weight: 650; color: var(--muted);
  letter-spacing: .3px; margin: 18px 0 9px;
}
.source-list { display: grid; grid-template-columns: 1fr 1fr; gap: 12px; }
@media (max-width: 900px) { .source-list, .form-grid { grid-template-columns: 1fr; } }
.source-card {
  display: flex; align-items: flex-start; gap: 10px; cursor: pointer;
  border: 1px solid var(--line); border-radius: 9px; padding: 12px 14px;
  transition: .15s; background: #fff;
}
.source-card:hover { border-color: #93c5fd; }
.source-card.active { border-color: var(--brand); background: #f5f9ff; box-shadow: 0 0 0 2px rgba(37,99,235,.08); }
.source-card input[type="radio"] { margin-top: 3px; accent-color: var(--brand); width: 15px; height: 15px; }
.src-body { flex: 1; min-width: 0; }
.src-title { display: flex; align-items: center; flex-wrap: wrap; gap: 8px; font-size: 13px; }
.src-note { margin-top: 5px; font-size: 11.5px; color: var(--muted); line-height: 1.5; }
.ext-link { display: inline-flex; align-items: center; gap: 3px; margin-left: 6px; color: var(--brand); font-size: 11.5px; text-decoration: none; white-space: nowrap; }
.ext-link:hover { color: #1d4ed8; text-decoration: underline; }
.src-title .ext-link { margin-left: 0; font-size: 12px; }
.default-tag { font-size: 10.5px; color: var(--brand); background: #e8f1ff; border-radius: 4px; padding: 2px 6px; }
.form-grid { display: grid; grid-template-columns: 1fr 1fr; gap: 13px; }
.field { display: flex; flex-direction: column; gap: 5px; font-size: 12.5px; color: var(--muted); }
.field.wide { grid-column: 1 / -1; }
.field em { font-style: normal; font-size: 11px; color: #9ca3af; }
.field input, .field select, .field textarea {
  border: 1px solid var(--line); border-radius: 8px; padding: 9px 11px;
  font-size: 13px; color: var(--ink); font-family: "SF Mono", Consolas, monospace;
  outline: none; transition: .15s; background: #fff;
}
.field input:focus, .field select:focus, .field textarea:focus { border-color: var(--brand); box-shadow: 0 0 0 3px rgba(37,99,235,.1); }
.field-input { width: 100%; }
.jwt-box { margin-top: 10px; padding: 12px 14px; border: 1px dashed var(--line); border-radius: 9px; }
.actions { display: flex; flex-wrap: wrap; align-items: center; gap: 10px; margin-top: 19px; }
.btn { border: 0; background: var(--brand); color: #fff; padding: 9px 16px; border-radius: 8px; font-size: 13px; font-weight: 600; cursor: pointer; }
.btn.primary { background: #0f9d6e; }
.btn:disabled { opacity: .55; cursor: not-allowed; }
.city-input { border: 1px solid var(--line); border-radius: 8px; padding: 9px 11px; font-size: 13px; outline: none; }
.busy { font-size: 12px; color: var(--muted); }
.result { margin-top: 15px; padding: 11px 13px; border-radius: 8px; font-size: 12.5px; line-height: 1.6; word-break: break-all; }
.result.ok { background: #e7f8f1; color: #0b7a55; border: 1px solid #bcebd8; }
.result.err { background: #fef2f2; color: #b91c1c; border: 1px solid #fecaca; }
.result b { margin-right: 5px; }
</style>
