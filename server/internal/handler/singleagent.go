package handler

// 白模预演节点的「内置创作 Agent」运行时。
//
// 节点插件（packages/nodes/trumanMap/src/singleAgent.ts）在自己进程里跑不了模型，
// 把整轮对话交给宿主，自己只当执行器：
//
//	POST /singleAgent/create     建会话，登记客户端工具（场景工具）描述 → { sessionId }
//	POST /singleAgent/run        跑一轮，NDJSON 流式回事件（text/thinking/tool/clientTool/error/complete/done）
//	POST /singleAgent/toolResult 客户端工具执行完，把结果回灌
//	POST /singleAgent/answer     提问器答复
//	POST /singleAgent/control    pause / resume / stop / close
//
// 与参考实现（apps/server/src/utils/singleAgent/index.ts）的差异：
//   - 参考实现挂 @earendil-works/pi-coding-agent SDK；本项目不引入 SDK，
//     直接用 OpenAI Chat Completions 的 function calling 跑一个最小 Agent 循环
//     （provider.StreamChatWithTools）。
//   - 会话只在内存里，进程重启即失效（参考实现也是内存态）。
//   - 只有「客户端工具」需要宿主参与：模型要调用场景工具时，宿主发 clientTool 事件，
//     阻塞等节点回 toolResult。node 服务工具（trumanMap/kiln*）与宿主工具插件本项目
//     都没有实现，按 400 明确拒绝，让节点走它的降级分支（只用场景工具）。

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"net/http"
	"os"
	"strings"
	"sync"
	"time"

	"github.com/gin-gonic/gin"
	"gorm.io/gorm"

	"qianfilm/internal/apperr"
	"qianfilm/internal/billing"
	"qianfilm/internal/middleware"
	"qianfilm/internal/model"
	"qianfilm/internal/provider"
)

// saID 生成 32 位十六进制会话 / 调用 id。
// 不引 github.com/google/uuid：node 侧只把它当不透明字符串，不需要 UUID 格式。
func saID() string {
	b := make([]byte, 16)
	if _, err := rand.Read(b); err != nil {
		return fmt.Sprintf("fallback-%d", time.Now().UnixNano())
	}
	return hex.EncodeToString(b)
}

// SingleAgentHandler 管理内存态的单次会话。
type SingleAgentHandler struct {
	rt *provider.Runtime
	db *gorm.DB
	ai *AIGatewayHandler

	mu       sync.Mutex
	sessions map[string]*saSession
}

// singleAgentDebug 打开后把每条出站事件打进日志。
// 默认关：Agent 一轮能出上百条事件，日志会迅速膨胀。排障时设环境变量重启即可。
var singleAgentDebug = strings.EqualFold(os.Getenv("QIANFILM_AGENT_DEBUG"), "1")

// saSession 一次「创作对话」。
type saSession struct {
	ID       string
	UserID   string
	Dir      string // 工作目录（相对 DataDir/workspaces/<user>）
	System   string
	Tools    map[string]saClientTool // 客户端工具：模型只能看到描述，执行在节点
	ToolList []map[string]any        // 送给模型的 tools 数组

	// 历史消息（OpenAI 原生形状），跨轮保留。
	History []map[string]any

	// 当前这一轮
	active *saRun

	closed bool
}

// saClientTool 节点声明的客户端工具。
type saClientTool struct {
	Name        string
	Description string
	Parameters  json.RawMessage
}

// saRun 一次 run 请求的生命周期。
type saRun struct {
	ID     string
	ctx    context.Context
	cancel context.CancelFunc

	pauseReq bool
	paused   bool

	// message 本轮第几条模型回复（从 1 开始）。节点侧按 blockId 的冒号前缀
	// 认「这是同一条消息的不同块」，接续生成时必须换号，否则新一轮的正文
	// 会覆盖掉上一轮界面上的内容。
	message int

	mu     sync.Mutex                // 保护 calls / paused / message / resume
	signal chan struct{}             // 每次 resume 关闭并换新，等待方 select 它
	calls  map[string]*saPendingCall // callId → 等待节点的客户端工具
}

// blockID 拼 "<消息序号>:<块序号>"。
func (r *saRun) blockID(block int) string {
	r.mu.Lock()
	msg := r.message
	r.mu.Unlock()
	return fmt.Sprintf("%d:%d", msg, block)
}

// nextMessage 进入下一条模型回复。
func (r *saRun) nextMessage() {
	r.mu.Lock()
	r.message++
	r.mu.Unlock()
}

