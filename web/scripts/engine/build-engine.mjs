/**
 * 把 web/src/engine 编译成 web/public/nodes/trumanMap.umd.js
 *
 * 为什么要有这个脚本：
 *   引擎源码以前放在 cankao/Toonflow-app（参考项目）里，靠那边的 monorepo
 *   构建。现在源码已经搬进 web/src/engine，但 **不能** 用 web 自己的
 *   `vite build`（那是给业务前端打 SPA 的），必须单独跑一次 UMD 库构建。
 *
 * 和上游 createNodeConfig 的差别（以及为什么不能直接用）：
 *   1. 上游用 vite 8 + rolldown，web 是 vite 6 + rollup，API 不通用；
 *   2. 上游要写 `data/nodes`、读 readme、校验 GitHub 地址 —— 我们都不需要；
 *   3. 上游把产物直接落到 publicDir 里，会触发「outDir 落在 publicDir 内」的告警，
 *      而且半成品会先污染静态目录 —— 这里改成 write:false 全内存构建。
 *
 * 产物契约（必须和 web/src/canvas3/loadTrumanNode.ts 对齐）：
 *   - 单文件 UMD，挂在 `globalThis.toonflowNodes.trumanMap`；
 *   - 依赖全部走宿主的 `toonflowNodeHost.*`（vue / three / element-plus / ...）；
 *   - **CSS 必须内联**：宿主只加载这一个 .js，任何独立 .css 都不会被请求；
 *   - 首行是可选的 `/*! toonflowNode: {...} *\/` 元数据注释；
 *   - 脚本里必须出现字符串 `toonflowNodeHost`（loadTrumanNode 会校验这一条）。
 *
 * 为什么要 zstd + base90：
 *   未压缩 UMD 约 21 MB，网络传输和解析都太重。这里沿用上游做法 ——
 *   zstd 22 级压成一帧，再按 90 个 ASCII 安全字符打包成字符串，
 *   运行时用 fzstd 同步解包再 `new Function` 执行。体积可降到 ~5 MB。
 *
 * 用法：node scripts/engine/build-engine.mjs
 */
import { build } from 'vite'
import vue from '@vitejs/plugin-vue'
import { fileURLToPath } from 'node:url'
import { dirname, resolve } from 'node:path'
import { readFileSync, writeFileSync, mkdirSync, existsSync, rmSync } from 'node:fs'
import { createHash } from 'node:crypto'
import { constants, zstdCompressSync } from 'node:zlib'
import { createContext, runInContext } from 'node:vm'
import { decompress } from 'fzstd'

const HERE = dirname(fileURLToPath(import.meta.url))
const WEB_ROOT = resolve(HERE, '../..')
const ENGINE_ROOT = resolve(WEB_ROOT, 'src/engine')
const OUT_DIR = resolve(WEB_ROOT, 'public/nodes')
const OUT_FILE = 'trumanMap.umd.js'

/** 这些包交给宿主提供，不打进产物。和上游 createNodeConfig 的 external 列表一致。 */
const HOST_EXTERNALS = {
  vue: 'toonflowNodeHost.vue',
  '@vue/runtime-core': 'toonflowNodeHost.vue',
  '@vue/runtime-dom': 'toonflowNodeHost.vue',
  '@vue-flow/core': 'toonflowNodeHost.vueFlow',
  'element-plus': 'toonflowNodeHost.elementPlus',
  three: 'toonflowNodeHost.three',
  '@toonflow/model-icons': 'toonflowNodeHost.modelIcons',
  '@earendil-works/pi-agent-core': 'toonflowNodeHost.ai',
  '@earendil-works/pi-ai': 'toonflowNodeHost.ai',
}

/** 90 个无需 JS 转义的 ASCII 字符（去掉 " ' ` \），每个字符承载 log2(90)≈6.49 位。 */
const ALPHABET = Array.from({ length: 94 }, (_, index) => String.fromCharCode(index + 33))
  .filter((char) => !'"\'`\\'.includes(char))
  .join('')

