/**
 * 文本导入，1:1 移植原项目 document-import.js。
 * 纯前端解析：TXT（utf-8 / gb18030 / utf-16）与 DOCX（浏览器解压 + DOMParser），
 * 不上传原文件、不渲染导入的 HTML、不跟随链接、不解包内嵌文件。
 */
const MAX_FILE = 10 * 1024 * 1024
const MAX_XML = 8 * 1024 * 1024

function fail(message: string): never {
  throw new Error(message)
}

export interface StoryFile {
  text: string
  kind: 'TXT' | 'DOCX'
}

/** 解析 DOCX 包，返回 word/document.xml 文本（对齐 docxXml()） */
export async function docxXml(input: ArrayBuffer | Uint8Array): Promise<string> {
  const bytes = input instanceof Uint8Array ? input : new Uint8Array(input)
  if (bytes.length > MAX_FILE || bytes.length < 22) fail('DOCX 文件无效或超过 10 MB')
  const view = new DataView(bytes.buffer, bytes.byteOffset, bytes.byteLength)
  const u16 = (p: number) => view.getUint16(p, true)
  const u32 = (p: number) => view.getUint32(p, true)

  // 找 EOCD（0x06054b50），允许注释尾巴
  let end = -1
  for (let p = bytes.length - 22; p >= Math.max(0, bytes.length - 65557); p--) {
    if (u32(p) === 0x06054b50 && p + 22 + u16(p + 20) === bytes.length) {
      end = p
      break
    }
  }
  if (end < 0) fail('文件不是完整的 DOCX，请用 Word 重新另存为 DOCX')
  if (u16(end + 4) || u16(end + 6) || u16(end + 8) !== u16(end + 10)) fail('不支持分卷 DOCX')
  const count = u16(end + 10)
  const directory = u32(end + 16)
  const directoryEnd = directory + u32(end + 12)
  if (count === 65535 || count > 3000 || directoryEnd > end) fail('DOCX 目录无效或文件结构过大')

  let offset = directory
  let entry: { method: number; compressed: number; plain: number; local: number; crc: number } | null = null
  for (let i = 0; i < count; i++) {
    if (offset + 46 > directoryEnd || u32(offset) !== 0x02014b50) fail('DOCX 目录损坏')
    const size = u16(offset + 28)
    const extra = u16(offset + 30)
    const comment = u16(offset + 32)
    const next = offset + 46 + size + extra + comment
    if (next > directoryEnd) fail('DOCX 目录越界')
    const name = new TextDecoder().decode(bytes.subarray(offset + 46, offset + 46 + size))
    if (name.toLowerCase().endsWith('vbaproject.bin')) fail('请导入不含宏的 DOCX 文件')
    if (name === 'word/document.xml') {
      if (entry) fail('DOCX 包含重复正文')
      entry = {
        method: u16(offset + 10),
        crc: u32(offset + 16),
        compressed: u32(offset + 20),
        plain: u32(offset + 24),
        local: u32(offset + 42),
      }
    }
    offset = next
  }
  if (offset !== directoryEnd || !entry) fail('DOCX 缺少正文')
  const e = entry
  if (e.method !== 0 && e.method !== 8) fail('不支持加密或特殊压缩的 DOCX')
  if (e.plain > MAX_XML || e.compressed > MAX_FILE || e.local + 30 > directory) {
    fail('DOCX 正文过大或地址无效')
  }
  if (u32(e.local) !== 0x04034b50 || u16(e.local + 8) !== e.method || u16(e.local + 6) & 1) {
    fail('DOCX 正文头损坏')
  }
  const nameLength = u16(e.local + 26)
  const dataStart = e.local + 30 + nameLength + u16(e.local + 28)
  if (dataStart + e.compressed > directory) fail('DOCX 正文范围无效')
  const compressed = bytes.subarray(dataStart, dataStart + e.compressed)

  let output: Uint8Array
  if (e.method === 0) {
    output = compressed
  } else {
    let stream: ReadableStream<Uint8Array>
    try {
      stream = new Blob([compressed]).stream().pipeThrough(new DecompressionStream('deflate-raw'))
    } catch {
      fail('当前浏览器不支持 DOCX 解压，请升级浏览器或另存为 TXT')
    }
    const reader = stream.getReader()
    const parts: Uint8Array[] = []
    let size = 0
    try {
      for (;;) {
        const { value, done } = await reader.read()
        if (done) break
        size += value.length
        if (size > MAX_XML || size > e.plain) {
          await reader.cancel()
          fail('DOCX 解压后的正文超过限制')
        }
        parts.push(value)
      }
    } catch (error) {
      if (error instanceof Error && error.message.includes('超过限制')) throw error
      fail('DOCX 解压失败，文件可能已损坏')
    }
    output = new Uint8Array(size)
    let at = 0
    for (const part of parts) {
      output.set(part, at)
      at += part.length
    }
  }
  if (output.length !== e.plain) fail('DOCX 正文校验失败')
  const xml = new TextDecoder('utf-8', { fatal: true }).decode(output)
  if (/<!DOCTYPE|<!ENTITY/i.test(xml)) fail('DOCX 含有不支持的实体声明')
  return xml
}

