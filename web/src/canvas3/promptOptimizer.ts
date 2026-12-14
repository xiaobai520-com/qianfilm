import type { CanvasTextRequest } from './billedText'

export type PromptOptimizationKind = 'image' | 'video' | 'audio'

const SYSTEM_PROMPTS: Record<PromptOptimizationKind, string> = {
  image: `你是影视视觉提示词编辑。保留原提示中的主体、人物关系、场景、风格和创意，不补造与原意冲突的事实。把内容整理成具体、清晰、可执行的画面描述，酌情细化构图、景别、光线、色彩、材质和细节。涉及参考素材时保持主体与场景设定一致。只输出优化后的提示词正文，不要标题、解释或 Markdown。`,
  video: `你是专业的影视分镜和视频生成提示词编辑。保留原提示中的剧情、角色、动作顺序、时长、画幅与创意，不增加新事件或改变人物身份。让画面、动作、表情、环境变化、镜头运动与视觉风格具体连贯、适合视频生成。尊重用户提供的参考素材设定。只输出优化后的提示词正文，不要标题、解释或 Markdown。`,
  audio: `你是专业的中文配音文本编辑。优化用户提供的配音文本，使其自然、通顺、便于朗读。必须保留原有台词的文字内容、含义、角色、顺序与信息；不得增加、删除或改写台词，也不要添加会被朗读出来的舞台说明。只输出优化后的配音文本，不要标题、解释或 Markdown。`,
}

export function promptOptimizationRequest(projectId: string, prompt: string, kind: PromptOptimizationKind): CanvasTextRequest {
  return {
    projectId,
    kind: 'canvas-prompt-optimize',
    messages: [
      { role: 'system', content: SYSTEM_PROMPTS[kind] },
      { role: 'user', content: prompt.trim() },
    ],
  }
}