/** 把 zstd 字节流按 base90 打包：每对字符承载 12 或 13 位。 */
function encodeBase90(buffer) {
  const out = []
  let acc = 0
  let bits = 0
  for (const byte of buffer) {
    acc |= byte << bits
    bits += 8
    if (bits > 12) {
      const count = (acc & 4095) > 4003 ? 12 : 13
      const value = acc & ((1 << count) - 1)
      out.push(ALPHABET[value % 90], ALPHABET[Math.floor(value / 90)])
      acc >>>= count
      bits -= count
    }
  }
  if (bits) {
    out.push(ALPHABET[acc % 90])
    if (bits > 7 || acc >= 90) out.push(ALPHABET[Math.floor(acc / 90)])
  }
  return out.join('')
}

/**
 * 运行时解包器（等价于 base90 解码 + zstd 解压 + new Function）。
 *
 * 注意 __PAYLOAD__ 必须用**函数式拼接**填进去，不能用 String.replace：
 * base90 字母表含 `$`，而 replace 的替换串里 `$&`/`` $` ``/`$'` 是特殊模式，
 * 一旦载荷里出现这些组合就会被替换成别的内容，解压时直接 "invalid block type"。
 */
const RUNTIME_TEMPLATE = `
import { decompress } from "fzstd";
const alphabet = ALPHABET_LITERAL;
const payload = PAYLOAD_LITERAL;
const bytes = new Uint8Array(SIZE_LITERAL);
const digits = new Uint8Array(128);
for (let index = 0; index < alphabet.length; index++) digits[alphabet.charCodeAt(index)] = index;
let value = -1, acc = 0, bits = 0, output = 0;
for (const char of payload) {
  const digit = digits[char.charCodeAt(0)];
  if (value < 0) { value = digit; continue; }
  value += digit * 90;
  acc |= value << bits;
  bits += (value & 4095) > 4003 ? 12 : 13;
  while (bits > 7) {
    bytes[output++] = acc & 255;
    acc >>>= 8;
    bits -= 8;
  }
  value = -1;
}
if (value >= 0) bytes[output] = (acc | (value << bits)) & 255;
if (!globalThis.toonflowNodeHost) throw new Error("请在千影画布中加载 TrumanMap");
TIPTAP_CHECK_LITERAL
const code = new TextDecoder("utf-8", { fatal: true }).decode(decompress(bytes));
const component = new Function(code + "\\nreturn globalThis.toonflowNodes.trumanMap;\\n//# sourceURL=trumanMap.unpacked.js")();
if (!component || !["object", "function"].includes(typeof component)) throw new Error("TrumanMap 解包后未注册节点组件");
`

/**
 * 用 vite 把一段虚拟入口打成 IIFE。write:false + 单文件，产物只有 code。
 * 返回编译后的 loader 脚本正文。
 */
async function buildLoader(body) {
  const entry = resolve(WEB_ROOT, 'trumanMapLoaderEntry.js')
  const result = await build({
    root: WEB_ROOT,
    configFile: false,
    logLevel: 'silent',
    publicDir: false,
    plugins: [
      {
        name: 'trumanMapLoaderEntry',
        resolveId: (id) => (id === entry ? entry : undefined),
        load: (id) => (id === entry ? body : undefined),
      },
    ],
    build: {
      write: false,
      minify: true,
      sourcemap: false,
      publicDir: false,
      lib: { entry, name: 'trumanMapLoader', formats: ['iife'] },
    },
  })
  const outputs = (Array.isArray(result) ? result : [result]).flatMap((item) =>
    'output' in item ? item.output : [],
  )
  const chunk = outputs.find((item) => item.type === 'chunk')
  if (!chunk) throw new Error('解包器构建失败：没有产出 chunk')
  return chunk.code
}