// pause 请求暂停：正在跑的工具/模型请求不打断，等下一个动作点停下。
func (r *saRun) pause() {
	r.mu.Lock()
	r.pauseReq = true
	r.paused = true
	r.mu.Unlock()
}

// resume 取消暂停并唤醒等待点。
func (r *saRun) resume() {
	r.mu.Lock()
	r.pauseReq = false
	r.paused = false
	if r.signal != nil {
		close(r.signal)
		r.signal = make(chan struct{})
	}
	r.mu.Unlock()
}

// waitGate 每个动作前调用：暂停时阻塞到恢复，取消时返回错误。
func (r *saRun) waitGate() error {
	for {
		if err := r.ctx.Err(); err != nil {
			return err
		}
		r.mu.Lock()
		paused, wait := r.paused, r.signal
		r.mu.Unlock()
		if !paused {
			return nil
		}
		select {
		case <-wait:
		case <-r.ctx.Done():
			return r.ctx.Err()
		}
	}
}

// saPendingCall 一个等待节点执行的客户端工具调用。
type saPendingCall struct {
	Finish chan saToolOutcome
}

type saToolOutcome struct {
	Result any
	Error  string
}

func NewSingleAgentHandler(rt *provider.Runtime, db *gorm.DB, ai *AIGatewayHandler) *SingleAgentHandler {
	return &SingleAgentHandler{
		rt: rt, db: db, ai: ai,
		sessions: map[string]*saSession{},
	}
}

// ---------------------------------------------------------------- 会话查找

func (h *SingleAgentHandler) session(sessionID, userID string) (*saSession, error) {
	h.mu.Lock()
	s := h.sessions[sessionID]
	h.mu.Unlock()
	if s == nil || s.closed {
		return nil, apperr.WithCode(http.StatusNotFound, "ENOENT", "临时对话不存在或已关闭")
	}
	if s.UserID != userID {
		return nil, apperr.Forbidden("无权访问该对话")
	}
	return s, nil
}

// ---------------------------------------------------------------- create

type saCreateToolRef struct {
	// 字符串引用（插件名 / 节点服务名）与对象引用共用这一个结构。
	Name        string          `json:"name"`
	Description string          `json:"description"`
	Parameters  json.RawMessage `json:"parameters"`
	Plugin      string          `json:"plugin"`
	Node        string          `json:"node"`
	Names       []string        `json:"names"`
}

type saCreateRequest struct {
	Directory    string            `json:"directory"`
	SystemPrompt string            `json:"systemPrompt"`
	Tools        []json.RawMessage `json:"tools"`
}

// Create POST /singleAgent/create
func (h *SingleAgentHandler) Create(c *gin.Context) {
	userID := middleware.UserID(c)
	var req saCreateRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		apperr.Fail(c, apperr.WithStatus(http.StatusBadRequest, "请求参数格式有误"))
		return
	}

	rel, err := h.resolveDir(userID, req.Directory)
	if err != nil {
		apperr.Fail(c, err)
		return
	}

	session := &saSession{
		ID:     saID(),
		UserID: userID,
		Dir:    rel,
		System: strings.TrimSpace(req.SystemPrompt),
		Tools:  map[string]saClientTool{},
	}

	names := map[string]bool{}
	for _, raw := range req.Tools {
		tool, perr := parseSingleAgentTool(raw)
		if perr != nil {
			apperr.Fail(c, perr)
			return
		}
		if tool == nil {
			continue
		}
		if names[tool.Name] {
			apperr.Fail(c, apperr.WithStatus(http.StatusBadRequest, "工具名称重复："+tool.Name))
			return
		}
		names[tool.Name] = true
		session.Tools[tool.Name] = *tool
		session.ToolList = append(session.ToolList, map[string]any{
			"type": "function",
			"function": map[string]any{
				"name":        tool.Name,
				"description": tool.Description,
				"parameters":  normalizeSchema(tool.Parameters),
			},
		})
	}

	h.mu.Lock()
	h.sessions[session.ID] = session
	h.mu.Unlock()

	c.JSON(http.StatusOK, gin.H{"code": 200, "message": "ok", "data": gin.H{"sessionId": session.ID}})
}