/** 从 document.xml 提取正文（对齐 docxText()） */
export function docxText(xml: string, Parser: typeof DOMParser = globalThis.DOMParser): string {
  if (!Parser) fail('当前浏览器无法读取 DOCX')
  if (/<!DOCTYPE|<!ENTITY/i.test(xml)) fail('不支持含外部实体声明的 DOCX')
  const doc = new Parser().parseFromString(xml, 'application/xml')
  if (doc.getElementsByTagName('parsererror').length) fail('DOCX 正文 XML 损坏')
  const ns = 'http://schemas.openxmlformats.org/wordprocessingml/2006/main'
  const isWord = (n: Node) => n.nodeType === 1 && (n as Element).namespaceURI === ns
  const body = [...doc.getElementsByTagNameNS(ns, 'body')][0]
  if (!body) fail('DOCX 缺少正文段落')

  let size = 0
  const walk = (node: Node, depth: number): string => {
    if (depth > 256) fail('DOCX 结构过于复杂，请另存为简化的 DOCX 或 TXT')
    if (node.nodeType !== 1) return node.nodeValue || ''
    const local = (node as Element).localName
    if (isWord(node) && ['del', 'instrText', 'drawing', 'pict', 'object'].includes(local)) return ''
    if (isWord(node) && local === 't') {
      const text = node.textContent || ''
      size += text.length
      if (size > 1000000) fail('提取后的正文超过 100 万字')
      return text
    }
    if (isWord(node) && local === 'tab') return '\t'
    if (isWord(node) && ['br', 'cr'].includes(local)) return '\n'
    const content = [...node.childNodes].map((child) => walk(child, depth + 1)).join('')
    return content + (isWord(node) && ['p', 'tr'].includes(local) ? '\n' : '')
  }
  const result = walk(body, 0)
    .replace(/\r\n?/g, '\n')
    .replace(/[ \t]+\n/g, '\n')
    .replace(/\n{3,}/g, '\n\n')
    .trim()
  if (!result) fail('DOCX 没有可导入的文字（扫描图片需先转成文本）')
  return result
}

/** TXT / DOC / DOCX 统一入口（对齐 readStoryFile()） */
export async function readStoryFile(file: File): Promise<StoryFile> {
  if (file.size > MAX_FILE) fail('文件不能超过 10 MB')
  if (/\.doc$/i.test(file.name)) {
    // 原版此处走云端转换服务；独立版没有该服务，与原版无 readDoc 时的提示一致
    fail('旧版 DOC 需要千影转换服务，请使用云端工作区或另存为 DOCX')
  }
  if (/\.docx$/i.test(file.name)) {
    return { text: docxText(await docxXml(await file.arrayBuffer())), kind: 'DOCX' }
  }
  if (!/\.txt$/i.test(file.name)) fail('请选择 TXT、DOC 或 DOCX 文件')
  const bytes = new Uint8Array(await file.arrayBuffer())
  let text: string
  try {
    const encoding =
      bytes[0] === 0xff && bytes[1] === 0xfe
        ? 'utf-16le'
        : bytes[0] === 0xfe && bytes[1] === 0xff
          ? 'utf-16be'
          : 'utf-8'
    text = new TextDecoder(encoding, { fatal: true }).decode(bytes)
  } catch {
    try {
      text = new TextDecoder('gb18030', { fatal: true }).decode(bytes)
    } catch {
      fail('文本编码无法识别，请另存为 UTF-8 TXT')
    }
  }
  if (!text.trim() || text.length > 1000000) fail('正文须为 1–100 万字')
  return { text, kind: 'TXT' }
}
