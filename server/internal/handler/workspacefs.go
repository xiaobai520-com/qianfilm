package handler

// 白模预演（TrumanMap）工作区文件系统。
//
// 参考项目 Toonflow 的画布节点插件通过 Vue provide("workspaceFiles") 拿到一套
// WorkspaceFiles（list/read/write/rename/remove/mkdir/readTextSnapshot...），
// 由宿主实现。节点把场景数据写在工作目录下的「白模预演.json」与 assets/<节点ID>/ 里。
//
// 这里给本项目补一套等价的 HTTP 接口：
//
//	GET    /api/workspaces/files/list?directory=&path=
//	GET    /api/workspaces/files/read?directory=&path=          （二进制/文本二合一）
//	GET    /api/workspaces/files/read?snapshot=1                （带 revision 的文本快照）
//	PUT    /api/workspaces/files/write?directory=&path=&exclusive=
//	POST   /api/workspaces/files/rename   { directory, path, target }
//	DELETE /api/workspaces/files/remove   { directory, path, recursive }
//	POST   /api/workspaces/files/mkdir    { directory, path }
//	GET    /api/workspaces/directories                          （可用的工作目录）
//	POST   /api/workspaces/directories    { name }               （新建工作目录）
//
// 所有路径都被限制在 data/workspaces/<userID>/ 之内，禁止 .. 穿越。

import (
	"crypto/sha1"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"os"
	"path"
	"path/filepath"
	"runtime"
	"sort"
	"strings"

	"github.com/gin-gonic/gin"

	"qianfilm/internal/apperr"
	"qianfilm/internal/middleware"
)

const (
	// 单文件写入上限，白模预演的场景 JSON 与贴图都在这个量级内。
	workspaceMaxFileBytes = 256 << 20
	workspaceMaxReadBytes = 512 << 20
	// 文本快照会同时变成 string、JSON 响应和客户端字符串，必须单独设一个
	// 小得多的上限；二进制文件走流式下载，不受这个限制。
	workspaceMaxSnapshotBytes = 8 << 20
)

// WorkspaceFS 负责把「工作目录 + 相对路径」映射到真实文件系统，并做越界校验。
type WorkspaceFS struct {
	Root string
}

func NewWorkspaceFS(dataDir string) *WorkspaceFS {
	return &WorkspaceFS{Root: filepath.Join(dataDir, "workspaces")}
}

// userRoot 返回该用户的工作区根目录（不存在则创建）。
func (w *WorkspaceFS) userRoot(userID string) (string, error) {
	if userID == "" {
		return "", apperr.Unauthorized("请先登录")
	}
	safe := sanitizeSegment(userID)
	if safe == "" {
		return "", apperr.Unauthorized("账号信息异常")
	}
	root := filepath.Join(w.Root, safe)
	if err := os.MkdirAll(root, 0o755); err != nil {
		return "", apperr.New("工作区目录创建失败")
	}
	return root, nil
}

// sanitizeSegment 只保留安全字符，避免用账号名做目录名时被穿越。
func sanitizeSegment(value string) string {
	var b strings.Builder
	for _, r := range value {
		switch {
		case r >= 'a' && r <= 'z', r >= 'A' && r <= 'Z', r >= '0' && r <= '9', r == '-', r == '_':
			b.WriteRune(r)
		default:
			b.WriteByte('_')
		}
	}
	out := b.String()
	if out == "" || out == "." || out == ".." {
		return ""
	}
	return out
}

// resolve 把目录内的相对路径解析成绝对路径，并保证不逃出 base。
func resolve(base, rel string) (string, error) {
	rel = strings.ReplaceAll(rel, "\\", "/")
	clean := path.Clean("/" + rel)
	clean = strings.TrimPrefix(clean, "/")
	if clean == "" || clean == "." {
		return base, nil
	}
	full := filepath.Join(base, filepath.FromSlash(clean))
	absBase, err := filepath.Abs(base)
	if err != nil {
		return "", apperr.New("路径解析失败")
	}
	absFull, err := filepath.Abs(full)
	if err != nil {
		return "", apperr.New("路径解析失败")
	}
	if absFull != absBase && !strings.HasPrefix(absFull, absBase+string(os.PathSeparator)) {
		return "", apperr.Forbidden("路径越界")
	}
	return absFull, nil
}