// parseSingleAgentTool 解析 tools 数组里的一项。
//
// 四种形态（与参考实现一致）：
//   - "trumanMap"                       插件名 / 节点服务名
//   - {plugin:"x", names:[...]}         插件里的部分工具
//   - {node:"x", names:[...]}           节点服务里的部分工具
//   - {name, description, parameters}   客户端工具（节点自己执行）
//
// 本项目只实现最后一种（客户端工具）。前三种是宿主机身上的插件/服务工具，
// 本项目没有对应的执行器，一律**静默跳过**：
//
//   - 为什么不能返 400：节点侧对 create 的 400 只有一条降级分支，判据是
//     rawMessage 恰好等于「工具插件 trumanMap 未安装或未启用」，命中后直接抛
//     「建模工具未安装，请到插件市场启用」并终止整轮 —— 一句话自动布景直接废掉。
//     其它 400 文案它也不认，只会报「创建创作会话失败」。
//   - 静默跳过的后果只是模型看不到 kiln*/askUser/read 这些工具，
//     场景工具（addAsset/worldSubmit/...）照常可用，这正是当前能交付的能力边界。
func parseSingleAgentTool(raw json.RawMessage) (*saClientTool, error) {
	var asString string
	if json.Unmarshal(raw, &asString) == nil {
		return nil, nil
	}
	var ref saCreateToolRef
	if err := json.Unmarshal(raw, &ref); err != nil {
		return nil, apperr.WithStatus(http.StatusBadRequest, "工具描述格式有误")
	}
	if ref.Name != "" {
		if ref.Description == "" {
			ref.Description = ref.Name
		}
		return &saClientTool{Name: ref.Name, Description: ref.Description, Parameters: ref.Parameters}, nil
	}
	// plugin / node 引用：没有执行器，跳过。
	return nil, nil
}

// normalizeSchema 兜底成合法的 JSON Schema。
// 有些工具声明 parameters 时不写 type，直接给 properties；OpenAI 硬要求 type=object。
func normalizeSchema(raw json.RawMessage) any {
	if len(raw) == 0 || string(raw) == "null" {
		return map[string]any{"type": "object", "properties": map[string]any{}}
	}
	var schema map[string]any
	if json.Unmarshal(raw, &schema) != nil {
		return map[string]any{"type": "object", "properties": map[string]any{}}
	}
	if _, ok := schema["type"]; !ok {
		schema["type"] = "object"
	}
	if _, ok := schema["properties"]; !ok {
		schema["properties"] = map[string]any{}
	}
	return schema
}

// resolveDir 校验并归一化工作目录。空目录 = 临时目录（会话结束即丢弃）。
func (h *SingleAgentHandler) resolveDir(userID, dir string) (string, error) {
	dir = strings.TrimSpace(dir)
	if dir == "" {
		return "", nil
	}
	if userID == "" {
		return "", apperr.Unauthorized("请先登录")
	}
	clean := sanitizeSegment(dir)
	if clean == "" {
		return "", apperr.WithStatus(http.StatusBadRequest, "工作目录名称无效")
	}
	return clean, nil
}

// ---------------------------------------------------------------- run

type saHistoryImage struct {
	MimeType string `json:"mimeType"`
	Data     string `json:"data"`
}

type saRunRequest struct {
	SessionID          string           `json:"sessionId"`
	RunID              string           `json:"runId"`
	Prompt             string           `json:"prompt"`
	Images             []saHistoryImage `json:"images"`
	ProviderID         string           `json:"providerId"`
	ModelID            string           `json:"modelId"`
	ThinkingLevel      string           `json:"thinkingLevel"`
	IncludeToolResults *bool            `json:"includeToolResults"`
	Compaction         *bool            `json:"compaction"`
}

