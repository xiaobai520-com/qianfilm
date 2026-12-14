/**
 * 按帧分批渲染。
 *
 * 场景：列表一次拿到 200 条时，直接 v-for 会在一帧里创建 200 个组件 +
 * 各自的 <img>，主线程被占满，切换页面就会出现明显卡顿（点击后 300~800ms 才响应）。
 *
 * 做法：数据仍然一次拿到（网络侧另有分页），但 DOM 每帧只追加 chunkPerFrame 个，
 * 其余留给浏览器空闲帧。用户看到的是"列表快速铺开"，操作却从第一帧就能响应。
 *
 * 说明：`shown` 由 cursor 派生而不是累加数组，
 * 这样筛选/排序变化时不会残留上一批数据（累加式实现最常见的 bug）。
 */
import { computed, onBeforeUnmount, ref, watch, type Ref } from 'vue'

export function useChunkedRender<T>(source: Ref<T[]>, chunkPerFrame = 12) {
  const cursor = ref(0)
  let raf = 0

  const shown = computed(() => source.value.slice(0, cursor.value))
  const pending = computed(() => Math.max(0, source.value.length - cursor.value))

  function tick() {
    raf = 0
    const len = source.value.length
    if (cursor.value >= len) return
    cursor.value = Math.min(len, cursor.value + chunkPerFrame)
    if (cursor.value < len) raf = requestAnimationFrame(tick)
  }

  function schedule() {
    if (raf) return
    raf = requestAnimationFrame(tick)
  }

  watch(
    () => source.value,
    (list) => {
      // 数据变短（切筛选/搜索/翻页重置）时把游标收回，避免露出越界内容。
      if (cursor.value > list.length) cursor.value = list.length
      schedule()
    },
    { immediate: true },
  )

  onBeforeUnmount(() => {
    if (raf) cancelAnimationFrame(raf)
    raf = 0
  })

  /** 立即渲染全部（打印/导出等需要完整 DOM 的场景） */
  function flush() {
    cursor.value = source.value.length
  }

  return { shown, pending, flush }
}
