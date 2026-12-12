<script setup>
// 通用 ECharts 容器：按需注册图表与组件（减小打包体积），option 响应式更新，容器尺寸自适应。
import { ref, onMounted, onUnmounted, watch } from 'vue'
import * as echarts from 'echarts/core'
import { LineChart, BarChart, PieChart } from 'echarts/charts'
import {
  GridComponent, TooltipComponent, LegendComponent,
  DataZoomComponent, MarkLineComponent, TitleComponent,
} from 'echarts/components'
import { CanvasRenderer } from 'echarts/renderers'

echarts.use([
  LineChart, BarChart, PieChart,
  GridComponent, TooltipComponent, LegendComponent,
  DataZoomComponent, MarkLineComponent, TitleComponent,
  CanvasRenderer,
])

const props = defineProps({
  option: { type: Object, default: () => ({}) },
  height: { type: String, default: '300px' },
})

const el = ref(null)
let chart = null
let ro = null

function apply() {
  if (chart && props.option) chart.setOption(props.option, true)
}
function resize() { if (chart) chart.resize() }

onMounted(() => {
  chart = echarts.init(el.value, null, { renderer: 'canvas' })
  apply()
  if (typeof ResizeObserver !== 'undefined') {
    ro = new ResizeObserver(resize)
    ro.observe(el.value)
  } else {
    window.addEventListener('resize', resize)
  }
})
watch(() => props.option, apply, { deep: true })
onUnmounted(() => {
  if (ro) ro.disconnect()
  window.removeEventListener('resize', resize)
  if (chart) { chart.dispose(); chart = null }
})
</script>

<template>
  <div ref="el" class="echart" :style="{ height }"></div>
</template>

<style scoped>
.echart { width: 100%; }
</style>