// Run POST /singleAgent/run —— NDJSON 流。
func (h *SingleAgentHandler) Run(c *gin.Context) {
	userID := middleware.UserID(c)
	var req saRunRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		apperr.Fail(c, apperr.WithStatus(http.StatusBadRequest, "请求参数格式有误"))
		return
	}
	session, err := h.session(req.SessionID, userID)
	if err != nil {
		apperr.Fail(c, err)
		return
	}
	if strings.TrimSpace(req.Prompt) == "" {
		apperr.Fail(c, apperr.WithStatus(http.StatusBadRequest, "本轮没有内容"))
		return
	}

	h.mu.Lock()
	if session.active != nil {
		h.mu.Unlock()
		apperr.Fail(c, apperr.Conflict("此对话正在运行，请等待当前回复完成"))
		return
	}
	// 客户端断开（节点被关掉/取消）也要让 Agent 循环尽快退出，否则工具调用会一直挂着。
	//
	// 注意：不能只靠 c.Request.Context()。gin/net-http 只有在**再次读写**这个
	// 连接时才会发现对端已断开；Agent 卡在等 toolResult 时既没读也没写，
	// 那条"僵尸 run"会永远占着 session.active，之后所有请求都被 409 挡回去。
	// 所以额外挂一个 20 分钟硬上限，任何一轮都必须在此之前收尾。
	ctx, cancel := context.WithTimeout(c.Request.Context(), 20*time.Minute)
	run := &saRun{
		ID:     req.RunID,
		ctx:    ctx,
		cancel: cancel,
		signal: make(chan struct{}),
		calls:  map[string]*saPendingCall{},
	}
	session.active = run
	h.mu.Unlock()

	defer func() {
		h.mu.Lock()
		session.active = nil
		h.mu.Unlock()
		cancel()
	}()

	// NDJSON 流：写法与 job.go 的 SSE 逐行对齐（那边线上验证过）。
	//
	// 踩过的坑（现象都是「服务端日志说写成功，客户端一个字节收不到」）：
	//  1. 先调 c.Status(200) 会把响应头提前提交，之后 Write 进 gin 的 body 缓冲
	//     却不会被推走 —— 必须让第一次 Write 隐式提交。
	//  2. http.Server 的 WriteTimeout=5min 是**整条响应**的绝对截止时间，
	//     Agent 一轮几十秒、叠几轮必然超时。清掉，改由心跳判存活。
	//  3. 每写一条都要 Flush，否则数据憋在 bufio 里客户端看不到进度。
	c.Header("Content-Type", "application/x-ndjson; charset=utf-8")
	c.Header("Cache-Control", "no-cache")
	c.Header("Connection", "keep-alive")
	c.Header("X-Accel-Buffering", "no")

	flusher, ok := c.Writer.(http.Flusher)
	if !ok {
		apperr.Fail(c, apperr.New("当前连接不支持流式输出"))
		return
	}
	if rc := http.NewResponseController(c.Writer); rc != nil {
		_ = rc.SetWriteDeadline(time.Time{})
	}

	// 一条事件 = 一行 JSON + "\n"。只用一个 mutex 串行化，
	// 保证心跳空行不会插进某条事件中间把 JSON 劈开。
	writeLine := func(line string) error {
		if _, err := fmt.Fprint(c.Writer, line); err != nil {
			return err
		}
		flusher.Flush()
		if singleAgentDebug {
			log.Printf("[singleAgent] flush ok writer=%T size=%d", c.Writer, c.Writer.Size())
		}
		return nil
	}

	var writeMu sync.Mutex
	write := func(event map[string]any) {
		// 事件同时落一份日志：节点是黑盒，UI 卡住时只能靠这里判断
		// 「卡在等模型」还是「卡在等工具结果」。
		// text/thinking 的增量是逐片上报的，只记首片，否则一条回复能刷几百行。
		if singleAgentDebug {
			switch event["type"] {
			case "text", "thinking":
				if _, hasDone := event["done"]; hasDone {
					log.Printf("[singleAgent] %s final len=%d", event["type"], len(strOf(event["content"])))
				}
			default:
				if raw, err := json.Marshal(event); err == nil {
					log.Printf("[singleAgent] %s %s", event["type"], clipForEvent(string(raw), 600))
				}
			}
		}
		payload, err := json.Marshal(event)
		if err != nil {
			return
		}
		writeMu.Lock()
		err = writeLine(string(payload) + "\n")
		writeMu.Unlock()
		if singleAgentDebug {
			log.Printf("[singleAgent] wrote type=%s bytes=%d err=%v", event["type"], len(payload)+1, err)
		}
		if err != nil {
			// 对端已经走了：立刻取消本轮，别让它继续占着 session.active。
			cancel()
		}
	}

	// 心跳：节点侧有「10 分钟没有任何进展就停」的看门狗，长时间工具调用期间必须有输出。
	heartbeatStop := make(chan struct{})
	go func() {
		ticker := time.NewTicker(15 * time.Second)
		defer ticker.Stop()
		for {
			select {
			case <-ticker.C:
				writeMu.Lock()
				err := writeLine("\n")
				writeMu.Unlock()
				if err != nil {
					cancel()
					return
				}
			case <-heartbeatStop:
				return
			case <-run.ctx.Done():
				return
			}
		}
	}()
	defer close(heartbeatStop)

	cfg := h.ai.effectiveModel(userID, req.ModelID)
	if cfg == nil {
		write(map[string]any{"type": "error", "message": "当前账号无法使用所选文本模型"})
		return
	}
	h.loop(middleware.CurrentUser(c), session, run, req, cfg, write)

	write(map[string]any{"type": "done"})
}

