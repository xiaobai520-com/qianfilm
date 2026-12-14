import { defineConfig } from "vite";
import react from "@vitejs/plugin-react";

/**
 * 直接挂载版构建：输出一个 ES module + 一份 CSS。
 *
 * Vue 的 Director3dNode 用动态 import 加载这个模块，把 React 根节点
 * createRoot 到节点弹层的 ShadowRoot 里；不再生成单独运行的 index.html。
 */
export default defineConfig({
  base: "/director3d-host/",
  // 库模式不会像应用模式那样自动替换 process.env；某些依赖（three 生态）会读它。
  define: {
    "process.env": "{}",
    "process.env.NODE_ENV": JSON.stringify("production"),
    global: "globalThis",
  },
  assetsInclude: ["**/*.fbx", "**/*.obj"],
  plugins: [react()],
  build: {
    outDir: "../public/director3d-host",
    emptyOutDir: true,
    cssCodeSplit: false,
    lib: {
      entry: "src/host.tsx",
      formats: ["es"],
      fileName: () => "director3d-host.js",
      cssFileName: "director3d-host",
    },
  },
});