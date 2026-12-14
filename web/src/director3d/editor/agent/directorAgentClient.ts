/**
 * 3D 导演台 Agent 的客户端循环。
 *
 * 直接复用主项目的 /qianapi/singleAgent：宿主负责模型（DeepSeek）与 function calling，
 * iframe 只声明客户端工具并执行场景写操作。会话是内存态，面板关闭时显式 close。
 */
import { DIRECTOR_AGENT_TOOLS, executeDirectorAgentTool } from "./directorAgentTools";

export interface DirectorAgentToolEvent {
  id: string;
  name: string;
  status: "running" | "success" | "error" | "interrupted";
  detail?: string;
}

export interface DirectorAgentCallbacks {
  onText: (text: string) => void;
  onThinking?: (text: string) => void;
  onTool: (event: DirectorAgentToolEvent) => void;
  onStatus?: (message: string) => void;
}

export interface DirectorAgentReply {
  text: string;
}

type AgentApiEnvelope<T> = {
  code?: number;
  message?: string;
  data?: T;
};

const API_BASE = "/qianapi";

const TOOL_LABELS: Record<string, string> = {
  getScene: "读取场景",
  addPrimitives: "创建几何体",
  addCharacters: "添加角色",
  addCameras: "添加机位",
  animateObjectPath: "制作运动轨迹",
  animateCameraFollow: "制作跟拍镜头",
  updateObjects: "调整物件",
  updateCameras: "调整机位",
  removeObjects: "删除物件",
  setScene: "调整场景设置",
};

export function directorAgentToolLabel(name: string) {
  return TOOL_LABELS[name] || name;
}

async function readJson<T>(response: Response): Promise<T> {
  const value = (await response.json().catch(() => null)) as (AgentApiEnvelope<T> & T) | null;
  if (!response.ok || !value) throw new Error(`请求失败（HTTP ${response.status}）`);
  // /config 返回的是裸对象；singleAgent/* 返回 {code,message,data}。
  if (value.code === undefined) return value as T;
  if (value.code !== 200) throw new Error(value.message || "请求失败");
  return (value.data ?? ({} as T)) as T;
}

async function postApi<T>(path: string, body: unknown, signal: AbortSignal): Promise<T> {
  const response = await fetch(`${API_BASE}${path}`, {
    method: "POST",
    headers: { "Content-Type": "application/json", "x-toonflow-workspace": "1" },
    body: JSON.stringify(body),
    signal,
  });
  return readJson<T>(response);
}

let cachedTextModel: string | undefined;

export async function readDirectorTextModel(signal?: AbortSignal): Promise<string> {
  if (cachedTextModel !== undefined) return cachedTextModel;
  try {
    const response = await fetch(`${API_BASE}/config`, { cache: "no-store", signal });
    const data = await readJson<{ textModel?: string; textModels?: string[] }>(response);
    const configured = String(data.textModel || "").trim();
    const list = [configured, ...(data.textModels || []).map((item) => String(item || "").trim())].filter(Boolean);
    // 用户明确要求导演台 Agent 对接 DeepSeek：站点默认模型是 GLM 时也要优先选 DeepSeek。
    cachedTextModel =
      list.find((item) => /^deepseek-v4\.1-flash/i.test(item)) ||
      list.find((item) => /^deepseek-/i.test(item)) ||
      configured ||
      list[0] ||
      "";
  } catch {
    cachedTextModel = "";
  }
  return cachedTextModel;
}

const SYSTEM_PROMPT = `你是「3D 导演台」里的场景搭建 Agent，直接操作当前三维场景，不是一个只会给建议的聊天机器人。

工作方式：
1. 用户让你搭景/改景时，先调用 getScene 读取现状（物体 id、名称、位置、机位）。
2. 用 addPrimitives 批量创建几何体：墙、地面、桌、椅、柜台、路灯、树、道具都用它。一次尽量多传几件，不要把同一步拆成很多次调用。
3. 剧本人物用 addCharacters 添加；每个角色给一个可读的中文名称和合理站位。
4. 机位用 addCameras 添加，position 是相机位置，target 是注视点；按镜头顺序命名「机位01」等。
5. 用户说「跟着 X 移动 / 镜头跟拍 / 飞出去 / 运动 N 秒」时，必须做完整动画：
   - 先用 addPrimitives/addCharacters 创建目标物体；
   - 调 animateObjectPath 给目标写运动轨迹；
   - 再调 animateCameraFollow 让机位跟拍目标。
   不要只摆静态机位，也不要只加物体不动。
6. 射箭场景：箭用细长圆柱（或圆锥）放在弓的位置，终点设靶心；用 animateObjectPath 让箭从弓飞到靶心，duration 按用户要求（例如 10 秒）；再 animateCameraFollow 跟箭。
7. 需要挪动/改色/删除时用 updateObjects、updateCameras、removeObjects，按 getScene 返回的 id 或精确名称操作。
8. 完成后用一两句中文说明你搭了什么。不要输出大段解释，不要询问确认，直接做。

坐标约定：Y 向上，地面 y=0，单位米；人站在地面上，桌面高度约 0.75 米；相机高度通常 1.4–2.2 米。
风格：先保证空间结构（墙、地面、主要家具）和人物站位，再补细节；不要堆无关物体。`;

