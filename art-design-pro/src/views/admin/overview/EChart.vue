<!-- ECharts 轻封装：只管挂载/更新/自适应/销毁，option 由父组件算好 -->
<template>
  <div ref="el" class="w-full" :style="{ height }" />
</template>

<script setup lang="ts">
  import * as echarts from 'echarts/core'
  import { BarChart, LineChart, PieChart } from 'echarts/charts'
  import {
    GridComponent,
    LegendComponent,
    TitleComponent,
    TooltipComponent
  } from 'echarts/components'
  import { CanvasRenderer } from 'echarts/renderers'

  // 按需注册：只用得到柱/线/环，别把整个 echarts 打进包里
  echarts.use([
    BarChart,
    LineChart,
    PieChart,
    GridComponent,
    LegendComponent,
    TitleComponent,
    TooltipComponent,
    CanvasRenderer
  ])

  const props = withDefaults(
    defineProps<{
      option: Record<string, any>
      height?: string
    }>(),
    { height: '280px' }
  )

  const el = ref<HTMLDivElement>()
  let chart: echarts.ECharts | null = null

  const render = () => {
    if (!chart) return
    // notMerge=true：数组长度变化（比如类型少了一个）时不会残留旧系列
    chart.setOption(props.option as any, true)
  }

  const onResize = () => chart?.resize()

  onMounted(() => {
    if (!el.value) return
    chart = echarts.init(el.value)
    render()
    window.addEventListener('resize', onResize)
  })

  watch(() => props.option, render, { deep: true })

  onBeforeUnmount(() => {
    window.removeEventListener('resize', onResize)
    chart?.dispose()
    chart = null
  })
</script>