type workspaceEntry struct {
	Name string `json:"name"`
	Path string `json:"path"`
	Type string `json:"type"` // file | directory
}

// List 列出目录内容。
func (w *WorkspaceFS) List(userID, directory, rel string) (gin.H, error) {
	base, err := w.resolveDirectory(userID, directory)
	if err != nil {
		return nil, err
	}
	target, err := resolve(base, rel)
	if err != nil {
		return nil, err
	}
	items, err := os.ReadDir(target)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return gin.H{"directory": directory, "empty": true, "entries": []workspaceEntry{}}, nil
		}
		return nil, apperr.New("目录读取失败")
	}
	cleanRel := strings.TrimPrefix(path.Clean("/"+strings.ReplaceAll(rel, "\\", "/")), "/")
	entries := make([]workspaceEntry, 0, len(items))
	for _, item := range items {
		kind := "file"
		if item.IsDir() {
			kind = "directory"
		}
		name := item.Name()
		entryPath := name
		if cleanRel != "" && cleanRel != "." {
			entryPath = cleanRel + "/" + name
		}
		entries = append(entries, workspaceEntry{Name: name, Path: entryPath, Type: kind})
	}
	sort.Slice(entries, func(i, j int) bool {
		if entries[i].Type != entries[j].Type {
			return entries[i].Type == "directory"
		}
		return entries[i].Name < entries[j].Name
	})
	return gin.H{"directory": directory, "empty": len(entries) == 0, "entries": entries}, nil
}

// resolveDirectory 校验并返回工作目录的绝对路径；directory 为空时用用户根目录。
func (w *WorkspaceFS) resolveDirectory(userID, directory string) (string, error) {
	root, err := w.userRoot(userID)
	if err != nil {
		return "", err
	}
	if directory == "" {
		return root, nil
	}
	full, err := resolve(root, directory)
	if err != nil {
		return "", err
	}
	info, err := os.Stat(full)
	if err != nil || !info.IsDir() {
		return "", apperr.NotFound("工作目录不存在")
	}
	return full, nil
}

// FilePath 解析出某个文件的绝对路径（供 read/write 使用）。
func (w *WorkspaceFS) FilePath(userID, directory, rel string) (string, error) {
	if strings.TrimSpace(rel) == "" {
		return "", apperr.New("缺少文件路径")
	}
	base, err := w.resolveDirectory(userID, directory)
	if err != nil {
		return "", err
	}
	return resolve(base, rel)
}

// DirectoryPath 解析出目录的绝对路径。
func (w *WorkspaceFS) DirectoryPath(userID, directory string) (string, error) {
	return w.resolveDirectory(userID, directory)
}

// Revision 用内容摘要当乐观锁版本号，与节点的 readTextSnapshot 对应。
func Revision(content []byte) string {
	sum := sha1.Sum(content)
	return hex.EncodeToString(sum[:])
}

// ---------------------------------------------------------------------------
// HTTP 层
// ---------------------------------------------------------------------------

// WorkspaceFSHandler 暴露上面这套文件接口。
type WorkspaceFSHandler struct {
	fs *WorkspaceFS
}

func NewWorkspaceFSHandler(dataDir string) *WorkspaceFSHandler {
	return &WorkspaceFSHandler{fs: NewWorkspaceFS(dataDir)}
}

func (h *WorkspaceFSHandler) user(c *gin.Context) string { return middleware.UserID(c) }

// List GET /workspaces/files/list
func (h *WorkspaceFSHandler) List(c *gin.Context) {
	data, err := h.fs.List(h.user(c), c.Query("directory"), c.Query("path"))
	if err != nil {
		apperr.Fail(c, err)
		return
	}
	c.JSON(http.StatusOK, gin.H{"code": 200, "message": "ok", "data": data})
}

