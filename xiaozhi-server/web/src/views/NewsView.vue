<script setup>
import { ref, reactive, computed, onMounted } from 'vue'
import { api } from '../api'

// 新闻数据源配置：通用 RSS/Atom 新闻源。修改后手动保存并热切换。
const form = reactive({
  provider: 'rss',
  feeds: [],
  cache_minutes: 10,
  max_items: 8,
})
const categories = ref(['时政', '国际', '财经', '社会', '体育', '健康', '科技', '娱乐', '教育', '军事', '其他'])
const saving = ref(false)
const syncing = ref(false)
const dirty = ref(false)
const message = ref(null)

// 发现新闻源（内置推荐 RSS 目录）
const discoverQ = ref('')
const discovering = ref(false)
const discoverResults = ref([])
const discoverError = ref('')

// 测试查询
const testCategory = ref('')
const testKeyword = ref('')
const testLimit = ref(5)
const testDetail = ref('summary')
const testing = ref(false)
const testResult = ref(null)
const detailOptions = [
  { value: 'brief', label: '仅标题（最快）' },
  { value: 'summary', label: '标题+导语摘要（默认）' },
  { value: 'full', label: '抓取正文全文（较慢）' },
]

const view = ref(null)
const statusMap = computed(() => {
  const m = {}
  for (const s of view.value?.statuses || []) m[s.url] = s
  return m
})

async function load() {
  try {
    const v = await api.news()
    view.value = v
    form.provider = v.provider || 'rss'
    form.feeds = (v.feeds || []).map((f) => ({ name: f.name || '', url: f.url || '', category: f.category || '' }))
    form.cache_minutes = v.cache_minutes || 10
    form.max_items = v.max_items || 8
    if (Array.isArray(v.categories) && v.categories.length) categories.value = v.categories
    dirty.value = false
  } catch (e) {
    message.value = { ok: false, text: '加载配置失败：' + (e.message || e) }
  }
}

function markDirty() {
  dirty.value = true
  message.value = null
}

function addFeed() {
  form.feeds.push({ name: '', url: '', category: '时政' })
  markDirty()
}

function removeFeed(i) {
  form.feeds.splice(i, 1)
  markDirty()
}

async function save() {
  const feeds = form.feeds
    .map((f) => ({ name: (f.name || '').trim(), url: (f.url || '').trim(), category: (f.category || '').trim() }))
    .filter((f) => f.url)
  if (!feeds.length) {
    message.value = { ok: false, text: '至少填写一个 RSS 订阅源地址' }
    return
  }
  saving.value = true
  message.value = null
  try {
    const r = await api.newsSave({
      provider: form.provider,
      feeds,
      cache_minutes: Number(form.cache_minutes) || 10,
      max_items: Number(form.max_items) || 8,
    })
    if (r.ok) {
      message.value = { ok: true, text: r.message || '已保存并立即生效' }
      await load()
      // 保存后后台刷新一次订阅源状态，不阻塞界面
      syncSources(true)
    } else {
      message.value = { ok: false, text: r.error || '保存失败' }
    }
  } catch (e) {
    message.value = { ok: false, text: '保存失败：' + (e.message || e) }
  } finally {
    saving.value = false
  }
}

async function syncSources(silent) {
  if (syncing.value) return
  syncing.value = true
  if (!silent) message.value = null
  try {
    const r = await api.newsSync()
    if (r.ok) {
      if (view.value) view.value = { ...view.value, statuses: r.statuses || [] }
      if (!silent) {
        message.value = r.failed
          ? { ok: false, text: `同步完成：共 ${r.total} 条可用，${r.failed} 个源抓取失败（见下方红字）` }
          : { ok: true, text: `同步完成：共 ${r.total} 条可用新闻` }
      }
    } else if (!silent) {
      message.value = { ok: false, text: r.error || '同步失败' }
    }
  } catch (e) {
    if (!silent) message.value = { ok: false, text: '同步失败：' + (e.message || e) }
  } finally {
    syncing.value = false
  }
}