// loop Agent 主循环：模型 → 工具 → 模型 …直到模型不再要工具。
func (h *SingleAgentHandler) loop(user *model.User, session *saSession, run *saRun, req saRunRequest, cfg *provider.Config, write func(map[string]any)) {
	write(map[string]any{"type": "status", "status": "running"})

	// 本轮用户消息
	userMsg := map[string]any{"role": "user"}
	if len(req.Images) > 0 {
		parts := []any{map[string]any{"type": "text", "text": req.Prompt}}
		for _, img := range req.Images {
			if img.Data == "" || img.MimeType == "" {
				continue
			}
			parts = append(parts, map[string]any{
				"type":      "image_url",
				"image_url": map[string]any{"url": "data:" + img.MimeType + ";base64," + img.Data},
			})
		}
		userMsg["content"] = parts
	} else {
		userMsg["content"] = req.Prompt
	}

	messages := make([]map[string]any, 0, len(session.History)+2)
	if session.System != "" {
		messages = append(messages, map[string]any{"role": "system", "content": session.System})
	}
	// turn 只收这一轮新增的消息（从 user 开始），轮末整体并进 history。
	var turn []map[string]any
	messages = append(messages, session.History...)
	messages = append(messages, userMsg)
	turn = append(turn, userMsg)

	commit := func() {
		session.History = append(session.History, turn...)
		turn = nil
	}

	const maxSteps = 48
	var lastText string

	for step := 0; step < maxSteps; step++ {
		if err := run.waitGate(); err != nil {
			write(map[string]any{"type": "error", "message": "本次回复已停止"})
			return
		}
		run.nextMessage()

		result, err := h.streamStep(user, run, cfg, messages, session.ToolList, write)
		if err != nil {
			if errors.Is(err, errTruncatedOutput) {
				// 文案必须能命中节点的 truncatedReply 正则，它据此判断「接着生成」而不是失败。
				// 已做成的工具结果留在 history 里，用户发「继续」能从断点接着做。
				commit()
				write(map[string]any{"type": "error", "message": "模型回复因长度限制被截断，未能完整生成回答。"})
				return
			}
			write(map[string]any{"type": "error", "message": err.Error()})
			return
		}
		if result.Text != "" {
			lastText = result.Text
		}

		// 没有工具调用：本轮结束
		if len(result.ToolCalls) == 0 {
			done := map[string]any{"role": "assistant", "content": result.Text}
			messages = append(messages, done)
			turn = append(turn, done)
			commit()
			write(map[string]any{"type": "complete", "text": result.Text, "toolResults": []any{}})
			return
		}

		// 把 assistant 的 tool_calls 原样记进历史，否则下一轮模型看不到自己要求过什么
		assistant := map[string]any{"role": "assistant", "content": result.Text}
		calls := make([]any, 0, len(result.ToolCalls))
		for _, call := range result.ToolCalls {
			calls = append(calls, map[string]any{
				"id":   call.ID,
				"type": "function",
				"function": map[string]any{
					"name":      call.Name,
					"arguments": call.Arguments,
				},
			})
		}
		assistant["tool_calls"] = calls
		messages = append(messages, assistant)
		turn = append(turn, assistant)

		for _, call := range result.ToolCalls {
			if err := run.waitGate(); err != nil {
				commit()
				write(map[string]any{"type": "error", "message": "本次回复已停止"})
				return
			}
			args := decodeArgs(call.Arguments)

			tool, known := session.Tools[call.Name]
			if !known {
				// 模型编了个不存在的工具名：回一句让它自己纠正，别整轮失败。
				reject := `{"ok":false,"error":"工具 ` + call.Name + ` 不存在"}`
				msg := map[string]any{"role": "tool", "tool_call_id": call.ID, "content": reject}
				messages = append(messages, msg)
				turn = append(turn, msg)
				write(map[string]any{"type": "tool", "blockId": call.ID, "tool": map[string]any{
					"id": call.ID, "name": call.Name, "status": "error",
					"args": args, "result": reject,
				}})
				continue
			}

			// 交给节点执行：发 clientTool 事件，阻塞等 /toolResult。
			write(map[string]any{"type": "tool", "blockId": call.ID, "tool": map[string]any{
				"id": call.ID, "name": call.Name, "status": "running", "args": args,
			}})
			pending := &saPendingCall{Finish: make(chan saToolOutcome, 1)}
			callID := saID()
			run.mu.Lock()
			run.calls[callID] = pending
			run.mu.Unlock()
			write(map[string]any{
				"type": "clientTool", "callId": callID, "toolCallId": call.ID,
				"name": tool.Name, "args": args,
			})

			var outcome saToolOutcome
			select {
			case outcome = <-pending.Finish:
			case <-run.ctx.Done():
				run.mu.Lock()
				delete(run.calls, callID)
				run.mu.Unlock()
				commit()
				write(map[string]any{"type": "error", "message": "本次回复已停止"})
				return
			}
			run.mu.Lock()
			delete(run.calls, callID)
			run.mu.Unlock()

			content, images := flattenToolResult(outcome)
			toolMsg := map[string]any{"role": "tool", "tool_call_id": call.ID, "content": content}
			messages = append(messages, toolMsg)
			turn = append(turn, toolMsg)

			// tool 事件只带状态和文字摘要：节点收到 success 就把这条调用标记成完成，
			// 结果正文它已经从自己的 execute 返回值里知道了，再塞一遍只是浪费带宽。
			status := "success"
			if outcome.Error != "" {
				status = "error"
			}
			toolEvent := map[string]any{"id": call.ID, "name": call.Name, "status": status}
			if status == "error" {
				toolEvent["result"] = clipForEvent(content, 12000)
			}
			write(map[string]any{"type": "tool", "blockId": call.ID, "tool": toolEvent})

			// 图片只能走 toolResult 事件：节点把它渲染成对话里的缩略图。
			if len(images) > 0 {
				write(map[string]any{"type": "toolResult", "id": call.ID, "name": call.Name,
					"result": map[string]any{"content": images, "details": map[string]any{}}})
			}
		}
	}

	write(map[string]any{"type": "complete", "text": lastText, "toolResults": []any{}})
}

