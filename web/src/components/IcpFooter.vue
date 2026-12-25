<template>
  <footer class="icp-footer">
    <a href="https://beian.miit.gov.cn/" target="_blank" rel="noopener noreferrer" lang="zh-CN">
      ICP备案/许可证号：粤ICP备2026150390号-1
    </a>
  </footer>
</template>

<style scoped>
.icp-footer {
  padding: 12px 16px;
  font-size: 12px;
  line-height: 1.6;
  text-align: center;
}

.icp-footer a {
  color: inherit;
  opacity: 0.78;
}

.icp-footer a:is(:hover, :focus-visible) {
  text-decoration: underline;
  text-underline-offset: 3px;
}
</style>
