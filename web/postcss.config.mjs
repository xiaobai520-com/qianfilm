// PostCSS 配置：只挂一个插件 —— 亮色主题生成器。
// 必须放在项目根目录：Vite 会把这里的插件同时应用于
//   1. styles/index.ts 引入的普通 .css（设计稿 + overrides）
//   2. .vue 文件里的 <style scoped> 块（经 compileStyleAsync）
// 注意：vite.config.ts 里不能再写 css.postcss.plugins，
// 一旦写了 Vite 就会忽略本文件。
// 生成规则说明见 build/theme-light.mjs 顶部。
import themeLight from './build/theme-light.mjs'

export default {
  plugins: [themeLight()],
}