export class DirectorAgentSession {
  private sessionId = "";
  private closed = false;

  async ensureSession(signal: AbortSignal): Promise<string> {
    if (this.sessionId) return this.sessionId;
    const data = await postApi<{ sessionId?: string }>(
      "/singleAgent/create",
      {
        directory: "",
        systemPrompt: SYSTEM_PROMPT,
        tools: DIRECTOR_AGENT_TOOLS.map((tool) => ({
          name: tool.name,
          description: tool.description,
          parameters: tool.parameters,
          executionMode: "sequential",
        })),
      },
      signal,
    );
    if (!data.sessionId) throw new Error("Agent 会话创建失败：宿主没有返回 sessionId");
    this.sessionId = data.sessionId;
    this.closed = false;
    return this.sessionId;
  }

  async ask(prompt: string, callbacks: DirectorAgentCallbacks, signal: AbortSignal): Promise<DirectorAgentReply> {
    const sessionId = await this.ensureSession(signal);
    const modelId = await readDirectorTextModel(signal);
    const response = await fetch(`${API_BASE}/singleAgent/run`, {
      method: "POST",
      headers: { "Content-Type": "application/json", "x-toonflow-workspace": "1" },
      body: JSON.stringify({
        sessionId,
        runId: crypto.randomUUID(),
        prompt,
        ...(modelId ? { modelId } : {}),
        thinkingLevel: "low",
        includeToolResults: false,
        compaction: true,
      }),
      signal,
    });
    if (!response.ok) {
      const value = (await response.json().catch(() => null)) as AgentApiEnvelope<unknown> | null;
      throw new Error(value?.message || `Agent 请求失败（HTTP ${response.status}）`);
    }
    if (!response.body) throw new Error("Agent 回复流为空");

    const reader = response.body.getReader();
    const decoder = new TextDecoder();
    let pending = "";
    let text = "";
    let completeText: string | undefined;

    const handleLine = async (line: string) => {
      const trimmed = line.trim();
      if (!trimmed) return;
      let event: Record<string, unknown>;
      try {
        event = JSON.parse(trimmed) as Record<string, unknown>;
      } catch {
        return;
      }
      const type = String(event.type || "");
      if (type === "text") {
        const nextText =
          typeof event.content === "string"
            ? event.content
            : text + (typeof event.delta === "string" ? event.delta : "");
        text = nextText;
        callbacks.onText(nextText);
        return;
      }
      if (type === "thinking" && typeof event.delta === "string") {
        callbacks.onThinking?.(event.delta);
        return;
      }
      if (type === "tool") {
        const tool = event.tool as Record<string, unknown> | undefined;
        if (!tool || typeof tool.id !== "string") return;
        const status = String(tool.status || "");
        if (!["running", "success", "error", "interrupted"].includes(status)) return;
        callbacks.onTool({
          id: tool.id,
          name: String(tool.name || ""),
          status: status as DirectorAgentToolEvent["status"],
          detail: typeof tool.result === "string" ? tool.result.slice(0, 1200) : undefined,
        });
        return;
      }
      if (type === "clientTool") {
        const callId = String(event.callId || "");
        const name = String(event.name || "");
        if (!callId || !name) return;
        const toolCallId = typeof event.toolCallId === "string" ? event.toolCallId : callId;
        callbacks.onStatus?.(directorAgentToolLabel(name));
        callbacks.onTool({ id: toolCallId, name, status: "running" });
        try {
          const result = await executeDirectorAgentTool(name, event.args);
          await postApi("/singleAgent/toolResult", { sessionId, callId, result }, signal);
          callbacks.onTool({ id: toolCallId, name, status: "success" });
        } catch (error) {
          const message = error instanceof Error ? error.message : "工具执行失败";
          callbacks.onTool({ id: toolCallId, name, status: "error", detail: message });
          await postApi("/singleAgent/toolResult", { sessionId, callId, error: message }, signal).catch(
            () => undefined,
          );
        }
        return;
      }
      if (type === "error") {
        throw new Error(String(event.message || "Agent 执行失败"));
      }
      if (type === "complete") {
        completeText = String(event.text || text || "");
        text = completeText;
      }
    };

    for (;;) {
      const chunk = await reader.read();
      pending += decoder.decode(chunk.value, { stream: !chunk.done });
      let index: number;
      while ((index = pending.indexOf("\n")) !== -1) {
        const line = pending.slice(0, index);
        pending = pending.slice(index + 1);
        await handleLine(line);
      }
      if (chunk.done) break;
    }
    if (pending.trim()) await handleLine(pending);
    reader.releaseLock();

    if (completeText === undefined) {
      throw new Error("Agent 没有正常完成本轮回复");
    }
    return { text: completeText };
  }

  async close() {
    if (!this.sessionId || this.closed) return;
    this.closed = true;
    const sessionId = this.sessionId;
    this.sessionId = "";
    await fetch(`${API_BASE}/singleAgent/control`, {
      method: "POST",
      headers: { "Content-Type": "application/json", "x-toonflow-workspace": "1" },
      body: JSON.stringify({ sessionId, action: "close" }),
    }).catch(() => undefined);
  }
}