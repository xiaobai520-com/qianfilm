/**
 * 3D 导演台内置 Agent 的本地工具。
 *
 * 模型（DeepSeek / OpenAI function calling）只负责决定「怎么搭」；
 * 真正的写操作全部落在这个文件的 execute 里，直接调用 directorStore 的 actions。
 * 这样 Agent 和用户手动操作走同一条撤销栈、同一份持久化，不会出现
 * 「AI 搭的场景刷新就丢」。
 */
import {
  GEOMETRY_PRIMITIVE_OPTIONS,
  type GeometryPrimitiveType,
} from "../schema/directorProject";
import { BODY_TYPE_OPTIONS, type CharacterBodyType } from "../runtime/mannequin/bodyTypes";
import { useDirectorStore } from "../store/directorStore";

export type DirectorAgentTool = {
  name: string;
  description: string;
  parameters: Record<string, unknown>;
};

export type DirectorAgentToolResult = {
  content: Array<{ type: "text"; text: string }>;
  details: Record<string, unknown>;
};

const vec3 = {
  type: "array",
  items: { type: "number" },
  minItems: 3,
  maxItems: 3,
  description: "[x, y, z]",
};

const geometryTypes = GEOMETRY_PRIMITIVE_OPTIONS.map((item) => item.type);
const bodyTypes = BODY_TYPE_OPTIONS.map((item) => item.bodyType);

function textResult(value: unknown, details: Record<string, unknown> = {}): DirectorAgentToolResult {
  return {
    content: [{ type: "text", text: JSON.stringify(value ?? null) }],
    details,
  };
}

function asRecord(value: unknown): Record<string, unknown> {
  return value && typeof value === "object" && !Array.isArray(value) ? (value as Record<string, unknown>) : {};
}

function asVec3(value: unknown): [number, number, number] | undefined {
  if (!Array.isArray(value) || value.length !== 3) return undefined;
  const out = value.map((item) => Number(item));
  if (out.some((item) => !Number.isFinite(item))) return undefined;
  return out as [number, number, number];
}

function cleanName(value: unknown, fallback: string) {
  const name = typeof value === "string" ? value.trim().slice(0, 80) : "";
  return name || fallback;
}

function findCamera(ref: { id?: unknown; name?: unknown }) {
  const cameras = useDirectorStore.getState().project.cameras;
  const id = typeof ref.id === "string" ? ref.id.trim() : "";
  if (id) {
    const hit = cameras.find((item) => item.id === id);
    if (hit) return hit;
  }
  const name = typeof ref.name === "string" ? ref.name.trim().toLowerCase() : "";
  if (!name) return undefined;
  return cameras.find((item) => item.name.trim().toLowerCase() === name);
}

function findObject(ref: { id?: unknown; name?: unknown }) {
  const objects = useDirectorStore.getState().project.objects;
  const id = typeof ref.id === "string" ? ref.id.trim() : "";
  if (id) {
    const hit = objects.find((item) => item.id === id);
    if (hit) return hit;
  }
  const name = typeof ref.name === "string" ? ref.name.trim().toLowerCase() : "";
  if (!name) return undefined;
  return objects.find((item) => item.name.trim().toLowerCase() === name);
}

function objectSummary(item: {
  id: string;
  name: string;
  kind: string;
  transform: { position: readonly number[]; rotation: readonly number[]; scale: readonly number[] };
  geometryType?: string;
  bodyType?: string;
}) {
  return {
    id: item.id,
    name: item.name,
    kind: item.kind,
    geometryType: item.geometryType,
    bodyType: item.bodyType,
    position: [...item.transform.position].map((value) => Number(value.toFixed(3))),
    rotation: [...item.transform.rotation].map((value) => Number(value.toFixed(3))),
    scale: [...item.transform.scale].map((value) => Number(value.toFixed(3))),
  };
}

