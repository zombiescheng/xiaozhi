<script setup>
import { ref, computed, onMounted, onUnmounted, watch } from 'vue'
import { api } from '../api'
import EChart from '../components/EChart.vue'

// 范围：最近一次 / 最近十次 / 全部
const scope = ref('last10')
const data = ref(null)
const msg = ref('')
const loading = ref(false)
let timer = null

const scopes = [
  { key: 'last1', label: '最近一次', hint: '上一轮对话' },
  { key: 'last10', label: '最近 10 次', hint: '滑动窗口' },
  { key: 'all', label: '全部对话', hint: '内存保留上限内' },
]

async function load() {
  loading.value = true
  try {
    data.value = await api.performance(scope.value)
    msg.value = ''
  } catch (e) {
    msg.value = '加载失败：' + e.message
  } finally {
    loading.value = false
  }
}

watch(scope, load)
onMounted(() => { load(); timer = setInterval(load, 3000) })
onUnmounted(() => clearInterval(timer))

function ms(v) {
  if (v === undefined || v === null) return '—'
  if (v >= 1000) return (v / 1000).toFixed(2) + 's'
  return v + 'ms'
}
function num(v, digits = 1) {
  if (v === undefined || v === null) return '—'
  return Number(v).toFixed(digits)
}
function groupColor(g) {
  return { '汇总': '#dc2626', 'ASR': '#2563eb', '前置': '#9ca3af', 'LLM': '#7c3aed', 'TTS': '#0e9f6e', '下发': '#0891b2' }[g] || '#6b7280'
}

// 阶段统计行（带占比）
const stageRows = computed(() => {
  if (!data.value) return []
  const metas = data.value.stage_metas || []
  const stages = data.value.stages || {}
  const totalAvg = stages.total?.avg || 0
  return metas.map(m => {
    const st = stages[m.key] || { count: 0, avg: 0, min: 0, max: 0, p50: 0, p90: 0, stdev: 0 }
    return {
      ...m,
      stat: st,
      share: m.key === 'total' || totalAvg === 0 ? 100 : Math.min(100, (st.avg / totalAvg) * 100),
      width: totalAvg === 0 ? 0 : Math.min(100, (st.avg / totalAvg) * 100),
    }
  })
})

// 瓶颈诊断文案
const diagnosis = computed(() => {
  const d = data.value
  if (!d || !d.timing_count) return null
  const labelMap = { asr: '语音识别', llm_first: 'LLM 首字', tool: '工具调用', tts_first: 'TTS 首帧', tts_synth: 'TTS 合成', send: '音频下发' }
  const advice = {
    asr: 'ASR 是瓶颈，检查 sherpa 服务负载或换更快识别模型。',
    llm_first: 'LLM 首字是瓶颈，考虑换更快的模型或加相似问缓存。',
    tool: '工具调用是瓶颈，检查天气/音源等外部接口的响应时间。',
    tts_first: 'TTS 首帧是瓶颈，edge-tts 每句建连开销大，考虑连接复用或本地 TTS。',
    tts_synth: 'TTS 合成是瓶颈，edge-tts 在线合成慢且波动大，考虑流式复用或本地引擎。',
    send: '下发是瓶颈，主要是 60ms/帧的播放节奏，属正常播放时长。',
  }
  return {
    key: d.bottleneck,
    label: labelMap[d.bottleneck] || d.bottleneck,
    ms: d.bottleneck_ms,
    advice: advice[d.bottleneck] || '',
  }
})

// ---------- ECharts 图表配置 ----------
const gridColor = '#eef1f5'
const axisLabel = { color: '#9ca3af', fontSize: 10 }
const tipStyle = { backgroundColor: 'rgba(255,255,255,.98)', borderColor: '#e5e9f0', borderWidth: 1, textStyle: { color: '#1f2430', fontSize: 12 }, extraCssText: 'box-shadow:0 4px 16px rgba(16,24,40,.12);border-radius:8px;' }
const legendStyle = { textStyle: { color: '#6b7280', fontSize: 11 }, icon: 'roundRect', itemWidth: 12, itemHeight: 8 }