async function main() {
  const started = Date.now()

  if (!existsSync(resolve(ENGINE_ROOT, 'index.vue'))) {
    throw new Error(`找不到引擎入口：${resolve(ENGINE_ROOT, 'index.vue')}`)
  }

  // ---- 1. 构建 UMD 主体（write:false，产物只在内存里） ----
  const built = await build({
    root: WEB_ROOT,
    configFile: false,
    logLevel: 'warn',
    publicDir: false,
    plugins: [vue()],
    define: {
      'process.env.NODE_ENV': JSON.stringify('production'),
    },
    build: {
      write: false,
      // 产物必须单文件：节点是当脚本动态加载的，多一个资源文件就是多的 404
      assetsInlineLimit: Number.MAX_SAFE_INTEGER,
      // Vite 6 的 lib 模式无论这个开关怎么设，都会把样式单独吐成一个 .css 资源
      // （上游 vite8 + rolldown 才会内联进 JS）。所以 CSS 由下面第 2 步自己收集、
      // 再用 <style> 注入 —— 宿主只加载这一个 .js，那份 css 永远不会被请求。
      cssCodeSplit: false,
      minify: false,
      publicDir: false,
      lib: {
        entry: resolve(ENGINE_ROOT, 'index.vue'),
        name: 'toonflowNodes.trumanMap',
        formats: ['umd'],
        fileName: () => OUT_FILE,
      },
      rollupOptions: {
        external: Object.keys(HOST_EXTERNALS),
        output: {
          exports: 'default',
          globals: HOST_EXTERNALS,
          inlineDynamicImports: true,
        },
      },
    },
  })

  const outputs = (Array.isArray(built) ? built : [built]).flatMap((item) =>
    'output' in item ? item.output : [],
  )
  const chunk = outputs.find((item) => item.type === 'chunk' && item.fileName.endsWith('.js'))
  if (!chunk) throw new Error('构建没有产出 UMD chunk')

  // ---- 2. 收集 CSS（Vite 6 lib 模式仍然可能把样式拆成独立 asset） ----
  const cssAssets = outputs.filter((item) => item.type === 'asset' && /\.css$/i.test(item.fileName))
  const cssText = cssAssets
    .map((item) => (typeof item.source === 'string' ? item.source : Buffer.from(item.source).toString('utf8')))
    .join('\n')
  const otherAssets = outputs.filter(
    (item) => item.type === 'asset' && !/\.css$/i.test(item.fileName),
  )
  if (otherAssets.length) {
    throw new Error(
      `产物出现非 CSS 资源（${otherAssets.map((a) => a.fileName).join(', ')}）—— ` +
        `节点必须是单文件，检查是否漏配 assetsInlineLimit`,
    )
  }

  const source = chunk.code
  if (!source.includes('toonflowNodeHost')) {
    throw new Error('产物里没有 toonflowNodeHost —— 宿主会拒绝加载，检查 external/globals 配置')
  }

  // ---- 3. zstd 压缩 + base90 打包 ----
  const raw = Buffer.from(source, 'utf8')
  // 22 级单帧：窗口覆盖整份脚本，跨模块重复的几何代码能再省两成；
  // contentSizeFlag 把原长写进帧头，fzstd 才能一次性分配。
  const compressed = zstdCompressSync(raw, {
    params: {
      [constants.ZSTD_c_compressionLevel]: 22,
      [constants.ZSTD_c_contentSizeFlag]: 1,
    },
  })
  if (Buffer.compare(decompress(compressed), raw) !== 0) {
    throw new Error('zstd 压缩结果无法被 fzstd 原样还原')
  }
  const payload = encodeBase90(compressed)

  // ---- 4. 生成解包器 ----
  // 全部走「拆分数组 join」，不给 replace 任何接触载荷的机会（见 RUNTIME_TEMPLATE 注释）。
  const tiptapCheck = source.includes('toonflowTiptapHost')
    ? 'if (!globalThis.toonflowTiptapHost) throw new Error("宿主未提前加载 toonflowTiptapHost，无法加载 TrumanMap");'
    : ''
  const loaderBody = RUNTIME_TEMPLATE.split('ALPHABET_LITERAL')
    .join(JSON.stringify(ALPHABET))
    .split('PAYLOAD_LITERAL')
    .join(JSON.stringify(payload))
    .split('SIZE_LITERAL')
    .join(String(compressed.length))
    .split('TIPTAP_CHECK_LITERAL')
    .join(tiptapCheck)
  const loader = await buildLoader(loaderBody)

  // ---- 5. 组装最终单文件：元数据头 + CSS 注入 + 解包器 ----
  const meta = JSON.parse(readFileSync(resolve(HERE, 'engine-meta.json'), 'utf8'))
  const header = `/*! toonflowNode:${JSON.stringify(meta).replaceAll('/', '\\u002f')} */\n`

  // CSS 注入必须放在解包器**外面**：解包后的代码跑在 new Function 里，
  // 它没有模块作用域，但这里用 document 直接挂 <style> 更稳、也便于去重。
  const cssInject = cssText
    ? `(function(){try{var id="truman-map-style";var old=document.getElementById(id);if(old)old.remove();` +
      `var style=document.createElement("style");style.id=id;style.textContent=${JSON.stringify(cssText)};` +
      `(document.head||document.documentElement).appendChild(style)}catch(e){}})();\n`
    : ''

  const finalCode = `${header}${cssInject}${loader}\n`

  // ---- 6. 自检：在隔离上下文里真跑一遍解包器，确认还原结果逐字节一致 ----
  let unpacked
  const sandbox = createContext({
    toonflowNodeHost: {},
    toonflowTiptapHost: {},
    TextDecoder,
    document: { getElementById: () => null, createElement: () => ({}), head: { appendChild() {} }, documentElement: {} },
    Function: function (code) {
      unpacked = code
      return () => ({})
    },
  })
  runInContext(loader, sandbox, { filename: 'trumanMapLoaderCheck.js' })
  const expected = `${source}\nreturn globalThis.toonflowNodes.trumanMap;\n//# sourceURL=trumanMap.unpacked.js`
  if (unpacked !== expected) {
    throw new Error('解包器还原的脚本与构建结果不一致 —— 拒绝写出坏包')
  }
  if (cssText && !finalCode.includes('truman-map-style')) {
    throw new Error('CSS 没有被写进产物')
  }

  // ---- 7. 落盘 ----
  mkdirSync(OUT_DIR, { recursive: true })
  const outPath = resolve(OUT_DIR, OUT_FILE)
  const before = existsSync(outPath) ? readFileSync(outPath).length : 0
  writeFileSync(outPath, finalCode, 'utf8')

  // 写一份内容哈希清单：宿主按它给脚本 URL 加 ?v=，避免浏览器一直用旧包。
  // 文件名固定（trumanMap.umd.js）是最初的设计，但一旦改坏过一次，用户浏览器
  // 的强缓存会把坏包留住 —— 表现就是「代码明明改好了，页面上还是白屏」。
  const hash = createHash('sha256').update(finalCode).digest('hex').slice(0, 12)
  const manifestPath = resolve(OUT_DIR, 'manifest.json')
  let manifest = {}
  if (existsSync(manifestPath)) {
    try {
      manifest = JSON.parse(readFileSync(manifestPath, 'utf8'))
    } catch {
      manifest = {}
    }
  }
  manifest[OUT_FILE] = hash
  writeFileSync(manifestPath, `${JSON.stringify(manifest, null, 2)}\n`, 'utf8')

  // 清掉早期误留的独立 css 产物（它是 outDir=public 时生成的多余文件）
  const strayCss = resolve(OUT_DIR, 'qianfilm-web.css')
  if (existsSync(strayCss)) rmSync(strayCss, { force: true })

  // 同步一份到 dist/nodes：生产包（preview / 部署）也是从这个目录取静态文件，
  // 不同步的话本地验证走 dev 是好的、部署出去还是老包。
  const distNodes = resolve(WEB_ROOT, 'dist/nodes')
  if (existsSync(resolve(WEB_ROOT, 'dist'))) {
    mkdirSync(distNodes, { recursive: true })
    writeFileSync(resolve(distNodes, OUT_FILE), finalCode, 'utf8')
    writeFileSync(resolve(distNodes, 'manifest.json'), `${JSON.stringify(manifest, null, 2)}\n`, 'utf8')
  }

  const size = Buffer.byteLength(finalCode, 'utf8')
  const secs = ((Date.now() - started) / 1000).toFixed(1)
  console.log(
    `[engine] ${OUT_FILE}  ${(size / 1024 / 1024).toFixed(2)} MB  ` +
      `(原始 ${(raw.length / 1024 / 1024).toFixed(2)} MB, zstd ${(compressed.length / 1024).toFixed(0)} KB, ` +
      `CSS ${(Buffer.byteLength(cssText) / 1024).toFixed(0)} KB)  ${secs}s  v=${hash}`,
  )
  console.log(`[engine] -> ${outPath}${before ? `  (旧 ${(before / 1024 / 1024).toFixed(2)} MB)` : ''}`)
}

main().catch((error) => {
  console.error('[engine] 构建失败：', error?.message ?? error)
  process.exitCode = 1
})