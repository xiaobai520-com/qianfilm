import { z } from 'zod'
import { mediaUrl } from '@/utils/media'
import { createDefaultDirectorProject, useDirectorStore } from '../store/directorStore'
import type { DirectorObject, DirectorSceneLight, DirectorTransform, GeometryPrimitiveType } from '../schema/directorProject'
import { DEFAULT_CHARACTER_LOOK, modelPartSchema } from '../schema/modelShape'

export interface DirectorImageSource {
  imageUrl: string
  fileName: string
  sourceNodeId?: string
  fallbackUrl?: string
}

export function directorImageSource(projectId: string, url: string, fileName: string, sourceNodeId?: string): DirectorImageSource {
  const imageUrl = mediaUrl(url)
  const mediaPath = imageUrl.split(/[?#]/, 1)[0]!
  const query = new URLSearchParams({ image: mediaPath })
  return {
    imageUrl, fileName, sourceNodeId,
    fallbackUrl: projectId && !/^(data:|blob:)/.test(imageUrl)
      ? `/qianapi/projects/${encodeURIComponent(projectId)}/director-image?${query}`
      : undefined,
  }
}

const color = z.string().regex(/^#[\da-f]{6}$/i)
const point = z.number().min(-60).max(60)
const size = z.number().min(0.02).max(60)
const list = <T extends z.ZodType>(schema: T, max: number) => z.array(schema).max(max).nullable().transform(values => values ?? [])
const parts = z.array(modelPartSchema).max(32).optional()
const proportion = z.number().min(0.65).max(1.45)
const characterLook = z.object({
  bodyType: z.enum(['mannequin', 'female', 'broad', 'muscular', 'slim', 'teen', 'child', 'chibi']).or(z.literal('')),
  hair: z.enum(['bald', 'short', 'long', 'bun']), hairColor: color,
  head: proportion, shoulders: proportion, waist: proportion, legs: proportion,
})
const sceneLight = z.object({
  type: z.enum(['ambient', 'directional', 'point', 'spot']),
  name: z.string().max(24).optional(),
  color,
  intensity: z.number().min(0).max(60),
  x: point, y: point, z: point,
  targetX: z.number().min(-60).max(60).optional(),
  targetY: z.number().min(-60).max(60).optional(),
  targetZ: z.number().min(-60).max(60).optional(),
  distance: z.number().min(0).max(60).optional(),
  angle: z.number().min(1).max(90).optional(),
  penumbra: z.number().min(0).max(1).optional(),
})
const sceneResult = z.object({
  title: z.string(), summary: z.string(),
  ground: z.object({ color, width: size, depth: size }),
  lighting: z.object({
    ambient: z.number().min(0).max(3).optional(),
    sun: z.number().min(0).max(5).optional(),
    exposure: z.number().min(0.2).max(3).optional(),
  }).optional(),
  lights: list(sceneLight, 8),
  characters: list(z.object({
    name: z.string(), species: z.enum(['human', 'animal']),
    x: point, z: point, facingX: z.number(), facingZ: z.number(), height: size,
    width: size.optional(), depth: size.optional(),
    build: z.enum(['slim', 'normal', 'heavy']), skin: color, top: color,
    bottom: color.optional(), look: characterLook.optional(), parts,
  }), 8),
  props: list(z.object({
    name: z.string(), shape: z.string(), x: point, y: point, z: point,
    sx: size, sy: size, sz: size, rotY: z.number().min(-360).max(360), color,
    parts,
  }), 48),
})

const primitiveShapes: Partial<Record<string, GeometryPrimitiveType>> = {
  sphere: 'sphere', cylinder: 'cylinder', cone: 'cone', torus: 'torus', capsule: 'sphere',
}

export function parseRecognizedScene(text: string) {
  return sceneResult.parse(JSON.parse(text))
}

type RecognizedScene = z.output<typeof sceneResult>
type RecognizedCharacter = RecognizedScene['characters'][number]
type RecognizedProp = RecognizedScene['props'][number]

function modelLook(character: RecognizedCharacter) {
  const { bodyType, ...look } = character.look || { ...DEFAULT_CHARACTER_LOOK, bodyType: '' as const }
  const builds = { slim: 'slim', normal: 'mannequin', heavy: 'broad' } as const
  return {
    bodyType: bodyType || builds[character.build],
    characterLook: { ...look, skin: character.skin, top: character.top, bottom: character.bottom || DEFAULT_CHARACTER_LOOK.bottom },
  }
}

export function applyRecognizedShape(result: RecognizedScene, target: DirectorObject) {
  const store = useDirectorStore.getState()
  const current = store.project.objects.find(object => object.id === target.id)
  if (!current || current.locked || current.kind !== target.kind) throw new Error('目标模型已不存在或已锁定')
  if (current !== target) {
    throw new Error('目标模型在识图期间已修改，可从历史记录重新应用造型')
  }
  if (target.kind === 'character') {
    const actor = result.characters.find((item) => item.species === 'human' && item.look)
    if (!actor) throw new Error('未识别到可用的人物造型')
    store.updateObjectShape(target.id, { ...modelLook(actor), modelParts: undefined, modelSize: undefined, sculpt: undefined })
  } else {
    const model = result.props.find((item) => item.parts?.length) || result.characters.find((item) => item.species === 'animal' && item.parts?.length)
    if (!model?.parts?.length) throw new Error('识图结果中没有可用的模型部件')
    store.updateObjectShape(target.id, { modelParts: model.parts, modelSize: recognizedModelSize(model), sculpt: undefined })
  }
  store.selectObject(target.id)
  return target.id
}

function recognizedModelSize(model: RecognizedProp | RecognizedCharacter): DirectorTransform['scale'] {
  if ('sx' in model) return [model.sx, model.sy, model.sz]
  return [model.width ?? model.height * 0.8, model.height, model.depth ?? model.height * 1.4]
}

export function importRecognizedScene(result: RecognizedScene, image: DirectorImageSource, replace: boolean) {
  const store = useDirectorStore.getState()
  const project = store.project
  const activePanorama = project.assets.find(asset => asset.id === project.panoramaAssetId && asset.kind === 'panorama')
  const referencePanorama = Boolean(activePanorama && (
    activePanorama.url === image.imageUrl ||
    (image.fallbackUrl && activePanorama.fallbackUrl === image.fallbackUrl)
  ))
  if (referencePanorama) store.removePanoramaAsset()
  const groundHeight = replace ? 0 : project.scene.groundHeight
  store.setTimelinePlaying(false)
  store.setPathToolActive(false)
  let firstPropId: string | undefined
  let firstCharacterId: string | undefined
  store.beginUndoBatch()
  try {
    if (replace) {
      store.replaceProject({
        ...project,
        scene: createDefaultDirectorProject().scene,
        assets: project.assets.filter(asset => asset.kind !== 'panorama' || asset.sourceNodeId),
        objects: [], cameras: [], activeCameraId: null, panoramaAssetId: null,
        timeline: { duration: project.timeline?.duration ?? 10, tracks: [] },
      })
      store.setTimelineTime(0)
      store.setViewMode('director')
    }
    const lightStamp = Date.now().toString(36)
    const aiLights: DirectorSceneLight[] = result.lights.map((light, index) => ({
      id: `ai_light_${lightStamp}_${index + 1}`,
      type: light.type,
      name: light.name,
      color: light.color,
      intensity: light.intensity,
      position: [light.x, light.y, light.z],
      target: light.type === 'directional' || light.type === 'spot'
        ? [light.targetX ?? 0, light.targetY ?? 1, light.targetZ ?? 0]
        : undefined,
      distance: light.distance,
      angle: light.angle,
      penumbra: light.penumbra,
    }))
    if (replace) {
      store.updateScene({
        ambientIntensity: result.lighting?.ambient ?? 1.15,
        sunIntensity: result.lighting?.sun ?? 1.2,
        exposure: result.lighting?.exposure ?? 1,
        lights: aiLights,
      })
    } else if (aiLights.length) {
      const existing = store.project.scene.lights ?? []
      store.updateScene({ lights: [...existing, ...aiLights].slice(0, 8) })
    }
    if (replace || !project.panoramaAssetId || (!result.props.length && !result.characters.length)) {
      store.addGeometryPrimitive('box', {
        name: `${result.title} · 地面`, position: [0, groundHeight - 0.06, 0],
        scale: [result.ground.width, 0.06, result.ground.depth], color: result.ground.color,
      })
    }
    for (const prop of result.props) {
      const shape = primitiveShapes[prop.shape] ?? 'box'
      const dimensions = recognizedModelSize(prop)
      const id = store.addGeometryPrimitive(shape, {
        name: prop.name, position: [prop.x, groundHeight + Math.max(-0.04, prop.y - prop.sy / 2), prop.z],
        rotation: [0, prop.rotY * Math.PI / 180, 0], color: prop.color,
        scale: prop.parts?.length ? undefined : dimensions,
        modelSize: prop.parts?.length ? dimensions : undefined,
        modelParts: prop.parts,
      })
      if (!firstPropId) firstPropId = id
    }
    for (const character of result.characters) {
      const placement = {
        name: character.name, position: [character.x, groundHeight, character.z] as [number, number, number],
        rotation: [0, Math.atan2(character.facingX, character.facingZ), 0] as [number, number, number],
      }
      if (character.species === 'animal') {
        const dimensions = recognizedModelSize(character)
        const id = store.addGeometryPrimitive('sphere', {
          ...placement, color: character.skin,
          scale: character.parts?.length ? undefined : dimensions,
          modelSize: character.parts?.length ? dimensions : undefined,
          modelParts: character.parts,
        })
        if (!firstPropId) firstPropId = id
      } else {
        const heightScale = character.height / 1.72
        const appearance = modelLook(character)
        const id = store.addPresetCharacter(appearance.bodyType, {
          ...placement, scale: [heightScale, heightScale, heightScale], color: character.top,
          characterLook: character.look ? appearance.characterLook : undefined,
        })
        if (!firstCharacterId) firstCharacterId = id
      }
    }
    if (replace) store.addCameraShot()
    const subject = firstCharacterId || firstPropId
    if (subject) store.selectObject(subject)
    return subject
  } finally {
    store.endUndoBatch()
  }
}