// 1. 耗时趋势折线（替换原 SVG）
const trendSeries = [
  { key: 'total', name: '总耗时', color: '#dc2626' },
  { key: 'tts', name: 'TTS 合成', color: '#0e9f6e' },
  { key: 'llm', name: 'LLM 首字', color: '#7c3aed' },
  { key: 'asr', name: 'ASR', color: '#2563eb' },
]
const trendOption = computed(() => {
  const trend = data.value?.trend || []
  return {
    animationDuration: 400,
    color: trendSeries.map(s => s.color),
    tooltip: {
      ...tipStyle, trigger: 'axis',
      axisPointer: { type: 'line', lineStyle: { color: '#cbd5e1', type: 'dashed' } },
      formatter: params => {
        if (!params?.length) return ''
        const i = params[0].dataIndex
        const p = trend[i] || {}
        let h = `<b>${p.time || ''}</b>`
        if (p.user_text) h += `<br/><span style="color:#6b7280">“${p.user_text}”</span>`
        params.forEach(x => { h += `<br/>${x.marker} ${x.seriesName}: <b>${ms(x.value)}</b>` })
        if (p.flag) h += `<br/><span style="color:#d97706">${p.flag}</span>`
        return h
      },
    },
    legend: { ...legendStyle, data: trendSeries.map(s => s.name), top: 0 },
    grid: { left: 52, right: 18, top: 34, bottom: 52 },
    xAxis: { type: 'category', boundaryGap: false, data: trend.map(p => p.time), axisLine: { lineStyle: { color: gridColor } }, axisLabel: { ...axisLabel, hideOverlap: true } },
    yAxis: { type: 'value', name: '耗时', nameTextStyle: { color: '#9ca3af', fontSize: 10 }, splitLine: { lineStyle: { color: gridColor } }, axisLabel: { ...axisLabel, formatter: v => v >= 1000 ? (v / 1000) + 's' : v } },
    dataZoom: [
      { type: 'inside', throttle: 50 },
      { type: 'slider', height: 16, bottom: 8, borderColor: gridColor, fillerColor: 'rgba(37,99,235,.12)', handleStyle: { color: '#2563eb' }, textStyle: { color: '#9ca3af', fontSize: 9 }, dataBackground: { lineStyle: { color: '#cbd5e1' }, areaStyle: { color: '#eef1f5' } } },
    ],
    // 旧记录没有分段数据，只显示总耗时曲线，避免出现四条贴着 0 的干扰线
    series: trendSeries.filter(s => s.key === 'total' || (data.value?.timing_count || 0) > 0).map(s => ({
      name: s.name, type: 'line', smooth: 0.25, symbol: 'circle', symbolSize: 5,
      showSymbol: trend.length <= 30, lineStyle: { width: 2 }, emphasis: { focus: 'series' },
      data: trend.map(p => p[s.key] || 0),
    })),
  }
})

// 2. 各环节平均耗时占比环形图
const shareOption = computed(() => {
  const st = data.value?.stages || {}
  const parts = [
    { name: '语音识别', key: 'asr', color: '#2563eb' },
    { name: '消息组包', key: 'build', color: '#9ca3af' },
    { name: 'LLM 全程', key: 'llm_total', color: '#7c3aed' },
    { name: '工具调用', key: 'tool', color: '#db2777' },
    { name: 'TTS 合成', key: 'tts_synth', color: '#0e9f6e' },
    { name: '音频下发', key: 'send', color: '#0891b2' },
  ].filter(p => (st[p.key]?.avg || 0) > 0)
  const sum = parts.reduce((a, p) => a + (st[p.key].avg || 0), 0)
  return {
    animationDuration: 400,
    color: parts.map(p => p.color),
    tooltip: { ...tipStyle, trigger: 'item', formatter: p => `${p.marker} ${p.name}<br/><b>${ms(p.value)}</b> (${p.percent}%)` },
    legend: { ...legendStyle, orient: 'vertical', right: 8, top: 'center', formatter: name => { const p = parts.find(x => x.name === name); return `${name}  ${p ? num((st[p.key].avg / sum) * 100, 0) + '%' : ''}` } },
    graphic: [{ type: 'text', left: '33%', top: '46%', style: { text: ms(sum), fill: '#1f2430', fontSize: 22, fontWeight: 700, textAlign: 'center' } }, { type: 'text', left: '33%', top: '56%', style: { text: '累计耗时', fill: '#9ca3af', fontSize: 11, textAlign: 'center' } }],
    series: [{
      type: 'pie', radius: ['50%', '72%'], center: ['33%', '52%'], avoidLabelOverlap: true,
      itemStyle: { borderColor: '#fff', borderWidth: 2 }, label: { show: false }, labelLine: { show: false },
      data: parts.map(p => ({ name: p.name, value: st[p.key].avg || 0 })),
    }],
  }
})