// Read GET /workspaces/files/read
// snapshot=1 时返回 { text, revision, encoding }；否则按原始字节返回（文本与二进制同一接口）。
func (h *WorkspaceFSHandler) Read(c *gin.Context) {
	full, err := h.fs.FilePath(h.user(c), c.Query("directory"), c.Query("path"))
	if err != nil {
		apperr.Fail(c, err)
		return
	}
	info, err := os.Stat(full)
	if err != nil || info.IsDir() {
		apperr.Fail(c, apperr.NotFound("文件不存在"))
		return
	}
	if info.Size() > workspaceMaxReadBytes {
		apperr.Fail(c, apperr.New("文件过大，无法读取"))
		return
	}

	if c.Query("snapshot") == "1" || c.Query("snapshot") == "true" {
		if info.Size() > workspaceMaxSnapshotBytes {
			apperr.Fail(c, apperr.New("文本快照超过 8MB，请改用二进制下载"))
			return
		}
		content, err := os.ReadFile(full)
		if err != nil {
			apperr.Fail(c, apperr.New("文件读取失败"))
			return
		}
		c.JSON(http.StatusOK, gin.H{"code": 200, "message": "ok", "data": gin.H{
			"text":     string(content),
			"revision": Revision(content),
			"encoding": "utf-8",
		}})
		return
	}

	c.Header("Content-Type", "application/octet-stream")
	c.Header("Content-Length", itoa64(info.Size()))
	c.Header("Content-Disposition", "attachment; filename=\""+safeFileName(info.Name())+"\"")
	c.Status(http.StatusOK)
	file, err := os.Open(full)
	if err != nil {
		return
	}
	defer file.Close()
	_, _ = io.Copy(c.Writer, file)
}

// Write PUT /workspaces/files/write
//
// 请求体直接流式落盘，不再先读进 []byte：单文件上限是 256MB，多个用户
// 同时上传时把整份内容留在 Go 堆里足以把 API 进程打爆。摘要用 MultiWriter
// 边写边算，所以返回值仍是内容哈希，不需要为了算 revision 再读一遍。
func (h *WorkspaceFSHandler) Write(c *gin.Context) {
	full, err := h.fs.FilePath(h.user(c), c.Query("directory"), c.Query("path"))
	if err != nil {
		apperr.Fail(c, err)
		return
	}
	if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
		apperr.Fail(c, apperr.New("目录创建失败"))
		return
	}
	exclusive := c.Query("exclusive") == "1" || c.Query("exclusive") == "true"
	body := io.LimitReader(c.Request.Body, workspaceMaxFileBytes+1)
	digest := sha1.New()

	if exclusive {
		dst, openErr := os.OpenFile(full, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o644)
		if openErr != nil {
			if errors.Is(openErr, os.ErrExist) {
				apperr.Fail(c, apperr.WithCode(http.StatusConflict, "EEXIST", "文件已存在"))
			} else {
				apperr.Fail(c, apperr.New("文件写入失败"))
			}
			return
		}
		written, copyErr := io.Copy(io.MultiWriter(dst, digest), body)
		closeErr := dst.Close()
		if copyErr != nil || closeErr != nil {
			_ = os.Remove(full)
			apperr.Fail(c, apperr.New("文件写入失败"))
			return
		}
		if written > workspaceMaxFileBytes {
			_ = os.Remove(full)
			apperr.Fail(c, apperr.New("文件超过 256MB 上限"))
			return
		}
		c.JSON(http.StatusOK, gin.H{"code": 200, "message": "ok", "data": gin.H{
			"revision": hex.EncodeToString(digest.Sum(nil)),
		}})
		return
	}

	tmp, err := os.CreateTemp(filepath.Dir(full), ".workspace-*")
	if err != nil {
		apperr.Fail(c, apperr.New("文件写入失败"))
		return
	}
	tmpName := tmp.Name()
	defer os.Remove(tmpName)
	written, copyErr := io.Copy(io.MultiWriter(tmp, digest), body)
	closeErr := tmp.Close()
	if copyErr != nil || closeErr != nil {
		apperr.Fail(c, apperr.New("文件写入失败"))
		return
	}
	if written > workspaceMaxFileBytes {
		apperr.Fail(c, apperr.New("文件超过 256MB 上限"))
		return
	}
	if err := replaceWorkspaceFile(tmpName, full); err != nil {
		apperr.Fail(c, apperr.New("文件写入失败"))
		return
	}
	c.JSON(http.StatusOK, gin.H{"code": 200, "message": "ok", "data": gin.H{
		"revision": hex.EncodeToString(digest.Sum(nil)),
	}})
}

