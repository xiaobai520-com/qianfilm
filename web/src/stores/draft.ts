import { defineStore } from 'pinia'
import { reactive } from 'vue'

/**
 * 新建项目草稿，对应原项目 state.draft（app.js:151）。
 * 原本是 HomeView 的局部状态，但「使用教程 → 填入示例开始」
 * 需要跨组件写入（原版直接改 state.draft 后跳回首页），
 * 所以抽成共享 store。字段默认值与原版逐项一致：
 * inputMode 和 style 默认空串，必须先选类型和画风才能创建。
 */
export const useDraftStore = defineStore('draft', () => {
  const draft = reactive({
    title: '',
    prompt: '',
    inputMode: '',
    style: '',
    ratio: '16:9',
    duration: 90,
    episodeCount: 1,
    creationMode: 'whole' as 'whole' | 'episodic' | 'canvas',
    textModel: '',
    imageModel: '',
    videoModel: '',
    language: '自动',
  })
  return { draft }
})

/** 对应原项目 app.js:671 的 samples（示例故事） */
export interface StorySample {
  title: string
  prompt: string
  mode: string
}

export const samples: StorySample[] = [
  {
    title: '雨后的小花',
    prompt:
      '角色：小林，成年女性，短发，穿黄色雨衣。\n场景：雨后的小院，台阶旁有一盆小花。\n镜头1（5秒）：固定中景。小林站在台阶旁，发现花盆倾斜。\n镜头2（5秒）：手部近景。小林扶正花盆，轻轻拂去叶片上的水珠。\n镜头3（5秒）：小林微笑，说：“雨停了，你也站稳啦。”',
    mode: 'script',
  },
  {
    title: '最后一班地铁',
    prompt:
      '深夜，年轻的地铁司机收到一位陌生乘客的请求：让列车在一座停用多年的车站停靠一分钟。他发现，那是母亲曾经工作的车站。用克制而温暖的方式讲述一次告别。',
    mode: 'idea',
  },
  {
    title: '会说话的旧相机',
    prompt:
      '一名街头摄影师买到一台旧相机，每拍一张照片，就能听到画面里某个人最想说却没说出口的话。某天，他把镜头对准了自己。',
    mode: 'idea',
  },
]
