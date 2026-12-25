import http from '@/api/http'

export type CanvasSkill = { id: string; name: string; description: string; revision: number; official: boolean }

export const listCanvasSkills = (signal?: AbortSignal) => http.get<{ skills: CanvasSkill[] }>('/canvas/skills', { signal })
export const uploadCanvasSkill = (fileName: string, content: string) => http.post<{ skill: CanvasSkill }>('/canvas/skills', { fileName, content })
export const deleteCanvasSkill = (id: string) => http.delete(`/canvas/skills/${encodeURIComponent(id)}`)