// replaceWorkspaceFile 用临时文件替换目标文件。Windows 的 os.Rename 不能
// 覆盖已存在的文件，需要先删目标；其它平台直接 rename 即可（原子替换）。
func replaceWorkspaceFile(tmp, full string) error {
	firstErr := os.Rename(tmp, full)
	if firstErr == nil {
		return nil
	}
	if runtime.GOOS != "windows" {
		return firstErr
	}
	if err := os.Remove(full); err != nil && !errors.Is(err, os.ErrNotExist) {
		return firstErr
	}
	return os.Rename(tmp, full)
}

type renameReq struct {
	Directory string `json:"directory"`
	Path      string `json:"path"`
	Target    string `json:"target"`
}

// Rename POST /workspaces/files/rename
func (h *WorkspaceFSHandler) Rename(c *gin.Context) {
	var body renameReq
	if err := c.ShouldBindJSON(&body); err != nil {
		apperr.Fail(c, apperr.New("请求格式不正确"))
		return
	}
	user := h.user(c)
	from, err := h.fs.FilePath(user, body.Directory, body.Path)
	if err != nil {
		apperr.Fail(c, err)
		return
	}
	to, err := h.fs.FilePath(user, body.Directory, body.Target)
	if err != nil {
		apperr.Fail(c, err)
		return
	}
	if _, statErr := os.Stat(from); statErr != nil {
		apperr.Fail(c, apperr.NotFound("源文件不存在"))
		return
	}
	if err := os.MkdirAll(filepath.Dir(to), 0o755); err != nil {
		apperr.Fail(c, apperr.New("目录创建失败"))
		return
	}
	if err := os.Rename(from, to); err != nil {
		apperr.Fail(c, apperr.New("重命名失败"))
		return
	}
	c.JSON(http.StatusOK, gin.H{"code": 200, "message": "ok"})
}

type removeReq struct {
	Directory string `json:"directory"`
	Path      string `json:"path"`
	Recursive bool   `json:"recursive"`
}

// Remove DELETE /workspaces/files/remove
func (h *WorkspaceFSHandler) Remove(c *gin.Context) {
	var body removeReq
	if err := c.ShouldBindJSON(&body); err != nil {
		apperr.Fail(c, apperr.New("请求格式不正确"))
		return
	}
	if strings.TrimSpace(body.Path) == "" {
		apperr.Fail(c, apperr.New("缺少文件路径"))
		return
	}
	full, err := h.fs.FilePath(h.user(c), body.Directory, body.Path)
	if err != nil {
		apperr.Fail(c, err)
		return
	}
	info, err := os.Stat(full)
	if err != nil {
		apperr.Fail(c, apperr.NotFound("文件不存在"))
		return
	}
	if info.IsDir() {
		if !body.Recursive {
			apperr.Fail(c, apperr.WithCode(http.StatusConflict, "ENOTEMPTY", "目录删除需要 recursive=true"))
			return
		}
		if err := os.RemoveAll(full); err != nil {
			apperr.Fail(c, apperr.New("目录删除失败"))
			return
		}
	} else if err := os.Remove(full); err != nil {
		apperr.Fail(c, apperr.New("文件删除失败"))
		return
	}
	c.JSON(http.StatusOK, gin.H{"code": 200, "message": "ok"})
}