// 3. 主要阶段分位数对比柱状图（avg / P50 / P90）
const quantileKeys = [
  { key: 'asr', label: '语音识别' }, { key: 'llm_first', label: 'LLM首字' },
  { key: 'tool', label: '工具' }, { key: 'tts_first', label: 'TTS首帧' },
  { key: 'tts_synth', label: 'TTS合成' }, { key: 'send', label: '下发' },
]
const quantileOption = computed(() => {
  const st = data.value?.stages || {}
  const keys = quantileKeys.filter(k => (st[k.key]?.count || 0) > 0)
  return {
    animationDuration: 400,
    color: ['#2563eb', '#0e9f6e', '#f59e0b'],
    tooltip: { ...tipStyle, trigger: 'axis', axisPointer: { type: 'shadow' }, formatter: params => { let h = `<b>${params[0].axisValue}</b>`; params.forEach(x => { h += `<br/>${x.marker} ${x.seriesName}: <b>${ms(x.value)}</b>` }); return h } },
    legend: { ...legendStyle, data: ['平均', 'P50 中位数', 'P90'], top: 0 },
    grid: { left: 52, right: 16, top: 34, bottom: 28 },
    xAxis: { type: 'category', data: keys.map(k => k.label), axisLine: { lineStyle: { color: gridColor } }, axisLabel: { ...axisLabel, interval: 0 } },
    yAxis: { type: 'value', splitLine: { lineStyle: { color: gridColor } }, axisLabel: { ...axisLabel, formatter: v => v >= 1000 ? (v / 1000) + 's' : v } },
    series: [
      { name: '平均', type: 'bar', data: keys.map(k => st[k.key].avg), barMaxWidth: 22, itemStyle: { borderRadius: [3, 3, 0, 0] } },
      { name: 'P50 中位数', type: 'bar', data: keys.map(k => st[k.key].p50), barMaxWidth: 22, itemStyle: { borderRadius: [3, 3, 0, 0] } },
      { name: 'P90', type: 'bar', data: keys.map(k => st[k.key].p90), barMaxWidth: 22, itemStyle: { borderRadius: [3, 3, 0, 0] } },
    ],
  }
})

// 4. 逐轮阶段构成堆叠柱状图
const stackOption = computed(() => {
  const trend = data.value?.trend || []
  const defs = [
    { key: 'asr', name: 'ASR', color: '#2563eb' },
    { key: 'llm', name: 'LLM首字', color: '#7c3aed' },
    { key: 'tts', name: 'TTS合成', color: '#0e9f6e' },
    { key: 'send', name: '下发', color: '#0891b2' },
  ]
  return {
    animationDuration: 400,
    color: defs.map(d => d.color),
    tooltip: { ...tipStyle, trigger: 'axis', axisPointer: { type: 'shadow' }, formatter: params => { let h = `<b>第 ${params[0].dataIndex + 1} 轮</b>`; let s = 0; params.forEach(x => { s += x.value || 0; h += `<br/>${x.marker} ${x.seriesName}: <b>${ms(x.value)}</b>` }); h += `<br/>累计 <b>${ms(s)}</b>`; return h } },
    legend: { ...legendStyle, data: defs.map(d => d.name), top: 0 },
    grid: { left: 52, right: 16, top: 34, bottom: 28 },
    xAxis: { type: 'category', data: trend.map((_, i) => String(i + 1)), axisLine: { lineStyle: { color: gridColor } }, axisLabel: { ...axisLabel } },
    yAxis: { type: 'value', splitLine: { lineStyle: { color: gridColor } }, axisLabel: { ...axisLabel, formatter: v => v >= 1000 ? (v / 1000) + 's' : v } },
    series: defs.map(d => ({ name: d.name, type: 'bar', stack: 'seg', barMaxWidth: 26, emphasis: { focus: 'series' }, data: trend.map(p => p[d.key] || 0) })),
  }
})

