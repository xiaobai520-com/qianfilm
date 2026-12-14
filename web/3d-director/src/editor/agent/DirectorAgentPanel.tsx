import { Bot, Loader2, Send, Sparkles, Square, X } from "lucide-react";
import { useEffect, useRef, useState } from "react";
import {
  DirectorAgentSession,
  directorAgentToolLabel,
  readDirectorTextModel,
  type DirectorAgentToolEvent,
} from "./directorAgentClient";

type ChatRole = "user" | "assistant" | "error";

interface ChatMessage {
  id: string;
  role: ChatRole;
  text: string;
  tools?: DirectorAgentToolEvent[];
}

function messageId() {
  return `msg_${Date.now()}_${Math.random().toString(36).slice(2, 8)}`;
}

const WELCOME: ChatMessage = {
  id: "welcome",
  role: "assistant",
  text: "我是场景搭建助手。直接说「搭一个深夜办公室，两个人对坐」或「在场景中央加一张桌子和两把椅子」，我会调用几何体/角色/机位工具直接搭出来。",
};

export function DirectorAgentPanel() {
  const [open, setOpen] = useState(false);
  const [messages, setMessages] = useState<ChatMessage[]>([WELCOME]);
  const [input, setInput] = useState("");
  const [running, setRunning] = useState(false);
  const [status, setStatus] = useState("");
  const [modelName, setModelName] = useState("DeepSeek");
  const sessionRef = useRef<DirectorAgentSession | null>(null);
  const abortRef = useRef<AbortController | null>(null);
  const listRef = useRef<HTMLDivElement | null>(null);
  const inputRef = useRef<HTMLTextAreaElement | null>(null);

  useEffect(() => {
    const list = listRef.current;
    if (list) list.scrollTop = list.scrollHeight;
  }, [messages, status]);

  useEffect(() => {
    if (open) {
      window.setTimeout(() => inputRef.current?.focus(), 120);
      void readDirectorTextModel().then((model) => {
        if (model) setModelName(model);
      });
    }
  }, [open]);

  useEffect(
    () => () => {
      abortRef.current?.abort();
      void sessionRef.current?.close();
    },
    [],
  );

  function patchAssistant(id: string, patch: (current: ChatMessage) => ChatMessage) {
    setMessages((current) => current.map((message) => (message.id === id ? patch(message) : message)));
  }

  function upsertTool(id: string, event: DirectorAgentToolEvent) {
    patchAssistant(id, (message) => {
      const tools = [...(message.tools ?? [])];
      const index = tools.findIndex((tool) => tool.id === event.id);
      if (index >= 0) tools[index] = { ...tools[index], ...event };
      else tools.push(event);
      return { ...message, tools };
    });
  }

  async function send() {
    const prompt = input.trim();
    if (!prompt || running) return;
    setInput("");
    setRunning(true);
    setStatus("连接 Agent");
    const userMessage: ChatMessage = { id: messageId(), role: "user", text: prompt };
    const assistantId = messageId();
    const assistantMessage: ChatMessage = { id: assistantId, role: "assistant", text: "", tools: [] };
    setMessages((current) => [...current, userMessage, assistantMessage]);

    const controller = new AbortController();
    abortRef.current = controller;
    try {
      const session = sessionRef.current ?? new DirectorAgentSession();
      sessionRef.current = session;
      await session.ask(
        prompt,
        {
          onText: (text) => {
            setStatus("");
            patchAssistant(assistantId, (message) => ({ ...message, text }));
          },
          onTool: (event) => {
            setStatus(event.status === "running" ? directorAgentToolLabel(event.name) : "");
            upsertTool(assistantId, event);
          },
          onStatus: (message) => setStatus(message),
        },
        controller.signal,
      );
    } catch (error) {
      if (controller.signal.aborted) {
        patchAssistant(assistantId, (message) => ({
          ...message,
          text: message.text || "本轮已停止。",
        }));
      } else {
        const message = error instanceof Error ? error.message : "Agent 执行失败";
        setMessages((current) => [
          ...current.filter((item) => item.id !== assistantId || item.text.trim() || item.tools?.length),
          { id: messageId(), role: "error", text: message },
        ]);
      }
    } finally {
      setRunning(false);
      setStatus("");
      abortRef.current = null;
    }
  }

  function stop() {
    abortRef.current?.abort();
  }

  function closePanel() {
    abortRef.current?.abort();
    void sessionRef.current?.close();
    sessionRef.current = null;
    setOpen(false);
  }

  return (
    <>
      <button
        type="button"
        className={`director-agent-fab${open ? " is-open" : ""}`}
        aria-label="打开场景搭建 Agent"
        title="场景搭建 Agent"
        onClick={() => (open ? closePanel() : setOpen(true))}
      >
        <Sparkles aria-hidden="true" size={18} strokeWidth={1.9} />
        <span>Agent</span>
      </button>

      {open ? (
        <section className="director-agent-panel" aria-label="场景搭建 Agent">
          <header className="director-agent-head">
            <span className="director-agent-heading">
              <Bot aria-hidden="true" size={16} strokeWidth={1.9} />
              <strong>场景搭建 Agent</strong>
              <small title={modelName}>{modelName}</small>
            </span>
            <button type="button" className="director-agent-icon" aria-label="关闭 Agent" onClick={closePanel}>
              <X aria-hidden="true" size={15} strokeWidth={1.9} />
            </button>
          </header>

          <div ref={listRef} className="director-agent-list">
            {messages.map((message) => (
              <article key={message.id} className={`director-agent-message is-${message.role}`}>
                {message.text ? <p>{message.text}</p> : null}
                {message.tools?.length ? (
                  <div className="director-agent-tools">
                    {message.tools.map((tool) => (
                      <span key={tool.id} className={`director-agent-tool is-${tool.status}`} title={tool.detail || ""}>
                        {tool.status === "running" ? (
                          <Loader2 aria-hidden="true" size={11} strokeWidth={2} className="is-spin" />
                        ) : null}
                        {directorAgentToolLabel(tool.name)}
                        {tool.status === "error" ? " · 失败" : ""}
                      </span>
                    ))}
                  </div>
                ) : null}
              </article>
            ))}
            {status ? (
              <div className="director-agent-status">
                <Loader2 aria-hidden="true" size={12} strokeWidth={2} className="is-spin" />
                <span>{status}</span>
              </div>
            ) : null}
          </div>

          <footer className="director-agent-foot">
            <textarea
              ref={inputRef}
              value={input}
              rows={2}
              placeholder="例如：搭一个深夜办公室，两把椅子隔着办公桌，加两个人物和三个机位"
              disabled={running}
              onChange={(event) => setInput(event.target.value)}
              onKeyDown={(event) => {
                if (event.key === "Enter" && !event.shiftKey) {
                  event.preventDefault();
                  void send();
                }
              }}
            />
            {running ? (
              <button type="button" className="director-agent-send is-stop" aria-label="停止" onClick={stop}>
                <Square aria-hidden="true" size={13} strokeWidth={2.2} />
              </button>
            ) : (
              <button
                type="button"
                className="director-agent-send"
                aria-label="发送"
                disabled={!input.trim()}
                onClick={() => void send()}
              >
                <Send aria-hidden="true" size={14} strokeWidth={2} />
              </button>
            )}
          </footer>
        </section>
      ) : null}
    </>
  );
}