/*!
 * @name Mock 验证源
 * @description 仅用于验证运行时兼容性，不依赖任何外部接口
 * @version 1.0.0
 * @author poc
 */
const { EVENT_NAMES, on, send } = globalThis.lx

on(EVENT_NAMES.request, ({ source, action, info }) => {
  if (action !== 'musicUrl') return Promise.reject(new Error('unsupported'))
  return Promise.resolve('https://example.com/audio/128k.mp3?from=mock&id=' + info.musicInfo.songmid)
})

send(EVENT_NAMES.inited, {
  openDevTools: false,
  sources: {
    kw: {
      name: '验证源',
      type: 'music',
      actions: ['musicUrl'],
      qualitys: ['128k', '320k', 'flac'],
    },
  },
})