type mkdirReq struct {
	Directory string `json:"directory"`
	Path      string `json:"path"`
}

// Mkdir POST /workspaces/files/mkdir
func (h *WorkspaceFSHandler) Mkdir(c *gin.Context) {
	var body mkdirReq
	if err := c.ShouldBindJSON(&body); err != nil {
		apperr.Fail(c, apperr.New("请求格式不正确"))
		return
	}
	full, err := h.fs.FilePath(h.user(c), body.Directory, body.Path)
	if err != nil {
		apperr.Fail(c, err)
		return
	}
	// 参考项目节点按 data.code 区分「已存在」和真错误，mkdir 幂等但必须回 EEXIST。
	if info, statErr := os.Stat(full); statErr == nil && info.IsDir() {
		apperr.Fail(c, apperr.WithCode(http.StatusConflict, "EEXIST", "目录已存在"))
		return
	}
	if err := os.MkdirAll(full, 0o755); err != nil {
		apperr.Fail(c, apperr.New("目录创建失败"))
		return
	}
	c.JSON(http.StatusOK, gin.H{"code": 200, "message": "ok"})
}

// Directories GET /workspaces/directories —— 用户根目录下的一级目录。
func (h *WorkspaceFSHandler) Directories(c *gin.Context) {
	root, err := h.fs.userRoot(h.user(c))
	if err != nil {
		apperr.Fail(c, err)
		return
	}
	items, err := os.ReadDir(root)
	if err != nil {
		apperr.Fail(c, apperr.New("目录读取失败"))
		return
	}
	out := make([]gin.H, 0, len(items))
	for _, item := range items {
		if !item.IsDir() {
			continue
		}
		out = append(out, gin.H{"name": item.Name(), "path": item.Name()})
	}
	c.JSON(http.StatusOK, gin.H{"code": 200, "message": "ok", "data": out})
}

type newDirReq struct {
	Name string `json:"name"`
}

// CreateDirectory POST /workspaces/directories
func (h *WorkspaceFSHandler) CreateDirectory(c *gin.Context) {
	var body newDirReq
	if err := c.ShouldBindJSON(&body); err != nil {
		apperr.Fail(c, apperr.New("请求格式不正确"))
		return
	}
	name := strings.TrimSpace(strings.ReplaceAll(body.Name, "\\", "/"))
	name = strings.Trim(name, "/")
	if name == "" || strings.Contains(name, "..") {
		apperr.Fail(c, apperr.New("目录名不合法"))
		return
	}
	root, err := h.fs.userRoot(h.user(c))
	if err != nil {
		apperr.Fail(c, err)
		return
	}
	full, err := resolve(root, name)
	if err != nil {
		apperr.Fail(c, err)
		return
	}
	if err := os.MkdirAll(full, 0o755); err != nil {
		apperr.Fail(c, apperr.New("目录创建失败"))
		return
	}
	c.JSON(http.StatusOK, gin.H{"code": 200, "message": "ok", "data": gin.H{"name": name, "path": name}})
}

// safeFileName 去掉会破坏 Content-Disposition 的字符。
func safeFileName(name string) string {
	return strings.Map(func(r rune) rune {
		switch r {
		case '"', '\\', '\r', '\n':
			return -1
		}
		return r
	}, name)
}

func itoa64(n int64) string {
	if n == 0 {
		return "0"
	}
	var buf [20]byte
	pos := len(buf)
	neg := n < 0
	if neg {
		n = -n
	}
	for n > 0 {
		pos--
		buf[pos] = byte('0' + n%10)
		n /= 10
	}
	if neg {
		pos--
		buf[pos] = '-'
	}
	return string(buf[pos:])
}

// 保证 encoding/json 被用到（Read 里通过 gin.H 序列化已隐含，但保留显式引用便于后续扩展）。
var _ = json.Marshal
