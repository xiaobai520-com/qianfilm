package apperr

import (
	"errors"
	"net/http"

	"github.com/gin-gonic/gin"
)

const ProjectLimitReached = "PROJECT_LIMIT_REACHED"

// AppError 完全对应原项目的 AppError 语义：
// message 是直接展示给用户的中文提示，status 是 HTTP 状态码。
// 原项目 400/401/403/404/409 都有实际使用，必须逐个保留。
//
// Code 是可选的 POSIX 风格错误码（ENOENT / EEXIST / ENOTDIR ...）。参考项目的节点插件
// 用 error.response.data.data.code 区分「文件不存在」和「真的出错了」，
// 例如 trumanMap 读 assets/<id>/agentSessions.json 时靠 ENOENT 判定首次启动。
// 不填 Code 时行为与原来完全一致。
type AppError struct {
	Message string
	Status  int
	Code    string
}

func (e *AppError) Error() string { return e.Message }

func New(message string) *AppError {
	return &AppError{Message: message, Status: http.StatusBadRequest}
}

func WithStatus(status int, message string) *AppError {
	return &AppError{Message: message, Status: status}
}

// WithCode 显式指定 POSIX 错误码，供节点插件按 code 分支。
func WithCode(status int, code, message string) *AppError {
	return &AppError{Message: message, Status: status, Code: code}
}

func NotFound(message string) *AppError {
	return &AppError{Message: message, Status: http.StatusNotFound, Code: "ENOENT"}
}

func Forbidden(message string) *AppError {
	return &AppError{Message: message, Status: http.StatusForbidden}
}

func Unauthorized(message string) *AppError {
	return &AppError{Message: message, Status: http.StatusUnauthorized}
}

// Conflict 对应原项目 409，主要用于乐观锁与幂等冲突。
func Conflict(message string) *AppError {
	return &AppError{Message: message, Status: http.StatusConflict}
}

// 常用校验，签名与原 store.mjs 的 text/integer/choice 保持一致，
// 这样迁移业务代码时可以逐行对照，减少语义偏差。
func Text(value, label string, max int, required bool) (string, error) {
	if len([]rune(value)) > max {
		return "", New(label + "不能超过 " + itoa(max) + " 个字符")
	}
	if required && len(trimSpace(value)) == 0 {
		return "", New(label + "不能为空，且不能超过 " + itoa(max) + " 个字符")
	}
	return trimSpace(value), nil
}

func Integer(value int, label string, min, max int) (int, error) {
	if value < min || value > max {
		return 0, New(label + "必须在 " + itoa(min) + "–" + itoa(max) + " 之间")
	}
	return value, nil
}

func Choice(value string, values []string, label string) (string, error) {
	for _, v := range values {
		if v == value {
			return value, nil
		}
	}
	return "", New(label + "无效")
}

// Fail 在 handler 中直接抛出错误，交给 Recovery 统一处理。
func Fail(c *gin.Context, err error) {
	c.Error(err)
	c.Abort()
}

// Recovery 统一错误出口。
// 同时输出两种结构，兼顾两边：
//   - error：老前端 errorMessage() 依赖这个字段；
//   - code/data：参考项目节点插件（trumanMap 等）按 data.code 判定 ENOENT/EEXIST。
func Recovery() gin.HandlerFunc {
	return func(c *gin.Context) {
		c.Next()

		if len(c.Errors) == 0 {
			return
		}
		err := c.Errors.Last().Err
		var ae *AppError
		if errors.As(err, &ae) {
			body := gin.H{"error": ae.Message, "message": ae.Message}
			body["code"] = ae.Status
			if ae.Code != "" {
				body["data"] = gin.H{"code": ae.Code, "message": ae.Message}
			} else {
				body["data"] = nil
			}
			c.JSON(ae.Status, body)
			return
		}
		c.JSON(http.StatusInternalServerError, gin.H{
			"error":   "服务器内部错误，请稍后重试",
			"message": "服务器内部错误，请稍后重试",
			"code":    http.StatusInternalServerError,
			"data":    nil,
		})
	}
}