const hasTrend = computed(() => (data.value?.trend || []).length > 0)
const hasSegments = computed(() => (data.value?.timing_count || 0) > 0)
</script>

<template>
  <div class="perf">
    <!-- 头部：范围切换 -->
    <div class="head">
      <div>
        <h2>对话性能分析</h2>
        <div class="subtitle">统计每轮对话 ASR / LLM / TTS 各阶段耗时，数据来自真实对话埋点</div>
      </div>
      <div class="scope-switch">
        <button
          v-for="s in scopes" :key="s.key"
          :class="{ on: scope === s.key }"
          :title="s.hint"
          @click="scope = s.key"
        >{{ s.label }}</button>
      </div>
    </div>

    <div v-if="msg" class="empty">{{ msg }}</div>
    <template v-else-if="data">
      <!-- 概览卡片 -->
      <div class="cards">
        <div class="card stat">
          <div class="lab">端到端平均</div>
          <div class="val">{{ ms(data.stages?.total?.avg) }}</div>
          <div class="foot">P90 {{ ms(data.stages?.total?.p90) }} · 波动 ±{{ ms(data.stages?.total?.stdev) }}</div>
        </div>
        <div class="card stat">
          <div class="lab">首响平均 <span class="tag">开口前等待</span></div>
          <div class="val">{{ ms(data.stages?.first_response?.avg) }}</div>
          <div class="foot">识别 + LLM首字 + TTS首帧</div>
        </div>
        <div class="card stat">
          <div class="lab">LLM 首字</div>
          <div class="val">{{ ms(data.stages?.llm_first?.avg) }}</div>
          <div class="foot">范围 {{ ms(data.stages?.llm_first?.min) }} ~ {{ ms(data.stages?.llm_first?.max) }}</div>
        </div>
        <div class="card stat">
          <div class="lab">TTS 合成</div>
          <div class="val">{{ ms(data.stages?.tts_synth?.avg) }}</div>
          <div class="foot">平均 {{ num(data.sentence_count, 1) }} 句 · 波动 ±{{ ms(data.stages?.tts_synth?.stdev) }}</div>
        </div>
        <div class="card stat">
          <div class="lab">样本 / 有效</div>
          <div class="val">{{ data.sample_count }}<small>/ {{ data.timing_count }} 轮</small></div>
          <div class="foot">打断率 {{ num(data.interrupt_rate * 100, 0) }}%</div>
        </div>
      </div>

      <!-- 瓶颈诊断 -->
      <div v-if="diagnosis" class="diag">
        <div class="diag-icon">⚠</div>
        <div>
          <b>瓶颈：{{ diagnosis.label }}（平均 {{ ms(diagnosis.ms) }}）</b>
          <div class="sub">{{ diagnosis.advice }}</div>
        </div>
      </div>
      <div v-else class="diag muted">
        <div class="diag-icon">◷</div>
        <div><b>暂无完整耗时数据</b><div class="sub">历史记录中没有分段埋点，进行一轮对话后将自动出现（老记录仅计入总耗时）。</div></div>
      </div>

      <!-- 可视化图表区：旧记录也显示总耗时趋势；无分段数据时给出明确提示 -->
      <template v-if="hasTrend">
        <div class="panel card">
          <h2>耗时趋势 <span class="tag">每轮对话 · 可缩放 / 悬停看明细</span></h2>
          <EChart :option="trendOption" height="330px" />
          <div v-if="!hasSegments" class="note">
            当前历史为旧格式，仅能显示「总耗时」曲线。完成一轮新对话后，会自动补齐 ASR / LLM / TTS 分段曲线。
          </div>
        </div>

        <template v-if="hasSegments">
          <div class="grid2">
            <div class="panel card">
              <h2>各环节耗时占比 <span class="tag">累计口径</span></h2>
              <EChart :option="shareOption" height="290px" />
              <div class="note">各环节耗时独立统计，TTS 与下发并行，累计值可能大于端到端总耗时。</div>
            </div>
            <div class="panel card">
              <h2>分位数对比 <span class="tag">平均 / P50 / P90</span></h2>
              <EChart :option="quantileOption" height="290px" />
              <div class="note">P90 与平均差距越大，说明该阶段耗时越不稳定。</div>
            </div>
          </div>

          <div class="panel card">
            <h2>逐轮阶段构成 <span class="tag">堆叠 · 累计口径</span></h2>
            <EChart :option="stackOption" height="290px" />
          </div>
        </template>
        <div v-else class="panel card chart-empty">
          <h2>分段可视化</h2>
          <div class="big">◫</div>
          <div>暂无分段耗时数据：当前历史为旧格式，只记录了总耗时。完成一轮新对话后，这里会显示环节占比、分位数对比和逐轮构成图。</div>
        </div>
      </template>

      <!-- 阶段耗时明细表 -->
      <div class="panel card">
        <h2>各阶段耗时明细 <span class="tag">{{ data.sample_count }} 轮样本</span></h2>
        <table>
          <thead>
            <tr>
              <th>阶段</th><th>分组</th><th>样本</th><th>平均</th><th>中位数 P50</th>
              <th>P90</th><th>最小</th><th>最大</th><th>标准差</th><th>占总耗时</th>
            </tr>
          </thead>
          <tbody>
            <tr v-for="row in stageRows" :key="row.key" :class="{ summary: row.group === '汇总' }">
              <td>
                <span class="dot-color" :style="{ background: row.color }"></span>
                <b>{{ row.label }}</b>
              </td>
              <td><span class="pill" :style="{ background: groupColor(row.group) + '18', color: groupColor(row.group) }">{{ row.group }}</span></td>
              <td class="mono">{{ row.stat.count }}</td>
              <td class="mono strong">{{ ms(row.stat.avg) }}</td>
              <td class="mono">{{ ms(row.stat.p50) }}</td>
              <td class="mono">{{ ms(row.stat.p90) }}</td>
              <td class="mono dim">{{ ms(row.stat.min) }}</td>
              <td class="mono dim">{{ ms(row.stat.max) }}</td>
              <td class="mono dim">{{ ms(row.stat.stdev) }}</td>
              <td>
                <div class="share-cell">
                  <span class="mono">{{ row.group === '汇总' ? '—' : num(row.share, 1) + '%' }}</span>
                  <div class="bar" v-if="row.group !== '汇总'"><i :style="{ width: row.width + '%', background: row.color }"></i></div>
                </div>
              </td>
            </tr>
          </tbody>
        </table>
        <div class="note">
          <b>首响</b> = 语音识别 + LLM 首字 + TTS 首帧，是用户感知的"开口前等待"。
          <b>音频下发</b>含 60ms/帧的播放节奏，属于必要的播放时长，不是计算瓶颈。
        </div>
      </div>

      <div class="grid2">
        <!-- 工具耗时 -->
        <div class="panel card" v-if="data.tools?.length">
          <h2>工具调用耗时</h2>
          <table>
            <thead><tr><th>工具</th><th>次数</th><th>平均</th><th>最大</th></tr></thead>
            <tbody>
              <tr v-for="t in data.tools" :key="t.name">
                <td><b>{{ t.name }}</b></td><td class="mono">{{ t.count }}</td>
                <td class="mono strong">{{ ms(t.avg) }}</td><td class="mono dim">{{ ms(t.max) }}</td>
              </tr>
            </tbody>
          </table>
        </div>

        <!-- 平均结构指标 -->
        <div class="panel card">
          <h2>平均结构</h2>
          <div class="kv"><span class="k">每轮 LLM 调用</span><span class="v">{{ num(data.turn_count) }} 次</span></div>
          <div class="kv"><span class="k">每轮 TTS 句子</span><span class="v">{{ num(data.sentence_count) }} 句</span></div>
          <div class="kv"><span class="k">每轮下发帧数</span><span class="v">{{ num(data.chunk_count, 0) }} 帧</span></div>
          <div class="kv"><span class="k">每轮生成字数</span><span class="v">{{ num(data.char_count, 0) }} 字</span></div>
          <div class="kv"><span class="k">端到端 P50 / P90</span><span class="v">{{ ms(data.stages?.total?.p50) }} / {{ ms(data.stages?.total?.p90) }}</span></div>
          <div class="kv"><span class="k">打断率</span><span class="v">{{ num(data.interrupt_rate * 100, 0) }}%</span></div>
        </div>
      </div>

      <!-- 对话明细 -->
      <div class="panel card" v-if="hasTrend">
        <h2>逐轮明细 <span class="tag">按时间倒序</span></h2>
        <table>
          <thead><tr><th>时间</th><th>用户提问</th><th>端到端</th><th>ASR</th><th>LLM首字</th><th>TTS合成</th><th>下发</th><th>状态</th></tr></thead>
          <tbody>
            <tr v-for="p in data.trend.slice().reverse()" :key="p.id">
              <td class="mono dim">{{ p.time }}</td>
              <td class="text">{{ p.user_text || '—' }}</td>
              <td class="mono strong">{{ ms(p.total) }}</td>
              <td class="mono">{{ ms(p.asr) }}</td>
              <td class="mono">{{ ms(p.llm) }}</td>
              <td class="mono">{{ ms(p.tts) }}</td>
              <td class="mono">{{ ms(p.send) }}</td>
              <td><span class="pill" :class="p.flag ? 'warn' : 'on'">{{ p.flag || '正常' }}</span></td>
            </tr>
          </tbody>
        </table>
      </div>

      <div class="note footnote">
        数据来源：每轮对话结束时的埋点快照，保存在 <code>data/history.*.jsonl</code>。
        统计范围为服务内存中保留的记录（默认上限 1000 轮）。执行「清空对话记录」会一并清空统计数据。
      </div>
    </template>

    <div v-else class="empty"><div class="big">◫</div>正在加载性能数据…</div>
  </div>
