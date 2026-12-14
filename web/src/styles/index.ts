// 原项目样式，按原 index.html 的顺序引入。
// 不要修改这些文件里的任何规则——它们就是设计稿本身。
// 需要覆盖时另建 overrides.css，并注明原因。
//
// brand-font.css 必须最先引入：@font-face 需要在任何使用方之前注册，
// 否则首帧会用系统字体渲染标题再替换（FOUT 抖动）。
import './brand-font.css'
import './original/style.css'
import './original/tago.css'
import './original/guest-entry.css'
import './original/editor.css'
import './original/shot-workspace.css'
import './original/canvas.css'
import './original/billing-storefront.css'
import './original/promotion.css'
import './original/customer-brand.css'

// 仅承载 Vue 必需的极少量适配（见文件内说明）
import './vue-adapter.css'

// 重新排版导航、首页品牌字标：必须最后引入，才能盖住上面的原版规则
import './overrides.css'

// 小说库 / 创作模板 / 广场的独立排版层（novel-* / tpl-* / gal-*）
import './library.css'

// 回收站（rc-*）：紧接 library.css，同在 theme-light 之前
import './recycle.css'

// 旁白配置：工具条试听条 + 弹窗红字（弹窗在 DialogHost 里，scoped 样式盖不到）
import './narration.css'

// 计费页「购买套餐」区块（基础 / 高级两档）
import './billing-plans.css'

// 明暗切换的圆形扩散（View Transitions 伪元素）。
// 必须全局：::view-transition-* 不认 scoped 的 data-v hash。
import './theme-ripple.css'

// 亮色主题手工兜底：自动派生（build/theme-light.mjs）处理不了的
// 渐变文字、位图混合模式、半透明白叠加变量族。
// 必须放在 overrides.css 之后 —— 它压的是 overrides 里的值。
// 只作用于 html[data-theme="light"]，暗色零影响。
import './theme-light.css'

// 白模预演页 / 3D 导演台的亮色兜底：这两块走 var(--el-*) → var(--cn-*) 变量链，
// theme-light.mjs 派生器只认硬编码色值，会把 var() 原样抄下来 → 亮色下描边/遮罩全糊。
// 必须放在 theme-light.css 之后（它要盖住派生器产出的那份克隆）。
import './truman.css'
