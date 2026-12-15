<script setup>
import { ref, onMounted } from 'vue'
import { api } from '../api'

const status = ref({ online: false, configured: false })
const streams = ref([])
const keyword = ref('稻香')
const results = ref([])
const searching = ref(false)
const searchMsg = ref('')
const msg = ref('')

async function load() {
  try {
    const [st, stm] = await Promise.all([api.musicStatus(), api.musicStreams()])
    status.value = st
    streams.value = stm.streams || []
  } catch (e) {
    msg.value = '加载失败：' + e.message
  }
}

async function doSearch() {
  if (!keyword.value.trim()) return
  searching.value = true
  searchMsg.value = ''
  try {
    const r = await api.musicSearch(keyword.value.trim())
    if (r.ok) {
      results.value = r.songs || []
      searchMsg.value = `命中 ${r.count} 首`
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

onMounted(load)
</script>

<template>
  <div>
    <div class="cards">
      <div class="card stat">
        <div class="lab">♫ 音源服务</div>
        <div class="val" :style="{ color: status.online ? 'var(--up)' : 'var(--err)' }">
          {{ status.online ? '在线' : (status.configured ? '离线' : '未配置') }}
        </div>
        <div class="foot">{{ (status.health?.platforms || []).join(' / ') || '启动 music-source 服务' }}</div>
      </div>
      <div class="card stat">
        <div class="lab">⚒ 音乐工具</div>
        <div class="val" :style="{ color: status.tool_enabled ? 'var(--up)' : 'var(--warn)' }">
          {{ status.tool_enabled ? '已启用' : '未启用' }}
        </div>
        <div class="foot">music_play function_call</div>
      </div>
      <div class="card stat">
        <div class="lab">▤ 播放会话</div>
        <div class="val">{{ streams.length }}<small>首</small></div>
        <div class="foot">缓存有效期内的可播地址</div>
      </div>
      <div class="card stat">
        <div class="lab">♪ 默认音质</div>
        <div class="val" style="font-size:22px">{{ status.quality || '-' }}</div>
        <div class="foot">128k / 320k / flac</div>
      </div>
    </div>

    <div class="grid2">
      <div class="card panel">
        <h2>音源搜索测试 <span class="tag">实时</span></h2>
        <div class="filters">
          <input v-model="keyword" @keyup.enter="doSearch" class="input" placeholder="输入歌名或歌手" />
          <button class="btn" @click="doSearch" :disabled="searching">
            {{ searching ? '搜索中…' : '搜索' }}
          </button>
        </div>
        <div v-if="searchMsg" class="hint">{{ searchMsg }}</div>
        <div v-if="results.length" class="song-list">
          <div v-for="s in results" :key="s.id" class="song-row">
            <span class="song-name">{{ s.name }}</span>
            <span class="song-singer">{{ s.singer }}</span>
            <span class="pill">{{ s.source }}</span>
          </div>
        </div>
        <div v-else class="empty" style="padding:18px">
          <span class="sub">搜一首歌，验证音源链路是否正常</span>
        </div>
      </div>

      <div class="card panel">
        <h2>当前播放会话</h2>
        <div v-if="streams.length === 0" class="empty" style="padding:18px">
          <span class="sub">设备点歌后会在这里出现拉流会话</span>
        </div>
        <div v-else>
          <div v-for="p in streams" :key="p.id" class="stream-row">
            <div>
              <b>{{ p.name }}</b> <span class="sub">- {{ p.singer }}</span>
            </div>
            <div class="sub">{{ p.source }} · {{ p.quality }} · 命中 {{ p.hits }} 次</div>
            <code class="stream-url">/api/stream/{{ p.id }}</code>
          </div>
        </div>
      </div>
    </div>

    <div class="card panel">
      <h2>链路与固件说明</h2>
      <div class="note">
        <b>当前链路</b>：你说「播放稻香」→ LLM 调用 <code>music_play</code> 工具 → 音源服务搜索并解析直链 →
        后台缓存直链、下发 <code>/api/stream/&#123;id&#125;</code> 给设备 → 设备从后台拉流播放。<br />
        <b>设备侧要求</b>：ESP32 需烧录支持 <code>play_url</code> 的音乐固件（xiaozhi-esp32-music-player），
        建议 PSRAM ≥ 8MB。M1/M2 阶段用现有官方固件即可，M3 播放才需要重烧。<br />
        <b>音源自由</b>：在左侧「自定义源管理」页可上传脚本 / URL 导入、批量启用禁用，无需重启即时生效；解析顺序为「外部源 → 自定义源 → 网易官方」。<br />
        <b>启动音源服务</b>：<code>cd music-source && node server.mjs</code>（或双击「启动音源服务.bat」），端口 8010。
      </div>
      <div v-if="msg" class="hint">{{ msg }}</div>
    </div>
  </div>
</template>

<style scoped>
.input { border: 1px solid var(--line); border-radius: 8px; padding: 9px 12px; font-size: 13px; background: #fff; color: var(--ink); }
.input:focus { outline: 2px solid var(--brand-soft); border-color: var(--brand); }
.filters { display: flex; gap: 10px; margin-bottom: 12px; }
.filters .input { flex: 1; }
.hint { font-size: 12px; color: var(--brand); margin-bottom: 12px; }
.song-list { max-height: 260px; overflow-y: auto; }
.song-row { display: flex; align-items: center; gap: 9px; padding: 8px 0; border-bottom: 1px solid #f1f3f7; font-size: 13px; }
.song-row:last-child { border-bottom: 0; }
.song-name { font-weight: 600; flex: 1; }
.song-singer { color: var(--muted); }
.stream-row { padding: 9px 0; border-bottom: 1px solid #f1f3f7; font-size: 13px; }
.stream-row:last-child { border-bottom: 0; }
.stream-url { display: inline-block; margin-top: 5px; color: var(--brand); }
</style>