export const DIRECTOR_AGENT_TOOLS: DirectorAgentTool[] = [
  {
    name: "getScene",
    description:
      "读取当前导演台场景：现有物体（id/名称/类型/位置/旋转/缩放）、机位和场景设置。搭景前先调用一次；之后用这里的 id 或精确名称改动物体。",
    parameters: { type: "object", properties: {} },
  },
  {
    name: "addPrimitives",
    description:
      "批量创建立方体/球体/圆柱/圆环/圆锥/棱锥等基础几何体。适合搭墙、地面、桌面、座椅、路灯、道具。一次尽量传多个，减少来回。坐标 Y 向上，地面 y=0，单位米。",
    parameters: {
      type: "object",
      properties: {
        primitives: {
          type: "array",
          minItems: 1,
          maxItems: 60,
          items: {
            type: "object",
            properties: {
              type: { type: "string", enum: geometryTypes },
              name: { type: "string", description: "物体名，例如 左墙 / 长桌 / 桌面" },
              position: vec3,
              rotation: { ...vec3, description: "欧拉角（度），[x, y, z]" },
              scale: { ...vec3, description: "尺寸/缩放，[x, y, z]" },
              color: { type: "string", description: "十六进制颜色，例如 #8a6b4a" },
            },
            required: ["type"],
          },
        },
      },
      required: ["primitives"],
    },
  },
  {
    name: "addCharacters",
    description:
      "批量添加人物（程序化人体模型）。bodyType 可选 mannequin/female/broad/muscular/slim/teen/child/chibi。用于把剧本角色放进场景。",
    parameters: {
      type: "object",
      properties: {
        characters: {
          type: "array",
          minItems: 1,
          maxItems: 24,
          items: {
            type: "object",
            properties: {
              name: { type: "string" },
              bodyType: { type: "string", enum: bodyTypes },
              position: vec3,
              rotation: { ...vec3, description: "欧拉角（度）" },
              scale: vec3,
            },
            required: ["name"],
          },
        },
      },
      required: ["characters"],
    },
  },
  {
    name: "addCameras",
    description:
      "批量添加机位。position 是相机位置，target 是注视点；fov 是视野角度。按剧本镜头顺序添加，Agent 不需要知道内部 cam id。",
    parameters: {
      type: "object",
      properties: {
        cameras: {
          type: "array",
          minItems: 1,
          maxItems: 16,
          items: {
            type: "object",
            properties: {
              name: { type: "string" },
              position: vec3,
              target: vec3,
              fov: { type: "number", minimum: 10, maximum: 120 },
            },
            required: ["position", "target"],
          },
        },
      },
      required: ["cameras"],
    },
  },
  {
    name: "animateObjectPath",
    description:
      "给已有物体做位移动画：从它当前/起始位置，在 duration 秒内移动到 to。箭、球、飞行道具、走动的人物都用它。必须先 addPrimitives/addCharacters 创建物体。人物可传 motion=walk/run 让人物边走边动。",
    parameters: {
      type: "object",
      properties: {
        id: { type: "string", description: "目标物体 id（优先）" },
        name: { type: "string", description: "目标物体精确名称" },
        to: { ...vec3, description: "终点 [x,y,z]" },
        duration: { type: "number", minimum: 1, maximum: 60, description: "运动时长（秒）" },
        startTime: { type: "number", minimum: 0, maximum: 120, description: "从时间轴第几秒开始，默认 0" },
        motion: {
          type: "string",
          enum: ["stand", "walk", "run"],
          description: "人物动作；箭/道具不用传",
        },
      },
      required: ["to", "duration"],
    },
  },
  {
    name: "animateCameraFollow",
    description:
      "让机位在 duration 秒内跟着目标物体移动。必须先用 animateObjectPath 给目标做轨迹，再调用它。会自动切到该机位视角并开始播放。offset 是机位相对目标的偏移 [x,y,z]，不传则沿用机位当前相对位置。",
    parameters: {
      type: "object",
      properties: {
        cameraId: { type: "string", description: "机位 id（优先）" },
        cameraName: { type: "string", description: "机位精确名称，例如 机位01" },
        targetId: { type: "string", description: "被跟随物体的 id" },
        targetName: { type: "string", description: "被跟随物体的精确名称" },
        duration: { type: "number", minimum: 1, maximum: 60, description: "跟拍时长（秒）" },
        startTime: { type: "number", minimum: 0, maximum: 120, description: "从时间轴第几秒开始，默认 0" },
        offset: { ...vec3, description: "机位相对目标的偏移，例如 [0,1.2,4]" },
      },
      required: ["duration"],
    },
  },
  {
    name: "updateObjects",
    description:
      "按 id 或精确名称批量改物件的名称、位置、旋转、缩放、颜色、显隐。只传要改的字段。",
    parameters: {
      type: "object",
      properties: {
        edits: {
          type: "array",
          minItems: 1,
          maxItems: 60,
          items: {
            type: "object",
            properties: {
              id: { type: "string" },
              name: { type: "string", description: "要查找的当前名称" },
              newName: { type: "string" },
              position: vec3,
              rotation: { ...vec3, description: "欧拉角（度）" },
              scale: vec3,
              color: { type: "string" },
              visible: { type: "boolean" },
            },
          },
        },
      },
      required: ["edits"],
    },
  },
  {
    name: "updateCameras",
    description: "按 id 或精确名称改机位的位置、注视点、FOV、名称。",
    parameters: {
      type: "object",
      properties: {
        edits: {
          type: "array",
          minItems: 1,
          maxItems: 16,
          items: {
            type: "object",
            properties: {
              id: { type: "string" },
              name: { type: "string" },
              newName: { type: "string" },
              position: vec3,
              target: vec3,
              fov: { type: "number", minimum: 10, maximum: 120 },
            },
          },
        },
      },
      required: ["edits"],
    },
  },
  {
    name: "removeObjects",
    description: "按 id 或精确名称删除物件/机位。删除机位会同时移除它的相机。",
    parameters: {
      type: "object",
      properties: {
        targets: {
          type: "array",
          minItems: 1,
          maxItems: 40,
          items: {
            type: "object",
            properties: {
              id: { type: "string" },
              name: { type: "string" },
            },
          },
        },
      },
      required: ["targets"],
    },
  },
  {
    name: "setScene",
    description: "改场景设置：背景色、地面高度/显隐、网格吸附、标签显示。",
    parameters: {
      type: "object",
      properties: {
        backgroundColor: { type: "string" },
        groundHeight: { type: "number" },
        showGround: { type: "boolean" },
        snapToGrid: { type: "boolean" },
        showLabels: { type: "boolean" },
      },
    },
  },
];