// streamStep 发一次模型请求，把增量转成节点认识的事件。
//
// blockId 形如 "<本轮轮次>:<块序号>"：节点用它区分同一条回复里的多个块，
// 也用它前缀解析出「这是第几条消息」来统计回复长度（判断是不是撞了输出上限）。
// 同一轮里思考固定 0 号块、正文固定 1 号块，和参考实现的一次性编号一致。
func (h *SingleAgentHandler) streamStep(
	user *model.User,
	run *saRun,
	cfg *provider.Config,
	messages []map[string]any,
	tools []map[string]any,
	write func(map[string]any),
) (*provider.StreamResult, error) {
	base, _ := cfg.TextEndpoint()
	if strings.TrimSpace(base) == "" {
		return nil, errors.New("文本模型未配置，请到后台「服务商配置」填写文本模型")
	}
	ctx, cancel := context.WithTimeout(run.ctx, 5*time.Minute)
	defer cancel()
	finish, err := h.ai.beginTextCall(ctx, user, cfg, billing.CanvasAgentPricing, messages, tools, 0)
	if err != nil {
		return nil, err
	}
	var usage map[string]any
	processed := false
	defer func() { finish(usage, processed) }()
	client := &http.Client{}

	// 增量回调里只动这两个标志，不需要锁：StreamChatWithTools 是单协程顺序回调的。
	textOpen := false
	thinkingOpen := false
	delta := func(text, thinking string) {
		if thinking != "" {
			processed = true
			write(map[string]any{"type": "thinking", "blockId": run.blockID(thinkingBlock), "delta": thinking})
			thinkingOpen = true
		}
		if text != "" {
			processed = true
			write(map[string]any{"type": "text", "blockId": run.blockID(textBlock), "delta": text})
			textOpen = true
		}
	}

	result, err := provider.StreamChatWithTools(ctx, client, cfg, messages, tools, 0.3, delta)
	if err != nil {
		if errors.Is(err, provider.ErrNoToolSupport) {
			// 网关不支持 function calling：去掉工具再跑一次，至少让用户拿到一段文字说明，
			// 而不是抛一个他看不懂的 400。
			write(map[string]any{"type": "status", "status": "running", "message": "当前模型不支持工具调用，本轮只生成文字说明", "warning": true})
			result, err = provider.StreamChatWithTools(ctx, client, cfg, messages, nil, 0.3, delta)
		}
		if err != nil {
			if run.ctx.Err() != nil {
				return nil, errors.New("本次回复已停止")
			}
			return nil, err
		}
	}
	usage = result.Usage
	processed = processed || len(result.ToolCalls) > 0
	// 补发 done：节点侧靠 done 收尾气泡（只发 delta 的话气泡会一直转圈）。
	if thinkingOpen {
		write(map[string]any{"type": "thinking", "blockId": run.blockID(thinkingBlock), "content": result.Thinking, "done": true})
	}
	if textOpen {
		write(map[string]any{"type": "text", "blockId": run.blockID(textBlock), "content": result.Text, "done": true})
	}
	if result.FinishReason == "length" && len(result.ToolCalls) == 0 {
		// 节点侧按文案识别截断（truncatedReply 正则），换成「输出上限」它就认不出来，
		// 会当成普通失败直接抛给用户。这里必须带上「长度限制被截断」原话。
		return result, errTruncatedOutput
	}
	return result, nil
}

