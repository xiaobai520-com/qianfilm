export interface ScriptScene {
  id: string
  heading: string
  action: string
  dialogue: string
}

export interface CanvasShot {
  id: string
  description: string
  dialogue: string
  camera: string
  duration: number
}

export type StoryboardVideoMode = 'reference' | 'frames' | 'text'

export function scriptBody(scenes: ScriptScene[]): string {
  return scenes.map((scene) => [scene.heading, scene.action, scene.dialogue].map((part) => part.trim()).filter(Boolean).join('\n'))
    .filter(Boolean).join('\n\n')
}

export function shotPrompt(shot: CanvasShot, includeDialogue: boolean): string {
  return [
    shot.description.trim(),
    shot.camera.trim() && `镜头：${shot.camera.trim()}`,
    includeDialogue && shot.dialogue.trim() && `对白（按原句说出）：\n${shot.dialogue.trim()}`,
  ].filter(Boolean).join('\n')
}

export function storyboardText(shots: CanvasShot[]): string {
  return Array.from(shots.map((shot, i) => `镜头 ${i + 1}（${shot.duration} 秒）\n${shotPrompt(shot, true)}`).join('\n\n'))
    .slice(0, 20000).join('')
}