async function discover() {
  discovering.value = true
  discoverError.value = ''
  try {
    const r = await api.newsDiscover(discoverQ.value.trim())
    if (r.ok) discoverResults.value = r.results || []
    else discoverError.value = r.error || '搜索失败'
  } catch (e) {
    discoverError.value = '搜索失败：' + (e.message || e)
  } finally {
    discovering.value = false
  }
}

function isAdded(feedUrl) {
  return form.feeds.some((f) => (f.url || '').trim() === feedUrl)
}

function addFromDiscover(item) {
  if (isAdded(item.url)) return
  form.feeds.push({ name: item.name || '', url: item.url, category: item.category || '' })
  markDirty()
  message.value = { ok: true, text: `已添加「${item.name}」，请点击「保存并生效」后使用` }
}

async function testQuery() {
  testing.value = true
  testResult.value = null
  try {
    const r = await api.newsTest({
      category: testCategory.value,
      keyword: testKeyword.value.trim(),
      limit: Number(testLimit.value) || 5,
      detail: testDetail.value,
    })
    testResult.value = r.ok
      ? {
          ok: true, count: r.count || 0, articles: r.articles || [], speech: r.speech || '',
          category: r.category || '', keyword: r.keyword || '', detail: r.detail || testDetail.value,
        }
      : { ok: false, text: r.error || '测试失败' }
  } catch (e) {
    testResult.value = { ok: false, text: '测试失败：' + (e.message || e) }
  } finally {
    testing.value = false
  }
}

function detailLabel(v) {
  return detailOptions.find((d) => d.value === v)?.label || v
}

function scopeLabel(res) {
  if (!res) return '综合'
  const base = res.category || '综合'
  return res.keyword ? `${base} · 关键词「${res.keyword}」` : base
}

onMounted(async () => {
  await load()
  discover()
})
</script>

