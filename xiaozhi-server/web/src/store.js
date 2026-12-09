import { reactive } from 'vue'
import { api } from './api'

// 单一响应式状态源：所有页面共享同一份数据，避免各视图重复请求。
export const state = reactive({
  connected: false,
  lastUpdate: null,
  overview: null,
  devices: [],
  deviceCount: 0,
  capabilities: [],
  tools: [],
  config: null,
})

let loaded = new Set()

// 每次轮询只刷新与"打开过的页面"相关的数据，减少无谓请求。
export async function refresh(page) {
  try {
    const ov = await api.overview()
    state.overview = ov
    state.connected = true
    state.lastUpdate = new Date()
  } catch (e) {
    state.connected = false
    return
  }

  const jobs = {
    devices: async () => {
      const d = await api.devices()
      state.devices = d.devices || []
      state.deviceCount = d.count || 0
    },
    capabilities: async () => {
      const d = await api.capabilities()
      state.capabilities = d.capabilities || []
    },
    tools: async () => {
      const d = await api.tools()
      state.tools = d.tools || []
    },
    config: async () => {
      state.config = await api.config()
    },
  }
  loaded.add(page)
  await Promise.all(
    [...loaded].filter((p) => jobs[p]).map((p) => jobs[p]().catch(() => {}))
  )
}
