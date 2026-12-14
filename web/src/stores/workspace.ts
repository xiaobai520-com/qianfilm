// 工作空间上下文，1:1 对应原 cloud-session.js:
//   activeWorkspace()  => sessionStorage['qianfilm-space-'+user.id] || ''
//   selectWorkspace(id) => sessionStorage.setItem('qianfilm-space-'+user.id, id||'')
// 新请求头 x-qianfilm-workspace 由 api/http.ts 注入，后端 teams.context 用来切换钱包/账务归属。
import { ref } from 'vue'
import { useAuthStore } from '@/stores/auth'

/** 响应式镜像，仅用于模板跟随切换刷新；真实取值以 activeWorkspace() 为准 */
export const workspaceChanged = ref(0)

export function activeWorkspace(): string {
  const auth = useAuthStore()
  try {
    return sessionStorage.getItem('qianfilm-space-' + (auth.user?.id || '')) || ''
  } catch {
    return ''
  }
}

export function selectWorkspace(id: string) {
  const auth = useAuthStore()
  try {
    sessionStorage.setItem('qianfilm-space-' + (auth.user?.id || ''), id || '')
  } catch {
    /* ignore */
  }
  workspaceChanged.value++
}