// errTruncatedOutput 模型撞到单次输出上限。
var errTruncatedOutput = errors.New("truncated")

// 一条回复里的固定块编号。
const (
	thinkingBlock = 0
	textBlock     = 1
)

// ---------------------------------------------------------------- toolResult

type saToolResultRequest struct {
	SessionID string          `json:"sessionId"`
	CallID    string          `json:"callId"`
	Result    json.RawMessage `json:"result"`
	Error     *string         `json:"error"`
	Partial   bool            `json:"partial"`
}

// ToolResult POST /singleAgent/toolResult
func (h *SingleAgentHandler) ToolResult(c *gin.Context) {
	userID := middleware.UserID(c)
	var req saToolResultRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		apperr.Fail(c, apperr.WithStatus(http.StatusBadRequest, "请求参数格式有误"))
		return
	}
	session, err := h.session(req.SessionID, userID)
	if err != nil {
		apperr.Fail(c, err)
		return
	}
	run := h.activeRun(session)
	if run == nil {
		apperr.Fail(c, apperr.WithCode(http.StatusNotFound, "ENOENT", "工具调用不存在或已结束"))
		return
	}
	run.mu.Lock()
	call := run.calls[req.CallID]
	run.mu.Unlock()
	if call == nil {
		apperr.Fail(c, apperr.WithCode(http.StatusNotFound, "ENOENT", "工具调用不存在或已结束"))
		return
	}
	// partial 是中间进度，节点只用来刷界面；Agent 循环不消费，直接 200 吞掉。
	if req.Partial {
		c.JSON(http.StatusOK, gin.H{"code": 200, "message": "ok", "data": nil})
		return
	}

	outcome := saToolOutcome{}
	if req.Error != nil {
		outcome.Error = *req.Error
	} else {
		outcome.Result = req.Result
	}
	select {
	case call.Finish <- outcome:
	default:
	}
	c.JSON(http.StatusOK, gin.H{"code": 200, "message": "ok", "data": nil})
}

// ---------------------------------------------------------------- answer

// Answer POST /singleAgent/answer
//
// 本项目没有实现 askUser 工具（它属于宿主工具插件），所以永远不会有待答提问。
// 返回 404 让节点把卡片关掉，而不是让它以为提问还在挂着。
func (h *SingleAgentHandler) Answer(c *gin.Context) {
	userID := middleware.UserID(c)
	var req struct {
		SessionID string `json:"sessionId"`
		CallID    string `json:"callId"`
	}
	if err := c.ShouldBindJSON(&req); err != nil {
		apperr.Fail(c, apperr.WithStatus(http.StatusBadRequest, "请求参数格式有误"))
		return
	}
	if _, err := h.session(req.SessionID, userID); err != nil {
		apperr.Fail(c, err)
		return
	}
	apperr.Fail(c, apperr.WithCode(http.StatusNotFound, "ENOENT", "提问不属于此对话或已结束"))
}

// ---------------------------------------------------------------- control

// Control POST /singleAgent/control
func (h *SingleAgentHandler) Control(c *gin.Context) {
	userID := middleware.UserID(c)
	var req struct {
		SessionID string `json:"sessionId"`
		RunID     string `json:"runId"`
		Action    string `json:"action"`
	}
	if err := c.ShouldBindJSON(&req); err != nil {
		apperr.Fail(c, apperr.WithStatus(http.StatusBadRequest, "请求参数格式有误"))
		return
	}
	if req.Action == "close" {
		h.close(sessionIDOf(req.SessionID), userID)
		c.JSON(http.StatusOK, gin.H{"code": 200, "message": "ok", "data": gin.H{"status": "idle"}})
		return
	}
	session, err := h.session(req.SessionID, userID)
	if err != nil {
		apperr.Fail(c, err)
		return
	}
	run := h.activeRun(session)
	if run == nil {
		c.JSON(http.StatusOK, gin.H{"code": 200, "message": "ok", "data": gin.H{"status": "idle"}})
		return
	}
	if req.RunID != "" && run.ID != req.RunID {
		apperr.Fail(c, apperr.Conflict("当前回复已变化，控制请求已失效"))
		return
	}
	switch req.Action {
	case "pause":
		run.pause()
	case "resume":
		run.resume()
	case "stop":
		run.cancel()
	default:
		apperr.Fail(c, apperr.WithStatus(http.StatusBadRequest, "未知的控制指令"))
		return
	}
	status := "running"
	run.mu.Lock()
	paused := run.paused
	run.mu.Unlock()
	if paused {
		status = "paused"
	}
	c.JSON(http.StatusOK, gin.H{"code": 200, "message": "ok", "data": gin.H{"status": status}})
}

