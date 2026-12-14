// 白模预演节点用的工作区文件系统（前端侧）。
//
// 对应参考项目 apps/web/src/lib/workspaceFiles.ts，接口签名与节点期望的
// WorkspaceFiles 完全一致（见 packages/nodeScaffold/src/workspaceFiles.ts）。
// 后端实现在 server/internal/handler/workspacefs.go，路径前缀 /workspaces/files。

import http from '@/api/http'

export type WorkspaceEntry = { name: string; path: string; type: 'file' | 'directory' }
export type TextSnapshot = {
  text: string
  revision: string
  encoding: 'utf-8' | 'utf-8-bom' | 'utf-16le' | 'utf-16be'
}

export type WorkspaceFiles = {
  list(path?: string): Promise<{ directory: string; entries: WorkspaceEntry[] }>
  read(path: string): Promise<ArrayBuffer>
  acquireUrl(path: string, mimeType: string): { url: Promise<string>; release(): void }
  readText(path: string): Promise<string>
  readTextSnapshot(path: string): Promise<TextSnapshot>
  writeTextSnapshot(path: string, text: string, snapshot: Pick<TextSnapshot, 'revision' | 'encoding'>): Promise<string>
  readJson<T = unknown>(path: string): Promise<T>
  write(path: string, content: string | Blob | ArrayBuffer, exclusive?: boolean): Promise<void>
  writeJson(path: string, data: unknown, exclusive?: boolean): Promise<void>
  rename(path: string, target: string): Promise<void>
  remove(path: string, recursive?: boolean): Promise<void>
  mkdir(path: string): Promise<void>
}

const base = '/workspaces/files'
const urlCache = new Map<string, { url: Promise<string>; users: number }>()

/**
 * CSRF 失效（长时间挂着标签页）时后端回 403「请求校验失败」。
 * 这里统一拦一次：重新拉会话拿新 csrf 后重放原请求，避免白模场景保存静默失败。
 */
async function withCsrfRetry<T>(run: () => Promise<T>): Promise<T> {
  try {
    return await run()
  } catch (error) {
    const status = (error as { response?: { status?: number } })?.response?.status
    if (status !== 403) throw error
    const { useAuthStore } = await import('@/stores/auth')
    const auth = useAuthStore()
    await auth.loadSession().catch(() => undefined)
    return run()
  }
}

/**
 * 文件/目录不存在：后端 404 + data.code === "ENOENT"。
 * 节点插件全程用这个约定区分「正常缺省」和「真出错」。
 */
export function isMissingFile(error: unknown): boolean {
  const e = error as {
    status?: number
    code?: string
    response?: { status?: number; data?: { code?: string; data?: { code?: string } } }
  }
  const status = e?.response?.status ?? e?.status
  const code = e?.code ?? e?.response?.data?.data?.code ?? e?.response?.data?.code
  return code === 'ENOENT' || (status === 404 && code !== 'EEXIST')
}

/** 目标已存在：后端 409 + data.code === "EEXIST"。 */
export function isExistingFile(error: unknown): boolean {
  const e = error as {
    status?: number
    code?: string
    response?: { status?: number; data?: { data?: { code?: string } } }
  }
  const status = e?.response?.status ?? e?.status
  const code = e?.code ?? e?.response?.data?.data?.code
  return code === 'EEXIST'
}

function cacheKey(directory: string, path: string, mimeType?: string) {
  return JSON.stringify([directory, path, mimeType ?? ''])
}

function invalidate(directory: string, path: string) {
  const prefix = path.replaceAll('\\', '/').replace(/\/+$/, '')
  for (const [key, entry] of urlCache) {
    const parsed = JSON.parse(key) as [string, string, string]
    if (parsed[0] !== directory) continue
    if (parsed[1] === path || parsed[1].startsWith(`${prefix}/`)) urlCache.delete(key)
  }
}