<template>
  <div class="page">
    <div class="card panel">
      <h2>新闻资讯 <span class="tag">RSS / Atom 订阅源 · 可插拔 provider</span></h2>

      <div class="current-bar">
        <span class="pill" :class="view?.running ? 'on' : 'warn'">
          新闻服务：{{ view?.running ? '已就绪' : view ? '未配置' : '读取中…' }}
        </span>
        <span class="cur-item"><b>订阅源</b> {{ form.feeds.length }} 个</span>
        <span class="cur-item"><b>缓存</b> {{ form.cache_minutes }} 分钟</span>
        <span class="cur-item"><b>单次上限</b> {{ form.max_items }} 条</span>
        <span v-if="dirty" class="saving-tip">有未保存修改</span>
        <span v-else-if="saving" class="saving-tip">保存中…</span>
        <span v-else-if="syncing" class="saving-tip">正在同步订阅源…</span>
      </div>

      <div class="note">
        对设备说「今天有什么新闻」「看点财经新闻」「有没有关于人工智能的新闻」时，会调用 <code>get_news</code> 工具，
        从下面订阅的 RSS/Atom 新闻源聚合最新内容并播报；修改配置后点「保存并生效」立即热更新，无需重启。
      </div>

      <div v-if="message" class="result" :class="message.ok ? 'ok' : 'err'">
        <b>{{ message.ok ? '✓' : '✕' }}</b> {{ message.text }}
      </div>

      <div class="section-label">
        ① 订阅源
        <em class="hint">（支持标准 RSS 2.0 / Atom，如中新网、IT之家、爱范儿、量子位等；分类用于按分类筛选与播报）</em>
      </div>
      <div class="feed-list">
        <div v-if="!form.feeds.length" class="feed-empty">
          还没有订阅源。可在下方「发现新闻源」添加推荐源，或点「添加订阅源」手动填写 RSS 地址。
        </div>
        <div v-for="(f, i) in form.feeds" :key="i" class="feed-row">
          <div class="feed-fields">
            <input v-model="f.name" class="fi name" type="text" placeholder="显示名称" :title="f.name" @input="markDirty" />
            <input v-model="f.category" class="fi cat" type="text" list="news-cat-list" placeholder="默认分类" @input="markDirty" />
            <input v-model="f.url" class="fi url" type="text" placeholder="https://example.com/rss.xml" @input="markDirty" />
            <button type="button" class="btn-icon" title="删除订阅源" @click="removeFeed(i)">✕</button>
          </div>
          <div class="feed-status">
            <template v-if="statusMap[f.url]">
              <span v-if="statusMap[f.url].error" class="st-err">抓取失败：{{ statusMap[f.url].error }}</span>
              <span v-else-if="statusMap[f.url].fetched_at" class="st-ok">
                已缓存 {{ statusMap[f.url].count }} 条可用（原始 {{ statusMap[f.url].total }} 条）
              </span>
              <span v-else class="st-dim">尚未同步</span>
            </template>
            <span v-else class="st-dim">新增或修改后，保存并同步即可看到状态</span>
          </div>
        </div>
        <datalist id="news-cat-list">
          <option v-for="c in categories" :key="c" :value="c" />
        </datalist>
      </div>

      <div class="actions">
        <button type="button" class="btn ghost" @click="addFeed">＋ 添加订阅源</button>
        <button type="button" class="btn primary" :disabled="saving || syncing" @click="save">
          {{ saving ? '保存中…' : '保存并生效' }}
        </button>
        <button type="button" class="btn ghost" :disabled="syncing || !view?.running" @click="syncSources(false)">
          {{ syncing ? '同步中…' : '同步全部源' }}
        </button>
      </div>

      <div class="section-label">
        ② 发现新闻源
        <em class="hint">（内置常用中文新闻 RSS 推荐目录，点击添加后记得保存；也可在上方手动填写任意 RSS 地址）</em>
      </div>
      <div class="actions" style="margin-top: 0">
        <input
          v-model="discoverQ"
          class="city-input"
          style="min-width: 260px"
          type="text"
          placeholder="如：财经 / 科技 / 中新网 / IT之家（留空显示全部）"
          @keyup.enter="discover"
        />
        <button type="button" class="btn" :disabled="discovering" @click="discover">
          {{ discovering ? '搜索中…' : '搜索推荐源' }}
        </button>
      </div>
      <div v-if="discoverError" class="result err"><b>✕</b> {{ discoverError }}</div>
      <div v-if="discoverResults.length" class="disc-list">
        <div v-for="it in discoverResults" :key="it.url" class="disc-row">
          <div class="disc-main">
            <div class="disc-name">
              {{ it.name }}
              <span class="pill cat">{{ it.category }}</span>
              <span class="disc-artist">{{ it.description }}</span>
            </div>
            <div class="disc-url">{{ it.url }}</div>
          </div>
          <button type="button" class="btn small" :disabled="isAdded(it.url)" @click="addFromDiscover(it)">
            {{ isAdded(it.url) ? '已添加' : '添加' }}
          </button>
        </div>
      </div>

      <div class="section-label">
        ③ 测试查询
        <em class="hint">（真实抓取当前订阅源；full 模式会抓取正文，较慢；测试不改运行配置）</em>
      </div>
      <div class="actions" style="margin-top: 0">
        <select v-model="testCategory" class="city-input">
          <option value="">综合最新</option>
          <option v-for="c in categories" :key="c" :value="c">{{ c }}</option>
        </select>
        <input
          v-model="testKeyword"
          class="city-input"
          style="min-width: 200px"
          type="text"
          placeholder="关键词（可留空），如 人工智能"
          @keyup.enter="testQuery"
        />
        <input v-model.number="testLimit" class="city-input short" type="number" min="1" max="20" title="返回条数" />
        <select v-model="testDetail" class="city-input">
          <option v-for="d in detailOptions" :key="d.value" :value="d.value">{{ d.label }}</option>
        </select>
        <button type="button" class="btn" :disabled="testing || !view?.running" @click="testQuery">
          {{ testing ? '查询中…' : '测试查询' }}
        </button>
      </div>

      <div v-if="testResult && !testResult.ok" class="result err"><b>✕</b> {{ testResult.text }}</div>
      <div v-else-if="testResult?.ok" class="test-result ok">
        <div class="test-head">
          成功 · {{ scopeLabel(testResult) }} · {{ testResult.count }} 条 · {{ detailLabel(testResult.detail) }}
        </div>
        <div v-if="!testResult.count" class="st-dim">没有匹配的新闻，换个分类或关键词试试。</div>
        <div v-for="(a, i) in testResult.articles" :key="i" class="news-item">
          <div class="news-top">
            <b class="news-title">
              <a v-if="a.link" :href="a.link" target="_blank" rel="noopener">{{ i + 1 }}. {{ a.title }}</a>
              <span v-else>{{ i + 1 }}. {{ a.title }}</span>
            </b>
            <span class="news-meta">
              <span v-if="a.source" class="pill src">{{ a.source }}</span>
              <span v-if="a.category" class="pill cat">{{ a.category }}</span>
              <span v-if="a.pub_date">{{ a.pub_date }}</span>
            </span>
          </div>
          <div v-if="a.description" class="news-desc">{{ a.description }}</div>
          <div v-if="testResult.detail === 'full' && a.content" class="news-content">{{ a.content }}</div>
        </div>
        <div v-if="testResult.speech" class="speech-preview"><b>播报文案：</b>{{ testResult.speech }}</div>
      </div>

      <div class="note">
        <b>内容与版权说明：</b>新闻内容来自公开 RSS/Atom 订阅源，版权归原发布方所有；请只订阅来源可靠的媒体，
        播报时工具会自动注明来源名称。若要对公众传播，请遵守原媒体的转载许可与稿源署名要求。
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
.saving-tip { font-size: 12px; color: #b45309; }
.section-label {
  font-size: 11.5px; font-weight: 650; color: var(--muted);
  letter-spacing: .3px; margin: 20px 0 9px;
}
.section-label .hint { font-weight: 400; font-size: 11px; color: #9ca3af; }
.note code {
  background: #f1f5f9; padding: 1px 5px; border-radius: 4px;
  font-family: "SF Mono", Consolas, monospace; font-size: 11px;
}

.feed-list { display: flex; flex-direction: column; gap: 9px; }
.feed-empty {
  padding: 14px; border: 1px dashed var(--line); border-radius: 9px;
  font-size: 12.5px; color: var(--muted); background: #fafbfc;
}
.feed-row {
  border: 1px solid var(--line); border-radius: 9px; padding: 10px 12px; background: #fff;
}
.feed-fields { display: flex; gap: 8px; align-items: center; }
.fi {
  border: 1px solid var(--line); border-radius: 7px; padding: 8px 10px;
  font-size: 12.5px; color: var(--ink); outline: none; background: #fff; min-width: 0;
}
.fi:focus { border-color: var(--brand); box-shadow: 0 0 0 3px rgba(37, 99, 235, .1); }
.fi.name { width: 190px; flex: none; }
.fi.cat { width: 100px; flex: none; }
.fi.url { flex: 1; font-family: "SF Mono", Consolas, monospace; font-size: 11.5px; }
.btn-icon {
  flex: none; width: 30px; height: 30px; border: 1px solid var(--line);
  border-radius: 7px; background: #fff; color: #9ca3af; cursor: pointer; font-size: 12px;
}
.btn-icon:hover { color: #b91c1c; border-color: #fecaca; background: #fef2f2; }
.feed-status { margin-top: 7px; font-size: 11.5px; line-height: 1.5; }
.st-ok { color: #0b7a55; }
.st-err { color: #b91c1c; word-break: break-all; }
.st-dim { color: #9ca3af; }

.actions { display: flex; flex-wrap: wrap; align-items: center; gap: 10px; margin-top: 12px; }
.btn {
  border: 0; background: var(--brand); color: #fff; padding: 9px 16px;
  border-radius: 8px; font-size: 13px; font-weight: 600; cursor: pointer;
}
.btn:hover { background: #1d4ed8; }
.btn.primary { background: #0f9d6e; }
.btn.primary:hover { background: #0b8a5f; }
.btn.ghost { background: #fff; color: var(--ink); border: 1px solid var(--line); }
.btn.ghost:hover { background: #f8fafc; }
.btn.small { padding: 6px 12px; font-size: 12px; }
.btn:disabled { opacity: .55; cursor: not-allowed; }
.city-input {
  border: 1px solid var(--line); border-radius: 8px; padding: 9px 11px;
  font-size: 13px; outline: none; background: #fff; color: var(--ink);
}
.city-input.short { width: 80px; }
.city-input:focus { border-color: var(--brand); box-shadow: 0 0 0 3px rgba(37, 99, 235, .1); }

.result {
  margin-top: 12px; padding: 10px 13px; border-radius: 8px;
  font-size: 12.5px; line-height: 1.6; word-break: break-all;
}
.result b { margin-right: 5px; }
.result.ok { background: #e7f8f1; color: #0b7a55; border: 1px solid #bcebd8; }
.result.err { background: #fef2f2; color: #b91c1c; border: 1px solid #fecaca; }

.disc-list {
  margin-top: 10px; border: 1px solid var(--line); border-radius: 9px;
  overflow: hidden; max-height: 300px; overflow-y: auto;
}
.disc-row {
  display: flex; align-items: center; gap: 12px; padding: 9px 12px;
  border-bottom: 1px solid var(--line); background: #fff;
}
.disc-row:last-child { border-bottom: 0; }
.disc-main { flex: 1; min-width: 0; }
.disc-name { font-size: 12.5px; font-weight: 600; color: var(--ink); display: flex; align-items: center; gap: 7px; flex-wrap: wrap; }
.disc-artist { font-weight: 400; color: var(--muted); font-size: 11.5px; }
.disc-url {
  font-size: 11px; color: #9ca3af; margin-top: 2px;
  overflow: hidden; text-overflow: ellipsis; white-space: nowrap;
  font-family: "SF Mono", Consolas, monospace;
}

.test-result { margin-top: 12px; padding: 13px 15px; border-radius: 9px; font-size: 12.5px; }
.test-result.ok { background: #f0fdf9; border: 1px solid #bcebd8; color: var(--ink); }
.test-head { font-weight: 600; color: #0b7a55; margin-bottom: 8px; }
.news-item { padding: 10px 0; border-top: 1px dashed #cfe9dc; }
.news-top { display: flex; align-items: baseline; gap: 10px; flex-wrap: wrap; }
.news-title { font-size: 13px; color: var(--ink); flex: 1; min-width: 240px; }
.news-title a { color: var(--ink); text-decoration: none; }
.news-title a:hover { color: var(--brand); text-decoration: underline; }
.news-meta { display: flex; align-items: center; gap: 8px; flex-wrap: wrap; font-size: 11.5px; color: var(--muted); }
.pill.cat { background: #eef2ff; color: #4338ca; }
.pill.src { background: #ecfeff; color: #0e7490; }
.news-desc { margin-top: 5px; font-size: 12px; color: var(--muted); line-height: 1.6; }
.news-content {
  margin-top: 6px; padding: 8px 10px; background: #fff; border: 1px solid var(--line);
  border-radius: 7px; font-size: 12px; line-height: 1.7; color: var(--ink); white-space: pre-wrap;
}
.speech-preview {
  margin-top: 10px; padding: 9px 11px; background: #fff;
  border: 1px solid var(--line); border-radius: 7px; line-height: 1.7;
}
.speech-preview b { color: var(--muted); margin-right: 6px; }
</style>
