<script setup>
import { state } from '../store'

const icons = {
  asr: '耳朵 · 声音→文字',
  llm: '大脑 · 对话决策',
  tts: '嘴 · 文字→声音',
}

const implLabels = {
  router: '多渠道路由',
  openai: 'OpenAI 协议',
  anthropic: 'Anthropic 协议',
  mock: 'Mock',
  'sherpa-http': 'sherpa-http',
  http: 'http',
}
function implLabel(name) {
  return implLabels[name] || name
}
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
            <td><span class="pill on">{{ implLabel(c.selected) }}</span></td>
            <td>
              <span v-for="r in c.registered" :key="r" class="pill" :class="r === c.selected ? 'on' : 'off'" style="margin-right:5px">{{ implLabel(r) }}</span>
            </td>
            <td><span class="pill on">运行中</span></td>
          </tr>
        </tbody>
      </table>
      <div class="note">
        换实现只需改配置 <b>provider</b> 字段并重启，内核代码零改动——这就是 S1 插槽的价值。声纹 / 知识库的接口也已预留。
      </div>
    </div>

    <div class="card panel">
      <h2>LLM 渠道与主备 <span class="tag">独立页面</span></h2>
      <div class="note" style="margin-top:0">
        云端 LLM 的渠道管理（智谱 / DeepSeek / 通义千问 / 自定义 OpenAI 与 Anthropic 协议）已独立为
        <b>「LLM 配置」</b>页：可配置多个渠道，并指定唯一一个主用（必选）与最多一个备用（可选），主用失败时自动切换备用，保存后立即生效。
      </div>
      <div style="margin-top:12px">
        <a href="#/llm" class="btn">前往 LLM 配置 →</a>
      </div>
    </div>
  </div>
</template>

<style scoped>
.btn { display: inline-block; text-decoration: none; }
</style>
