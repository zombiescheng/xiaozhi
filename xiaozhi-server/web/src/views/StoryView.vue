<script setup>
import { ref, reactive, computed, onMounted } from 'vue'
import { api } from '../api'

// 儿童故事数据源配置：播客 RSS 故事源。修改后手动保存并热切换。
const form = reactive({
  provider: 'rss',
  feeds: [],
  cache_minutes: 60,
  max_duration_sec: 900,
  max_size_mb: 30,
})
const view = ref(null)
const categories = ref(['睡前故事', '童话故事', '成语故事', '寓言故事', '神话故事', '科普故事', '绘本故事', '国学启蒙', '其他'])
const saving = ref(false)
const syncing = ref(false)
const dirty = ref(false)
const message = ref(null)

// 发现播客（Apple Podcasts 目录）
const discoverQ = ref('儿童故事')
const discovering = ref(false)
const discoverResults = ref([])
const discoverError = ref('')

// 测试搜索
const testKeyword = ref('')
const testCategory = ref('')
const testLimit = ref(5)
const testing = ref(false)
const testResult = ref(null)
const preview = ref(null)
const previewBusyId = ref('')

const statusMap = computed(() => {
  const m = {}
  for (const s of view.value?.statuses || []) m[s.url] = s
  return m
})

async function load() {
  try {
    const v = await api.story()
    view.value = v
    form.provider = v.provider || 'rss'
    form.feeds = (v.feeds || []).map((f) => ({ name: f.name || '', url: f.url || '', category: f.category || '' }))
    form.cache_minutes = v.cache_minutes || 60
    form.max_duration_sec = v.max_duration_sec || 900
    form.max_size_mb = v.max_size_mb || 30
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
  form.feeds.push({ name: '', url: '', category: '睡前故事' })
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
    const r = await api.storySave({
      provider: form.provider,
      feeds,
      cache_minutes: Number(form.cache_minutes) || 60,
      max_duration_sec: Number(form.max_duration_sec) || 900,
      max_size_mb: Number(form.max_size_mb) || 30,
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
    const r = await api.storySync()
    if (r.ok) {
      if (view.value) view.value = { ...view.value, statuses: r.statuses || [] }
      if (!silent) {
        message.value = r.failed
          ? { ok: false, text: `同步完成：共 ${r.total} 集可用，${r.failed} 个源抓取失败（见下方红字）` }
          : { ok: true, text: `同步完成：共 ${r.total} 集可用故事` }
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
  const q = discoverQ.value.trim()
  if (!q) {
    discoverError.value = '请输入关键词'
    return
  }
  discovering.value = true
  discoverError.value = ''
  discoverResults.value = []
  try {
    const r = await api.storyDiscover(q)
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
  if (isAdded(item.feed_url)) return
  form.feeds.push({ name: item.name || item.artist || '故事播客', url: item.feed_url, category: '' })
  markDirty()
  message.value = { ok: true, text: `已添加《${item.name}》，请点击「保存并生效」后使用` }
}

async function testSearch() {
  testing.value = true
  testResult.value = null
  preview.value = null
  try {
    const r = await api.storyTest({
      keyword: testKeyword.value.trim(),
      category: testCategory.value,
      limit: Number(testLimit.value) || 5,
    })
    testResult.value = r.ok
      ? { ok: true, count: r.count || 0, stories: r.stories || [], speech: r.speech || '', category: r.category, query: r.query }
      : { ok: false, text: r.error || '搜索失败' }
  } catch (e) {
    testResult.value = { ok: false, text: '搜索失败：' + (e.message || e) }
  } finally {
    testing.value = false
  }
}

async function playPreview(st) {
  previewBusyId.value = st.id
  try {
    const r = await api.storyPreview({ id: st.id })
    if (r.ok) {
      preview.value = { id: st.id, url: r.play_url, title: r.title || st.title, album: r.album || st.album }
    } else {
      message.value = { ok: false, text: r.error || '试听失败' }
    }
  } catch (e) {
    message.value = { ok: false, text: '试听失败：' + (e.message || e) }
  } finally {
    previewBusyId.value = ''
  }
}

function fmtDur(sec) {
  if (!sec) return '时长未知'
  const m = Math.floor(sec / 60)
  const s = sec % 60
  return m + ':' + String(s).padStart(2, '0')
}

onMounted(load)
</script>

<template>
  <div class="page">
    <div class="card panel">
      <h2>儿童故事 <span class="tag">播客 RSS 故事源 · 真人录制</span></h2>

      <div class="current-bar">
        <span class="pill" :class="view?.running ? 'on' : 'warn'">
          故事服务：{{ view?.running ? '已就绪' : view ? '未配置' : '读取中…' }}
        </span>
        <span class="cur-item"><b>订阅源</b> {{ form.feeds.length }} 个</span>
        <span class="cur-item"><b>缓存</b> {{ form.cache_minutes }} 分钟</span>
        <span class="cur-item"><b>单集上限</b> {{ Math.round((Number(form.max_duration_sec) || 900) / 60) }} 分钟 / {{ form.max_size_mb }} MB</span>
        <span v-if="dirty" class="saving-tip">有未保存修改</span>
        <span v-else-if="saving" class="saving-tip">保存中…</span>
        <span v-else-if="syncing" class="saving-tip">正在同步订阅源…</span>
      </div>

      <div class="note">
        对设备说「讲个睡前故事」「讲个成语故事」「再讲一个」时，会调用 <code>tell_story</code> 工具，
        从下面订阅的播客 RSS 里挑选真人录制好的故事音频并直接播放；AI 只负责挑故事和串场，不现编故事内容。
        首次搜索或点击「同步全部源」时会抓取音频列表并缓存，修改配置后点「保存并生效」立即热更新，无需重启。
      </div>

      <div v-if="message" class="result" :class="message.ok ? 'ok' : 'err'">
        <b>{{ message.ok ? '✓' : '✕' }}</b> {{ message.text }}
      </div>

      <div class="section-label">
        ① 订阅源
        <em class="hint">（支持喜马拉雅专辑 RSS、荔枝 RSS、小宇宙等标准播客 RSS；分类用于给该源故事做兜底归类）</em>
      </div>
      <div class="feed-list">
        <div v-if="!form.feeds.length" class="feed-empty">
          还没有订阅源。可在下方「发现播客」搜索添加，或点「添加订阅源」手动填写 RSS 地址。
        </div>
        <div v-for="(f, i) in form.feeds" :key="i" class="feed-row">
          <div class="feed-fields">
            <input v-model="f.name" class="fi name" type="text" placeholder="显示名称" :title="f.name" @input="markDirty" />
            <input v-model="f.category" class="fi cat" type="text" list="story-cat-list" placeholder="默认分类" @input="markDirty" />
            <input v-model="f.url" class="fi url" type="text" placeholder="https://www.ximalaya.com/album/xxxx.xml" @input="markDirty" />
            <button type="button" class="btn-icon" title="删除订阅源" @click="removeFeed(i)">✕</button>
          </div>
          <div class="feed-status">
            <template v-if="statusMap[f.url]">
              <span v-if="statusMap[f.url].error" class="st-err">抓取失败：{{ statusMap[f.url].error }}</span>
              <span v-else-if="statusMap[f.url].fetched_at" class="st-ok">
                已缓存 {{ statusMap[f.url].count }} 集可用（原始 {{ statusMap[f.url].total }} 集）
              </span>
              <span v-else class="st-dim">尚未同步</span>
            </template>
            <span v-else class="st-dim">新增或修改后，保存并同步即可看到状态</span>
          </div>
        </div>
        <datalist id="story-cat-list">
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
        ② 发现播客
        <em class="hint">（通过 Apple Podcasts 公开目录搜索中文儿童故事播客，取回其 RSS 地址；添加前请自行确认内容与版权）</em>
      </div>
      <div class="actions" style="margin-top: 0">
        <input
          v-model="discoverQ"
          class="city-input"
          style="min-width: 260px"
          type="text"
          placeholder="如：儿童故事 / 睡前故事 / 成语故事"
          @keyup.enter="discover"
        />
        <button type="button" class="btn" :disabled="discovering" @click="discover">
          {{ discovering ? '搜索中…' : '搜索播客' }}
        </button>
      </div>
      <div v-if="discoverError" class="result err"><b>✕</b> {{ discoverError }}</div>
      <div v-if="discoverResults.length" class="disc-list">
        <div v-for="it in discoverResults" :key="it.feed_url" class="disc-row">
          <div class="disc-main">
            <div class="disc-name">
              {{ it.name }}
              <span class="disc-artist">{{ it.artist }}</span>
              <span v-if="it.track_count" class="disc-count">{{ it.track_count }} 集</span>
            </div>
            <div class="disc-url">{{ it.feed_url }}</div>
          </div>
          <button type="button" class="btn small" :disabled="isAdded(it.feed_url)" @click="addFromDiscover(it)">
            {{ isAdded(it.feed_url) ? '已添加' : '添加' }}
          </button>
        </div>
      </div>

      <div class="section-label">
        ③ 测试搜索与试听
        <em class="hint">（真实查询当前故事库，首次会拉取订阅源；试听走本机拉流代理）</em>
      </div>
      <div class="actions" style="margin-top: 0">
        <input
          v-model="testKeyword"
          class="city-input"
          style="min-width: 240px"
          type="text"
          placeholder="关键词，如 恐龙 / 公主 / 安徒生（可留空）"
          @keyup.enter="testSearch"
        />
        <select v-model="testCategory" class="city-input">
          <option value="">全部分类</option>
          <option v-for="c in categories" :key="c" :value="c">{{ c }}</option>
        </select>
        <input v-model.number="testLimit" class="city-input short" type="number" min="1" max="20" title="返回条数" />
        <button type="button" class="btn" :disabled="testing || !view?.running" @click="testSearch">
          {{ testing ? '搜索中…' : '测试搜索' }}
        </button>
      </div>

      <div v-if="testResult && !testResult.ok" class="result err"><b>✕</b> {{ testResult.text }}</div>
      <div v-else-if="testResult?.ok" class="test-result ok">
        <div class="test-head">
          找到 {{ testResult.count }} 集故事
          <span v-if="testResult.speech" class="speech-inline">播报示例：{{ testResult.speech }}</span>
        </div>
        <div v-if="!testResult.count" class="st-dim">没有匹配的故事，换个关键词或分类试试。</div>
        <div v-for="s in testResult.stories" :key="s.id" class="story-item">
          <div class="story-top">
            <b class="story-title">{{ s.title }}</b>
            <span class="story-meta">
              <span class="pill cat">{{ s.category }}</span>
              <span>{{ s.album }}</span>
              <span>{{ fmtDur(s.duration_sec) }}</span>
              <span v-if="s.pub_date">{{ s.pub_date }}</span>
            </span>
            <button type="button" class="btn small" :disabled="previewBusyId === s.id" @click="playPreview(s)">
              {{ previewBusyId === s.id ? '准备中…' : '试听' }}
            </button>
          </div>
          <div v-if="s.description" class="story-desc">{{ s.description }}</div>
        </div>
        <div v-if="preview" class="preview-box">
          <div class="preview-title">正在试听：《{{ preview.title }}》 <span class="st-dim">{{ preview.album }}</span></div>
          <audio :key="preview.url" :src="preview.url" controls autoplay style="width: 100%"></audio>
        </div>
      </div>

      <div class="note">
        <b>内容与版权说明：</b>故事音频来自公开播客 RSS，由主播/版权方提供；请只订阅内容适合儿童、来源可靠的播客，
        不要批量下载或二次分发。单集超过「时长/大小上限」会被自动跳过，避免超长音频拖慢设备端转码。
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
.fi.name { width: 230px; flex: none; }
.fi.cat { width: 110px; flex: none; }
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

.disc-list { margin-top: 10px; border: 1px solid var(--line); border-radius: 9px; overflow: hidden; }
.disc-row {
  display: flex; align-items: center; gap: 12px; padding: 9px 12px;
  border-bottom: 1px solid var(--line); background: #fff;
}
.disc-row:last-child { border-bottom: 0; }
.disc-main { flex: 1; min-width: 0; }
.disc-name { font-size: 12.5px; font-weight: 600; color: var(--ink); }
.disc-artist { font-weight: 400; color: var(--muted); margin-left: 6px; }
.disc-count { font-weight: 400; color: #9ca3af; margin-left: 6px; font-size: 11px; }
.disc-url {
  font-size: 11px; color: #9ca3af; margin-top: 2px;
  overflow: hidden; text-overflow: ellipsis; white-space: nowrap;
  font-family: "SF Mono", Consolas, monospace;
}

.test-result { margin-top: 12px; padding: 13px 15px; border-radius: 9px; font-size: 12.5px; }
.test-result.ok { background: #f0fdf9; border: 1px solid #bcebd8; color: var(--ink); }
.test-head { font-weight: 600; color: #0b7a55; margin-bottom: 8px; }
.speech-inline { font-weight: 400; color: var(--muted); margin-left: 8px; }
.story-item { padding: 10px 0; border-top: 1px dashed #cfe9dc; }
.story-top { display: flex; align-items: center; gap: 10px; flex-wrap: wrap; }
.story-title { font-size: 13px; color: var(--ink); }
.story-meta {
  flex: 1; display: flex; align-items: center; gap: 8px; flex-wrap: wrap;
  font-size: 11.5px; color: var(--muted); min-width: 0;
}
.pill.cat { background: #eef2ff; color: #4338ca; }
.story-desc { margin-top: 5px; font-size: 12px; color: var(--muted); line-height: 1.6; }
.preview-box {
  margin-top: 10px; padding: 10px 12px; background: #fff;
  border: 1px solid var(--line); border-radius: 8px;
}
.preview-title { font-size: 12px; color: var(--ink); margin-bottom: 7px; }
</style>