export function createWorkspaceFiles(directory: string): WorkspaceFiles {
  const params = (path = '') => ({ directory, path })

  return {
    async list(path = '') {
      const { data } = await http.get<{ data: { directory: string; entries: WorkspaceEntry[] } }>(
        `${base}/list`,
        { params: params(path) },
      )
      return data.data
    },

    async read(path) {
      const { data } = await http.get<ArrayBuffer>(`${base}/read`, {
        params: params(path),
        responseType: 'arraybuffer',
      })
      return data
    },

    acquireUrl(path, mimeType) {
      const key = cacheKey(directory, path, mimeType)
      let entry = urlCache.get(key)
      if (!entry) {
        const url = http
          .get<Blob>(`${base}/read`, { params: params(path), responseType: 'blob' })
          .then(({ data }) => URL.createObjectURL(mimeType ? new Blob([data], { type: mimeType }) : data))
        entry = { url, users: 0 }
        urlCache.set(key, entry)
        const current = entry
        void url.catch(() => {
          if (urlCache.get(key) === current) urlCache.delete(key)
        })
      }
      const current = entry
      current.users++
      let released = false
      return {
        url: current.url,
        release() {
          if (released) return
          released = true
          if (--current.users) return
          if (urlCache.get(key) === current) urlCache.delete(key)
          void current.url.then((u) => URL.revokeObjectURL(u), () => {})
        },
      }
    },

    async readText(path) {
      const { data } = await http.get<string>(`${base}/read`, {
        params: params(path),
        responseType: 'text',
        transformResponse: [],
      })
      return data
    },

    async readTextSnapshot(path) {
      const { data } = await http.get<{ data: TextSnapshot }>(`${base}/read`, {
        params: { ...params(path), snapshot: 1 },
      })
      return data.data
    },

    async writeTextSnapshot(path, text, snapshot) {
      await http.put(`${base}/write`, text, {
        params: { ...params(path), expectedRevision: snapshot.revision, encoding: snapshot.encoding },
        headers: { 'Content-Type': 'application/octet-stream' },
      })
      invalidate(directory, path)
      // 后端返回的是写入后内容的摘要，节点只用它做下一次乐观锁比对。
      const body = await http.get<{ data: { revision: string } }>(`${base}/read`, {
        params: { ...params(path), snapshot: 1 },
      })
      return body.data.data.revision
    },

    /**
     * 读 JSON。**不存在时返回 null**，不抛错。
     *
     * 参考项目（packages/nodeScaffold/src/workspaceFiles.ts + trumanMap/src/index.vue 的
     * conversationStore.load）把「文件不存在」当成正常缺省（首次打开没有历史对话），
     * 靠 error.response.data.data.code === "ENOENT" 判定。节点的调用点把任何抛错都
     * 当成真故障，会在界面上弹「历史对话没有读出来，本次对话不会保存」。
     * 所以这里必须自己吞掉 ENOENT/404，返回 null。
     */
    async readJson<T>(path: string): Promise<T> {
      let text: string
      try {
        text = await this.readText(path)
      } catch (error) {
        if (isMissingFile(error)) return null as T
        throw error
      }
      if (!text.trim()) return null as T
      return JSON.parse(text) as T
    },

    async write(path, content, exclusive = false) {
      await withCsrfRetry(() =>
        http.put(`${base}/write`, content, {
          params: { ...params(path), exclusive: exclusive ? 1 : 0 },
          headers: { 'Content-Type': 'application/octet-stream' },
        }),
      )
      invalidate(directory, path)
    },

    async writeJson(path, data, exclusive = false) {
      await this.write(path, `${JSON.stringify(data, null, 2)}\n`, exclusive)
    },

    async rename(path, target) {
      await withCsrfRetry(() => http.post(`${base}/rename`, { directory, path, target }))
      invalidate(directory, path)
      invalidate(directory, target)
    },

    async remove(path, recursive = false) {
      await withCsrfRetry(() => http.delete(`${base}/remove`, { data: { directory, path, recursive } }))
      invalidate(directory, path)
    },

    async mkdir(path) {
      await withCsrfRetry(() => http.post(`${base}/mkdir`, { directory, path }))
    },
  }
}

// 列出用户根目录下的一级工作目录。
export async function listWorkspaceDirectories(): Promise<{ name: string; path: string }[]> {
  const { data } = await http.get<{ data: { name: string; path: string }[] }>('/workspaces/directories')
  return data.data
}

export async function createWorkspaceDirectory(name: string): Promise<{ name: string; path: string }> {
  const { data } = await withCsrfRetry(() =>
    http.post<{ data: { name: string; path: string } }>('/workspaces/directories', { name }),
  )
  return data.data
}
