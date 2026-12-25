package config

import (
	"bufio"
	"log"
	"os"
	"path/filepath"
	"strings"
)

// LoadDotEnv 从候选路径中找第一个存在的 .env 并注入进程环境。
//
// 对齐原项目 deploy/templates/app.env.example → app.env 的用法：
// 用户只需把配置写进 server/.env，不用改启动脚本或手工 export。
// 已存在的真实环境变量优先，.env 只补空缺（避免覆盖 docker/systemd 注入的值）。
func LoadDotEnv() string {
	candidates := []string{
		os.Getenv("ENV_FILE"),
		".env",
		filepath.Join("server", ".env"),
	}
	// 兼容从仓库根目录启动：可执行文件所在目录向上找两级。
	if exe, err := os.Executable(); err == nil {
		dir := filepath.Dir(exe)
		candidates = append(candidates,
			filepath.Join(dir, ".env"),
			filepath.Join(dir, "..", ".env"),
			filepath.Join(dir, "..", "..", ".env"),
		)
	}
	// 兜底：从当前工作目录逐级向上找。用于 `go run ./xxx/cmd/api` 这类启动方式——
	// 此时可执行文件在 go-build 临时目录里，上面的 exe 路径全部落空；若工作目录又不在
	// server/ 下，就会一个 .env 都找不到，静默退回默认值（GENERATION_MODE 未设置 →
	// demo 演示模式 + 默认 DSN），表现就是「生成出来的全是本地演示数据」。
	if wd, err := os.Getwd(); err == nil {
		dir := wd
		for i := 0; i < 5; i++ {
			candidates = append(candidates, filepath.Join(dir, ".env"))
			parent := filepath.Dir(dir)
			if parent == dir {
				break
			}
			dir = parent
		}
	}

	for _, path := range candidates {
		if path == "" {
			continue
		}
		abs, err := filepath.Abs(path)
		if err != nil {
			continue
		}
		f, err := os.Open(abs)
		if err != nil {
			continue
		}
		loaded := 0
		sc := bufio.NewScanner(f)
		sc.Buffer(make([]byte, 0, 64*1024), 1024*1024)
		for sc.Scan() {
			key, val, ok := parseEnvLine(sc.Text())
			if !ok {
				continue
			}
			if _, exists := os.LookupEnv(key); exists {
				continue // 真实环境变量优先
			}
			if err := os.Setenv(key, val); err == nil {
				loaded++
			}
		}
		_ = f.Close()
		log.Printf("已加载配置文件 %s（%d 项）", abs, loaded)
		return abs
	}
	// 一个都没找到时不要说悄悄话：默认值会让服务进 demo 演示模式，必须让运维一眼看到。
	wd, _ := os.Getwd()
	log.Printf("警告: 未找到 .env 配置文件（工作目录 %s），将使用内置默认值启动；"+
		"此时 GENERATION_MODE 未设置会进入演示模式。请在工作目录放置 .env，"+
		"或用 ENV_FILE=<绝对路径> 指定配置文件。", wd)
	return ""
}

// parseEnvLine 解析一行 KEY=VALUE，支持 # 注释、export 前缀、
// 单双引号包裹、行内 # 注释（仅在无引号时生效）。
func parseEnvLine(line string) (string, string, bool) {
	line = strings.TrimSpace(line)
	if line == "" || strings.HasPrefix(line, "#") {
		return "", "", false
	}
	line = strings.TrimPrefix(line, "export ")
	eq := strings.Index(line, "=")
	if eq <= 0 {
		return "", "", false
	}
	key := strings.TrimSpace(line[:eq])
	if key == "" || strings.ContainsAny(key, " \t") {
		return "", "", false
	}
	val := strings.TrimSpace(line[eq+1:])

	if len(val) >= 2 {
		if q := val[0]; (q == '"' || q == '\'') && val[len(val)-1] == q {
			inner := val[1 : len(val)-1]
			if q == '"' {
				// 双引号内允许 \n \t 转义
				inner = strings.NewReplacer(`\n`, "\n", `\t`, "\t", `\"`, `"`).Replace(inner)
			}
			return key, inner, true
		}
	}
	// 无引号：截断行内注释（# 前须有空格，避免误伤合法值）
	if i := strings.Index(val, " #"); i >= 0 {
		val = strings.TrimSpace(val[:i])
	}
	return key, val, true
}