</template>

<style scoped>
.perf { color: var(--ink); }
.head { display: flex; justify-content: space-between; align-items: flex-start; gap: 16px; margin-bottom: 18px; flex-wrap: wrap; }
.head h2 { margin: 0 0 4px; font-size: 17px; }
.subtitle { font-size: 12px; color: var(--muted); }
.scope-switch { display: flex; background: #eef1f5; border-radius: 9px; padding: 3px; gap: 2px; }
.scope-switch button { border: 0; background: transparent; color: var(--muted); padding: 7px 14px; border-radius: 7px; font-size: 12.5px; font-weight: 600; cursor: pointer; }
.scope-switch button.on { background: #fff; color: var(--brand); box-shadow: 0 1px 3px rgba(16,24,40,.1); }
.card.stat .val { font-size: 24px; }
.tag { font-size: 10px; font-weight: 600; color: var(--brand); background: var(--brand-soft); padding: 2px 7px; border-radius: 5px; vertical-align: middle; }
.diag { display: flex; gap: 12px; align-items: center; background: #fdf3e3; border: 1px solid #f6d99f; border-radius: 11px; padding: 13px 16px; margin-bottom: 18px; }
.diag.muted { background: #f8fafc; border-color: var(--line); }
.diag-icon { font-size: 20px; color: var(--warn); }
.diag.muted .diag-icon { color: #9ca3af; }
.diag b { font-size: 13.5px; }
.mono { font-family: "SF Mono", Consolas, monospace; font-size: 12px; }
.strong { font-weight: 700; }
.dim { color: #9ca3af; }
.text { max-width: 280px; overflow: hidden; text-overflow: ellipsis; white-space: nowrap; }
.dot-color { display: inline-block; width: 9px; height: 9px; border-radius: 3px; margin-right: 7px; }
tr.summary { background: #fafbfc; }
.share-cell { min-width: 90px; }
.footnote { margin-top: 16px; }
.chart-empty { text-align: center; padding: 28px 20px; color: var(--muted); font-size: 13px; }
.chart-empty .big { font-size: 30px; color: #cbd5e1; margin-bottom: 8px; }
</style>