// activeRun 取当前这一轮，没有则 nil。
// 必须走 h.mu：active 在 Run 的 defer 里被清零，toolResult/control 是另外的请求协程。
func (h *SingleAgentHandler) activeRun(s *saSession) *saRun {
	h.mu.Lock()
	defer h.mu.Unlock()
	return s.active
}

// sessionIDOf 仅作可读性包装。
func sessionIDOf(id string) string { return id }

func (h *SingleAgentHandler) close(sessionID, userID string) {
	h.mu.Lock()
	session := h.sessions[sessionID]
	if session == nil || session.closed || session.UserID != userID {
		h.mu.Unlock()
		return
	}
	session.closed = true
	active := session.active
	delete(h.sessions, sessionID)
	h.mu.Unlock()

	// 在锁外取消：cancel 会触发 Run 的 defer 反过来拿 h.mu 清 active 并落历史。
	if active != nil {
		active.cancel()
	}
}

// ---------------------------------------------------------------- 辅助

// decodeArgs 把模型生成的 JSON 字符串还原成对象；解析失败就原样当字符串给节点。
func decodeArgs(raw string) any {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return map[string]any{}
	}
	var value any
	if json.Unmarshal([]byte(raw), &value) == nil {
		return value
	}
	return raw
}

// flattenToolResult 把节点回传的 {content:[{type:"text"|"image"}],details} 摊平：
// 文字拼成 tool 消息的 content，图片单独取出（OpenAI 的 tool 消息不支持图片）。
func flattenToolResult(outcome saToolOutcome) (string, []any) {
	if outcome.Error != "" {
		return "工具执行失败：" + outcome.Error, nil
	}
	var result map[string]any
	if raw, ok := outcome.Result.(json.RawMessage); ok {
		if json.Unmarshal(raw, &result) != nil {
			return string(raw), nil
		}
	} else if err := json.Unmarshal(mustJSON(outcome.Result), &result); err != nil {
		return mustJSONString(outcome.Result), nil
	}

	parts, _ := result["content"].([]any)
	var texts []string
	var images []any
	for _, raw := range parts {
		part, ok := raw.(map[string]any)
		if !ok {
			continue
		}
		switch part["type"] {
		case "text":
			if text, _ := part["text"].(string); text != "" {
				texts = append(texts, text)
			}
		case "image":
			data, _ := part["data"].(string)
			mime, _ := part["mimeType"].(string)
			if data != "" && mime != "" {
				images = append(images, part)
			}
		}
	}
	if len(texts) == 0 {
		// 工具只给了 details：把 details 交给模型，总比空字符串强。
		if details, ok := result["details"]; ok && details != nil {
			return clipForEvent(mustJSONString(details), 24000), images
		}
		return "（工具执行完成，没有文字输出）", images
	}
	return clipForEvent(strings.Join(texts, "\n"), 24000), images
}

func mustJSON(v any) []byte {
	b, _ := json.Marshal(v)
	return b
}

func mustJSONString(v any) string {
	if s, ok := v.(string); ok {
		return s
	}
	b, err := json.Marshal(v)
	if err != nil {
		return ""
	}
	return string(b)
}

// clipForEvent 控制单条事件体积：节点侧单行上限 32MB，但超大工具结果会撑爆上下文。
func clipForEvent(text string, limit int) string {
	if len(text) <= limit {
		return text
	}
	// 按 rune 截断，避免切碎多字节字符
	runes := []rune(text)
	if len(runes) <= limit/4 {
		return text
	}
	half := limit / 8
	head := string(runes[:half])
	tail := string(runes[len(runes)-half:])
	return head + "\n…（中间省略 " + fmt.Sprint(len(runes)-half*2) + " 字）…\n" + tail
}
