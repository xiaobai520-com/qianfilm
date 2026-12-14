/**
 * 检查 .vue 文件的 SFC 块结构是否被注释里的裸 HTML 标签破坏。
 *
 * ## 为什么需要这个脚本
 *
 * `@vue/compiler-sfc` 在解析单文件组件时，会把**出现在根级别**的 HTML 标签
 * 当成自定义块（custom block）。比如顶部注释里写了这样一句：
 *
 *     * 以前是用一个 pre 标签铺正文 —— 这里换成真实的 `<pre>` 就会出事
 *
 * 编译器会把 `<pre>` 之后的内容一直吃到 `</pre>`（或文件末尾）围成一个
 * `type=pre` 的块，然后生成一条离谱的 import：
 *
 *     import pre from './TextNode.vue?vue&type=pre&index=0&lang.pre'
 *
 * 这个子模块只导出 `{{ text }}` 那段原文，**没有 default 导出**，
 * 于是运行时报：
 *
 *     The requested module '...TextNode.vue?vue&type=pre...' does not
 *     provide an export named 'default'
 *
 * 症状极其误导：画布整页打不开、路由静默中止、控制台里只有这一行，
 * 看起来像节点组件写错了，其实是注释里多了两个尖括号。
 * 2026-11-25 在 `TextNode.vue` 上踩过一次，排查花了不少时间。
 *
 * ## 检查规则
 *
 * 取每个 `.vue` 里第一个顶层 `<script>` / `<template>` / `<style>` 之前的
 * 全部内容（这段只能是注释和空行），若出现任何非自闭合、非 void 的 HTML
 * 标签，就判为危险。`<br>` / `<hr>` 之类 void 元素不影响编译，放行。
 *
 * 用法：node scripts/check-sfc-blocks.mjs [--quiet]
 * 退出码 1 = 发现问题，可直接挂在 build 前置。
 */

import { readFileSync, readdirSync, statSync } from 'node:fs'
import { join, relative } from 'node:path'

const ROOT = new URL('..', import.meta.url).pathname.replace(/^\/([A-Za-z]:)/, '$1')
const SRC = join(ROOT, 'src')

/** 注释里出现也安全的标签：void 元素，不需要闭合，不会被当成块开头。 */
const SAFE_TAGS = new Set(['br', 'hr', 'img', 'input', 'meta', 'link', 'wbr', 'area', 'base', 'col', 'embed', 'source', 'track'])

function walk(dir, out = []) {
  for (const name of readdirSync(dir)) {
    if (name === 'node_modules' || name === 'dist' || name.startsWith('.')) continue
    const full = join(dir, name)
    const stat = statSync(full)
    if (stat.isDirectory()) walk(full, out)
    else if (name.endsWith('.vue')) out.push(full)
  }
  return out
}

/**
 * 找到第一个顶层块的位置。
 *
 * 必须锚定行首：`<template #bottom>` 这类插槽模板写在缩进里，
 * 不锚行首就会把它误当成顶层 template 块，检查范围直接算错。
 */
function firstBlockIndex(source) {
  const match = /^[ \t]*<(script|template|style)\b/m.exec(source)
  return match ? match.index : -1
}

/** 抽出块之前的裸标签，返回标签名列表（已去重）。 */
function strayTags(head) {
  const found = new Set()
  // 同时匹配开标签与闭标签：闭标签同样会触发块解析（`</pre>` 会把块截断）
  const re = /<\/?([a-zA-Z][\w-]*)\b([^>]*)>/g
  let m
  while ((m = re.exec(head))) {
    const name = m[1].toLowerCase()
    if (SAFE_TAGS.has(name)) continue
    if (m[2].trimEnd().endsWith('/')) continue
    found.add(name)
  }
  return [...found]
}

const quiet = process.argv.includes('--quiet')
const problems = []

for (const file of walk(SRC)) {
  let source
  try {
    source = readFileSync(file, 'utf8')
  } catch {
    continue
  }
  const index = firstBlockIndex(source)
  const head = index === -1 ? source : source.slice(0, index)
  const tags = strayTags(head)
  if (!tags.length) continue
  // 报行号，方便直接跳过去改
  const line = index === -1 ? 1 : source.slice(0, index).split('\n').length
  problems.push({ file: relative(ROOT, file).replace(/\\/g, '/'), line, tags })
}

if (!problems.length) {
  if (!quiet) console.log('[check-sfc-blocks] 全部 .vue 块结构正常')
  process.exit(0)
}

console.error('\n[check-sfc-blocks] 发现 SFC 块外裸标签 —— 会导致 "does not provide an export named \'default\'"\n')
for (const p of problems) {
  console.error(`  ${p.file}:${p.line}  标签 <${p.tags.join('> <')}>`)
  console.error('    这些标签出现在第一个 <script>/<template>/<style> 之前，会被当成自定义块。')
  console.error('    改成不带尖括号的写法（例如「用 pre 标签」而不是 <pre>），或直接删掉。\n')
}
console.error(`共 ${problems.length} 个文件有问题。\n`)
process.exit(1)