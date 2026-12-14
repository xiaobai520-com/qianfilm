package provider

import (
	"bufio"
	"bytes"
	"context"

	"os/exec"
	"strconv"
	"strings"
	"time"

	"qianfilm/internal/apperr"
)

// RunProcess 对应 worker.mjs 的 runProcess()：带超时/取消地跑外部命令，
// 退出码非 0 时报统一中文错误。
func RunProcess(ctx context.Context, command string, args []string) (string, error) {
	return runProcessTimeout(ctx, command, args, 0)
}

// RunProcessTimeout 显式超时版本（render 阶段用 RENDER_TIMEOUT_SECONDS）。
func RunProcessTimeout(ctx context.Context, command string, args []string, timeout time.Duration) (string, error) {
	if timeout > 0 {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, timeout)
		defer cancel()
	}
	return runProcessTimeout(ctx, command, args, 0)
}

func runProcessTimeout(ctx context.Context, command string, args []string, _ time.Duration) (string, error) {
	cmd := exec.CommandContext(ctx, command, args...)
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	if err := cmd.Start(); err != nil {
		return "", apperr.WithStatus(503, "无法运行媒体工具，请安装 FFmpeg 并配置路径，或检查任务是否已取消。")
	}
	done := make(chan error, 1)
	go func() { done <- cmd.Wait() }()
	select {
	case <-ctx.Done():
		_ = cmd.Process.Kill()
		return "", apperr.New("任务已取消")
	case err := <-done:
		if err != nil {
			return "", apperr.WithStatus(422, "媒体处理失败（退出码 1），请检查视频文件和 FFmpeg 安装。")
		}
		return stdout.String(), nil
	}
}

// RunProcessDetail 与 RunProcess 相同，但把 stderr 一并返回（不包装成统一文案）。
//
// 媒体类命令（ffmpeg / ffprobe）失败时，stderr 才是唯一有用的信息：
// 「ffmpeg: not found」「Permission denied」「moov atom not found」原因完全不同，
// 一律翻译成「媒体处理失败」只会把排查方向全堵死。
func RunProcessDetail(ctx context.Context, command string, args []string) (stdout, stderr string, err error) {
	cmd := exec.CommandContext(ctx, command, args...)
	var out, errBuf bytes.Buffer
	cmd.Stdout = &out
	cmd.Stderr = &errBuf
	if serr := cmd.Start(); serr != nil {
		return "", "", apperr.WithStatus(503, "无法运行媒体工具，请安装 FFmpeg 并配置路径，或检查任务是否已取消。")
	}
	done := make(chan error, 1)
	go func() { done <- cmd.Wait() }()
	select {
	case <-ctx.Done():
		_ = cmd.Process.Kill()
		return out.String(), errBuf.String(), apperr.New("任务已取消")
	case werr := <-done:
		return out.String(), errBuf.String(), werr
	}
}

// ProbeDuration 用 ffprobe 读取媒体时长（秒）；失败返回 -1。
func ProbeDuration(ctx context.Context, ffprobePath, file string) float64 {
	out, err := RunProcess(ctx, ffprobePath, []string{
		"-v", "error", "-show_entries", "format=duration",
		"-of", "default=noprint_wrappers=1:nokey=1", file,
	})
	if err != nil {
		return -1
	}
	n, err := strconv.ParseFloat(strings.TrimSpace(out), 64)
	if err != nil {
		return -1
	}
	return n
}

// ScanLines 逐行读取进程输出（保留给 ffmpeg 进度解析使用）。
var _ = bufio.ScanLines
