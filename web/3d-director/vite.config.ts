import { defineConfig } from "vitest/config";
import react from "@vitejs/plugin-react";

export default defineConfig({
  // 独立演示页构建（`npm run build`）；千影画布实际走 vite.host.config.ts 的库构建。
  base: "/director3d/",
  assetsInclude: ["**/*.fbx", "**/*.obj"],
  plugins: [react()],
  build: {
    outDir: "../public/director3d",
    emptyOutDir: true,
  },
  server: {
    fs: {
      allow: [
        decodeURIComponent(new URL(".", import.meta.url).pathname),
        decodeURIComponent(new URL("../模型库", import.meta.url).pathname),
      ],
    },
  },
  test: {
    environment: "jsdom",
    globals: true,
    pool: "threads",
    maxWorkers: 1,
    setupFiles: "./src/test/setup.ts",
  },
});
