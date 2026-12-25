import { defineConfig } from 'vite'
import vue from '@vitejs/plugin-vue'
import { fileURLToPath, URL } from 'node:url'

const devPort = 5199

export default defineConfig({
  plugins: [
    vue(),
    {
      name: 'qianfilm-dev-dependency-cache',
      apply: (_config, { command, isPreview }) => command === 'serve' && !isPreview,
      config: ({ server }) => ({
        // Concurrent dev servers must not replace each other's prebundled dependencies.
        cacheDir: `node_modules/.vite/dev-${server?.port ?? devPort}`,
      }),
    },
  ],
  optimizeDeps: {
    // The canvas and director load lazily. Prebundle this on startup to keep its URL stable.
    include: ['zod'],
  },
  resolve: {
    alias: {
      '@': fileURLToPath(new URL('./src', import.meta.url)),
    },
  },
  // 亮色主题的 PostCSS 插件通过项目根的 postcss.config.mjs 挂载
  // （Vite 6 的 css.postcss.plugins 只接受内联配置对象，写函数插件会被忽略）。
  // 这样 .css 与 .vue 的 scoped 样式块都会被处理。
  server: {
    // 显式绑 127.0.0.1：默认可能只监听 IPv6 的 ::1，
    // 导致用 127.0.0.1 访问时连接被拒
    host: '127.0.0.1',
    port: devPort,
    strictPort: true,
    watch: {
      // 有些编辑器/工具会用「同目录临时文件 + 重命名」的方式写盘，
      // 这类 .xxx.tmpdir/ 目录刚建就被删，文件监听器会抛 EBUSY 把 dev server 带崩。
      ignored: ['**/.*.tmpdir/**', '**/*.tmp'],
    },
    proxy: {
      // 开发期把 /qianapi 转发到 Go 服务。
      // changeOrigin 必须为 false：后端 Cookie 带 SameSite=Strict，
      // 改写 Host 会让浏览器判定为跨站而丢弃 Cookie。
      '/qianapi': {
        target: 'http://127.0.0.1:8080',
        changeOrigin: false,
      },
      // /media 是后端托管的素材/成片静态文件（支持 Range，视频能拖进度条）。
      // 不代理的话请求会落回 SPA 的 index.html：镜头图裂掉、成片预览白屏、
      // 「下载视频」存出来是一个 .htm 文件。
      '/media': {
        target: 'http://127.0.0.1:8080',
        changeOrigin: false,
      },
    },
  },
  // preview（跑 dist 产物）不继承 server.proxy，必须单独写一份。
  // 没有它的话页面能开、但所有接口 404，整页空白 —— 会误判成「构建坏了」。
  preview: {
    host: '127.0.0.1',
    port: 5200,
    strictPort: true,
    proxy: {
      '/qianapi': {
        target: 'http://127.0.0.1:8080',
        changeOrigin: false,
      },
      '/media': {
        target: 'http://127.0.0.1:8080',
        changeOrigin: false,
      },
    },
  },
})
