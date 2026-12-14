package handler

import (
	"context"
	"net/http"
	"os"
	"os/exec"
	"runtime"
	"strings"
	"time"

	"github.com/gin-gonic/gin"
	"gorm.io/gorm"

	"qianfilm/internal/provider"
)

// DiagnosticsHandler 对齐原 index.mjs 的 /diagnostics 环境检查：
// 返回服务运行环境的逐项健康状态，供设置页/排障展示。
type DiagnosticsHandler struct {
	rt      *provider.Runtime
	db      *gorm.DB
	dataDir string
	ffmpeg  string
	ffprobe string
}

func NewDiagnosticsHandler(rt *provider.Runtime, db *gorm.DB, dataDir, ffmpeg, ffprobe string) *DiagnosticsHandler {
	return &DiagnosticsHandler{rt: rt, db: db, dataDir: dataDir, ffmpeg: ffmpeg, ffprobe: ffprobe}
}

// cfg 取当前配置快照。
func (h *DiagnosticsHandler) cfg() *provider.Config { return h.rt.Get() }

type diagCheck struct {
	Name    string `json:"name"`
	Status  string `json:"status"` // ok | warn | error
	Message string `json:"message"`
}

// Inspect GET /api/diagnostics
func (h *DiagnosticsHandler) Inspect(c *gin.Context) {
	var checks []diagCheck
	add := func(name, status, message string) {
		checks = append(checks, diagCheck{Name: name, Status: status, Message: message})
	}

	// Go 运行时（对应原版 Node 版本检查）。
	add("Go 运行时", "ok", "Go "+runtime.Version()+" · "+runtime.GOOS+"/"+runtime.GOARCH)

	// 数据库（对应原版 SQLite 检查）。
	if h.db != nil {
		sqlDB, err := h.db.DB()
		if err == nil {
			if err := sqlDB.Ping(); err == nil {
				add("数据库", "ok", "MySQL 连接正常")
			} else {
				add("数据库", "error", "MySQL 无法连接："+err.Error())
			}
		} else {
			add("数据库", "error", "数据库未初始化")
		}
	} else {
		add("数据库", "warn", "未配置数据库")
	}

	// 数据目录可写（对应原版数据目录检查）。
	if h.dataDir != "" {
		if info, err := os.Stat(h.dataDir); err == nil && info.IsDir() {
			// 测试可写
			probe := h.dataDir + "/.health-" + time.Now().Format("20060102150405")
			if f, err := os.Create(probe); err == nil {
				f.Close()
				os.Remove(probe)
				add("数据目录", "ok", "数据目录可写")
			} else {
				add("数据目录", "error", "无法写入数据目录："+err.Error())
			}
		} else {
			add("数据目录", "warn", "首次启动时将自动创建数据目录")
		}
	} else {
		add("数据目录", "warn", "未配置数据目录")
	}

	// 文本模型（对应原版 textIssues）。
	if h.cfg().Mode == "demo" {
		add("文本模型", "warn", "当前为演示模式，不会调用真实模型")
	} else if h.cfg().TextReady() {
		add("文本模型", "ok", h.cfg().TextModel+" 已配置，尚未验证连接")
	} else {
		add("文本模型", "error", strings.Join(h.cfg().TextIssues(), "；"))
	}

	// 图片模型。
	if h.cfg().ImageReady() {
		add("图片模型", "ok", "接口已配置，尚未验证生成")
	} else {
		add("图片模型", "warn", "未配置，可先上传图片；不影响文本创作")
	}

	// FFmpeg / FFprobe（对应原版 runProcess -version 检查）。
	for _, tool := range []struct {
		name string
		cmd  string
	}{
		{"FFmpeg", h.ffmpeg}, {"FFprobe", h.ffprobe},
	} {
		command := tool.cmd
		if command == "" {
			command = strings.ToLower(tool.name)
		}
		out, err := runVersion(command)
		if err == nil {
			first := strings.SplitN(out, "\n", 2)[0]
			if len(first) > 140 {
				first = first[:140]
			}
			add(tool.name, "ok", first)
		} else {
			add(tool.name, "warn", "未找到或无法执行；视频合成需要此工具，文本创作不受影响")
		}
	}

	ok := true
	for _, c := range checks {
		if c.Status == "error" {
			ok = false
			break
		}
	}
	c.JSON(http.StatusOK, gin.H{
		"checkedAt": time.Now().Format(time.RFC3339),
		"ok":        ok,
		"checks":    checks,
	})
}

// runVersion 执行 `cmd -version` 并返回 stdout（5 秒超时）。
func runVersion(cmd string) (string, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	out, err := exec.CommandContext(ctx, cmd, "-version").Output()
	if err != nil {
		return "", err
	}
	return string(out), nil
}