export async function executeDirectorAgentTool(name: string, rawArgs: unknown): Promise<DirectorAgentToolResult> {
  const args = asRecord(rawArgs);
  const store = useDirectorStore.getState();

  if (name === "getScene") {
    const objects = store.project.objects.filter((item) => item.kind !== "camera").map(objectSummary);
    const cameraObjects = new Map(
      store.project.objects
        .filter((item) => item.kind === "camera" && item.linkedCameraId)
        .map((item) => [item.linkedCameraId as string, item]),
    );
    const cameras = store.project.cameras.map((camera) => {
      const object = cameraObjects.get(camera.id);
      return {
        id: camera.id,
        objectId: object?.id,
        name: camera.name,
        position: [...camera.transform.position].map((value) => Number(value.toFixed(3))),
        target: [...camera.target].map((value) => Number(value.toFixed(3))),
        fov: camera.fov,
        active: camera.id === store.project.activeCameraId,
      };
    });
    return textResult({
      scene: {
        backgroundColor: store.project.scene.backgroundColor,
        groundHeight: store.project.scene.groundHeight,
        showGround: store.project.scene.showGround,
        snapToGrid: store.project.scene.snapToGrid,
        showLabels: store.project.scene.showLabels,
      },
      objectCount: objects.length,
      objects,
      cameras,
      activeCameraId: store.project.activeCameraId,
      hint: "坐标 Y 向上，地面 y=0，单位米。用 id 或精确名称操作。",
    });
  }

  if (name === "addPrimitives") {
    const list = Array.isArray(args.primitives) ? args.primitives : [];
    if (!list.length) throw new Error("primitives 不能为空");
    const created: Array<{ id: string; name: string; type: string }> = [];
    for (const raw of list.slice(0, 60)) {
      const item = asRecord(raw);
      const type = String(item.type || "") as GeometryPrimitiveType;
      if (!geometryTypes.includes(type)) throw new Error(`不支持的基础几何体：${item.type}`);
      const placement = {
        name: typeof item.name === "string" ? item.name : undefined,
        position: asVec3(item.position),
        rotation: asVec3(item.rotation)?.map((value) => (value * Math.PI) / 180) as
          | [number, number, number]
          | undefined,
        scale: asVec3(item.scale),
        color: typeof item.color === "string" ? item.color : undefined,
      };
      const id = useDirectorStore.getState().addGeometryPrimitive(type, placement);
      const obj = useDirectorStore.getState().project.objects.find((entry) => entry.id === id);
      created.push({ id, name: obj?.name || placement.name || type, type });
    }
    return textResult({ ok: true, created, totalObjects: useDirectorStore.getState().project.objects.length });
  }

  if (name === "addCharacters") {
    const list = Array.isArray(args.characters) ? args.characters : [];
    if (!list.length) throw new Error("characters 不能为空");
    const created: Array<{ id: string; name: string; bodyType: string }> = [];
    const allowed = new Set<string>(bodyTypes);
    for (const raw of list.slice(0, 24)) {
      const item = asRecord(raw);
      const bodyType = (allowed.has(String(item.bodyType)) ? String(item.bodyType) : "mannequin") as CharacterBodyType;
      const id = useDirectorStore.getState().addPresetCharacter(bodyType, {
        name: cleanName(item.name, "角色"),
        position: asVec3(item.position),
        rotation: asVec3(item.rotation)?.map((value) => (value * Math.PI) / 180) as
          | [number, number, number]
          | undefined,
        scale: asVec3(item.scale),
      });
      const obj = useDirectorStore.getState().project.objects.find((entry) => entry.id === id);
      created.push({ id, name: obj?.name || String(item.name || "角色"), bodyType });
    }
    return textResult({ ok: true, created });
  }

  if (name === "addCameras") {
    const list = Array.isArray(args.cameras) ? args.cameras : [];
    if (!list.length) throw new Error("cameras 不能为空");
    const created: Array<{ id: string; name: string }> = [];
    for (const raw of list.slice(0, 16)) {
      const item = asRecord(raw);
      const position = asVec3(item.position);
      const target = asVec3(item.target);
      if (!position || !target) throw new Error("机位需要 position 和 target 两个 [x,y,z]");
      const fov = Number.isFinite(Number(item.fov)) ? Math.min(120, Math.max(10, Number(item.fov))) : 50;
      const id = useDirectorStore.getState().addCameraShot({ position, target, fov });
      const name = typeof item.name === "string" ? item.name.trim() : "";
      if (name) useDirectorStore.getState().updateCamera(id, { name: name.slice(0, 80) });
      const camera = useDirectorStore.getState().project.cameras.find((entry) => entry.id === id);
      created.push({ id, name: camera?.name || name || id });
    }
    return textResult({ ok: true, created });
  }

  if (name === "animateObjectPath") {
    const target = findObject({ id: args.id, name: args.name });
    if (!target) throw new Error(`找不到要移动的物体：${String(args.name || args.id || "")}`);
    const to = asVec3(args.to);
    if (!to) throw new Error("animateObjectPath 需要终点 to [x,y,z]");
    const duration = Math.min(60, Math.max(1, Number(args.duration) || 5));
    const startTime = Number.isFinite(Number(args.startTime)) ? Number(args.startTime) : 0;
    const motion =
      args.motion === "run" || args.motion === "walk" || args.motion === "stand"
        ? args.motion
        : undefined;
    useDirectorStore.getState().animateObjectPath(target.id, to, duration, startTime, motion);
    return textResult({
      ok: true,
      target: target.name,
      to,
      duration,
      startTime,
      hint: "物体轨迹已经写入时间轴；如果要镜头跟拍，继续调用 animateCameraFollow。",
    });
  }

  if (name === "animateCameraFollow") {
    const target = findObject({ id: args.targetId, name: args.targetName });
    if (!target) {
      throw new Error(`找不到被跟随物体：${String(args.targetName || args.targetId || "")}`);
    }
    const camera =
      findCamera({ id: args.cameraId, name: args.cameraName }) ??
      useDirectorStore.getState().project.cameras.find(
        (item) => item.id === useDirectorStore.getState().project.activeCameraId
      );
    if (!camera) throw new Error("场景里没有可用的机位，请先 addCameras");
    const duration = Math.min(60, Math.max(1, Number(args.duration) || 5));
    const startTime = Number.isFinite(Number(args.startTime)) ? Number(args.startTime) : 0;
    const offset = asVec3(args.offset);
    useDirectorStore.getState().animateCameraFollow(
      camera.id,
      target.id,
      duration,
      startTime,
      offset
    );
    return textResult({
      ok: true,
      camera: camera.name,
      target: target.name,
      duration,
      startTime,
      hint: "机位跟拍轨迹已写入时间轴，已切到机位视角并开始播放。",
    });
  }

  if (name === "updateObjects") {
    const edits = Array.isArray(args.edits) ? args.edits : [];
    const updated: Array<{ id: string; name: string; changes: string[] }> = [];
    const missing: string[] = [];
    for (const raw of edits.slice(0, 60)) {
      const item = asRecord(raw);
      const target = findObject({ id: item.id, name: item.name });
      if (!target) {
        missing.push(String(item.name || item.id || "?"));
        continue;
      }
      const changes: string[] = [];
      if (typeof item.newName === "string" && item.newName.trim() && item.newName.trim() !== target.name) {
        useDirectorStore.getState().updateObjectName(target.id, item.newName.trim().slice(0, 80));
        changes.push("name");
      }
      const position = asVec3(item.position);
      const rotation = asVec3(item.rotation)?.map((value) => (value * Math.PI) / 180) as
        | [number, number, number]
        | undefined;
      const scale = asVec3(item.scale);
      if (position || rotation || scale) {
        useDirectorStore.getState().updateObjectTransform(target.id, { position, rotation, scale });
        changes.push("transform");
      }
      if (typeof item.color === "string" && /^#[0-9a-f]{6}$/i.test(item.color)) {
        useDirectorStore.getState().updateObjectColor(target.id, item.color);
        changes.push("color");
      }
      if (typeof item.visible === "boolean") {
        const current = useDirectorStore.getState().project.objects.find((entry) => entry.id === target.id);
        if (current && current.visible !== item.visible) {
          useDirectorStore.getState().toggleObjectVisible(target.id);
          changes.push("visible");
        }
      }
      const after = useDirectorStore.getState().project.objects.find((entry) => entry.id === target.id);
      updated.push({ id: target.id, name: after?.name || target.name, changes });
    }
    return textResult({ ok: missing.length === 0, updated, missing });
  }

  if (name === "updateCameras") {
    const edits = Array.isArray(args.edits) ? args.edits : [];
    const updated: string[] = [];
    const missing: string[] = [];
    for (const raw of edits.slice(0, 16)) {
      const item = asRecord(raw);
      const id = typeof item.id === "string" ? item.id : "";
      const name = typeof item.name === "string" ? item.name.trim().toLowerCase() : "";
      const camera =
        store.project.cameras.find((entry) => entry.id === id) ||
        (name ? store.project.cameras.find((entry) => entry.name.trim().toLowerCase() === name) : undefined);
      if (!camera) {
        missing.push(String(item.name || item.id || "?"));
        continue;
      }
      const patch: Record<string, unknown> = {};
      if (typeof item.newName === "string" && item.newName.trim()) patch.name = item.newName.trim().slice(0, 80);
      const position = asVec3(item.position);
      const target = asVec3(item.target);
      if (position) {
        patch.transform = {
          ...camera.transform,
          position,
        };
      }
      if (target) patch.target = target;
      if (Number.isFinite(Number(item.fov))) patch.fov = Math.min(120, Math.max(10, Number(item.fov)));
      useDirectorStore.getState().updateCamera(camera.id, patch);
      updated.push(camera.id);
    }
    return textResult({ ok: missing.length === 0, updated, missing });
  }

  if (name === "removeObjects") {
    const targets = Array.isArray(args.targets) ? args.targets : [];
    const removed: string[] = [];
    const missing: string[] = [];
    for (const raw of targets.slice(0, 40)) {
      const item = asRecord(raw);
      const target = findObject({ id: item.id, name: item.name });
      if (!target) {
        missing.push(String(item.name || item.id || "?"));
        continue;
      }
      useDirectorStore.getState().selectObject(target.id);
      useDirectorStore.getState().deleteSelectedObject();
      removed.push(target.name);
    }
    return textResult({ ok: missing.length === 0, removed, missing });
  }

  if (name === "setScene") {
    const patch: Record<string, unknown> = {};
    if (typeof args.backgroundColor === "string") patch.backgroundColor = args.backgroundColor;
    if (Number.isFinite(Number(args.groundHeight))) patch.groundHeight = Number(args.groundHeight);
    if (typeof args.showGround === "boolean") patch.showGround = args.showGround;
    if (typeof args.snapToGrid === "boolean") patch.snapToGrid = args.snapToGrid;
    if (typeof args.showLabels === "boolean") patch.showLabels = args.showLabels;
    useDirectorStore.getState().updateScene(patch);
    return textResult({ ok: true, patch });
  }

  throw new Error(`未知工具：${name}`);
}