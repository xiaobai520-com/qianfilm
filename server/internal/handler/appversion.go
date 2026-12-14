package handler

import (
	"errors"
	"fmt"
	"io"
	"mime/multipart"
	"net/http"
	"os"
	"path/filepath"
	"strings"

	"github.com/gin-gonic/gin"
	"gorm.io/gorm"

	"qianfilm/internal/apipath"
	"qianfilm/internal/apperr"
	"qianfilm/internal/model"
)

// 客户端版本管理：后台发布安装包，前台 #/download 匿名可下。
//
// 设计取舍：
//   - 安装包不走 /media/*（那里要登录、还会被本地缓存清理扫掉），
//     统一放在 DATA_DIR/apps/，由 /qianapi/app/download/:id 匿名流出；
//   - 下载链接固定指向「版本 id」而不是磁盘文件名，换包重发不会让已发出的
//     链接失效，下载次数也能落在同一条版本记录上；
//   - 外部直链（已经传到对象存储/应用市场）与本地安装包二选一，
//     前端只认 DownloadURL 一个字段，不用关心包在哪。

// appPlatforms 支持的平台。写死枚举而不是自由文本：
// 客户端按 platform 取「我的最新版」，拼错就等于永远收不到更新。
var appPlatforms = []string{"android", "ios", "windows", "macos", "harmony"}

// appPackageExt 允许上传的安装包后缀 → Content-Type。
// 只放安装包/压缩包，避免这套接口被当成任意文件网盘。
var appPackageExt = map[string]string{
	".apk": "application/vnd.android.package-archive",
	".aab": "application/octet-stream",
	".ipa": "application/octet-stream",
	".exe": "application/x-msdownload",
	".msi": "application/x-msdownload",
	".dmg": "application/x-apple-diskimage",
	".pkg": "application/octet-stream",
	".zip": "application/zip",
}

// appUploadLimit 单个安装包上限 512 MB。
// 安卓正式包 30-80 MB 居多，留足余量又不会让人把整台服务器写满。
const appUploadLimit = 512 << 20

// appDownloadPrefix 匿名下载前缀（与 apipath.Prefix 拼成完整路径）。
const appDownloadPrefix = "/app/download/"

// appVersionView 把数据库行转成前端/客户端直接能用的结构。
//
// base 是当前请求的站点根（https://qianfilm.example.com），用来拼绝对下载地址：
// 后台要能「复制下载链接」发给别人，页面上又只需要相对路径。
func appVersionView(v model.AppVersion, base string) map[string]any {
	path := ""
	if strings.TrimSpace(v.Stored) != "" {
		path = appDownloadPrefix + v.ID
	} else if u := strings.TrimSpace(v.DownloadURL); u != "" {
		// 外部直链原样透出，不套前缀
		path = u
	}
	abs := path
	if path != "" && !strings.HasPrefix(path, "http://") && !strings.HasPrefix(path, "https://") {
		abs = base + apipath.Prefix + path
	}
	return map[string]any{
		"id":           v.ID,
		"platform":     v.Platform,
		"version":      v.Version,
		"buildNo":      v.BuildNo,
		"channel":      v.Channel,
		"fileName":     v.FileName,
		"fileBytes":    v.FileBytes,
		"changelog":    v.Changelog,
		"forceUpdate":  v.ForceUpdate,
		"published":    v.Published,
		"downloads":    v.Downloads,
		"hasFile":      strings.TrimSpace(v.Stored) != "",
		"downloadPath": path,
		"downloadUrl":  abs,
		"createdAt":    v.CreatedAt.Format("2006-01-02 15:04"),
		"updatedAt":    v.UpdatedAt.Format("2006-01-02 15:04"),
	}
}

// siteBase 取请求的站点根，兼容反向代理（Caddy/nginx）终止 TLS 的情况。
func siteBase(c *gin.Context) string {
	scheme := "http"
	if c.Request.TLS != nil {
		scheme = "https"
	}
	if p := c.GetHeader("X-Forwarded-Proto"); p != "" {
		if i := strings.Index(p, ","); i > 0 {
			p = p[:i]
		}
		scheme = strings.TrimSpace(p)
	}
	host := c.GetHeader("X-Forwarded-Host")
	if host == "" {
		host = c.Request.Host
	}
	if i := strings.Index(host, ","); i > 0 {
		host = strings.TrimSpace(host[:i])
	}
	return scheme + "://" + host
}

// appVersionList 按 created_at 倒序取全部版本（后台要看到未发布的）。
func (h *AdminHandler) appVersionList() ([]model.AppVersion, error) {
	rows := []model.AppVersion{}
	err := h.db.Order("created_at DESC").Find(&rows).Error
	return rows, err
}

// AppVersions GET /qianapi/admin/app-versions
func (h *AdminHandler) AppVersions(c *gin.Context) {
	if h.requireAdmin(c) == nil {
		return
	}
	rows, err := h.appVersionList()
	if err != nil {
		apperr.Fail(c, err)
		return
	}
	base := siteBase(c)
	out := make([]map[string]any, 0, len(rows))
	for _, v := range rows {
		out = append(out, appVersionView(v, base))
	}
	c.JSON(http.StatusOK, map[string]any{
		"versions":  out,
		"platforms": appPlatforms,
	})
}

// appVersionInput POST /admin/app-versions 的请求体。
type appVersionInput struct {
	ID          string `json:"id"`
	Platform    string `json:"platform"`
	Version     string `json:"version"`
	BuildNo     int    `json:"buildNo"`
	Channel     string `json:"channel"`
	Changelog   string `json:"changelog"`
	ForceUpdate bool   `json:"forceUpdate"`
	DownloadURL string `json:"downloadURL"`
	Published   *bool  `json:"published"`
	// 上传接口返回的两个字段，原样回传即可挂到这条版本上
	Stored    string `json:"stored"`
	FileName  string `json:"fileName"`
	FileBytes int64  `json:"fileBytes"`
}

// AppVersionSave POST /qianapi/admin/app-versions
//
// 有 id 就改、没有就建。改的时候只覆盖请求里给了的字段（其它保持原值），
// 因为后台「下线一个版本」只发 published，不该顺手把更新说明清空。
func (h *AdminHandler) AppVersionSave(c *gin.Context) {
	actor := h.requireAdmin(c)
	if actor == nil {
		return
	}
	var in appVersionInput
	if err := c.ShouldBindJSON(&in); err != nil {
		apperr.Fail(c, apperr.New("请求格式不正确"))
		return
	}
	saved, created, err := h.saveAppVersion(in)
	if err != nil {
		apperr.Fail(c, err)
		return
	}
	action := "update-app-version"
	if created {
		action = "create-app-version"
	}
	h.auth.AdminAudit(actor.ID, action, saved.ID)
	c.JSON(http.StatusOK, appVersionView(saved, siteBase(c)))
}

// saveAppVersion 校验 + 落库（不含鉴权与审计），单独抽出来方便直接对着库做测试。
// created 表示这次是新建。
func (h *AdminHandler) saveAppVersion(in appVersionInput) (model.AppVersion, bool, error) {
	var saved model.AppVersion
	platform, err := apperr.Choice(strings.TrimSpace(in.Platform), appPlatforms, "平台")
	if err != nil {
		return saved, false, err
	}
	version, err := apperr.Text(in.Version, "版本号", 32, true)
	if err != nil {
		return saved, false, err
	}
	channel := strings.TrimSpace(in.Channel)
	if channel == "" {
		channel = "stable"
	}
	if channel != "stable" && channel != "beta" {
		return saved, false, apperr.New("发布渠道只能是 stable 或 beta")
	}
	changelog, err := apperr.Text(in.Changelog, "更新说明", 5000, false)
	if err != nil {
		return saved, false, err
	}
	buildNo, err := apperr.Integer(in.BuildNo, "构建号", 0, 100000000)
	if err != nil {
		return saved, false, err
	}
	dl := strings.TrimSpace(in.DownloadURL)
	if dl != "" && !strings.HasPrefix(dl, "http://") && !strings.HasPrefix(dl, "https://") {
		return saved, false, apperr.New("下载地址必须以 http:// 或 https:// 开头")
	}

	create := strings.TrimSpace(in.ID) == ""
	err = h.db.Transaction(func(tx *gorm.DB) error {
		if create {
			saved = model.AppVersion{ID: newID()}
		} else {
			if e := tx.Where("id = ?", in.ID).First(&saved).Error; e != nil {
				return apperr.WithStatus(404, "版本不存在")
			}
		}
		saved.Platform = platform
		saved.Version = version
		saved.BuildNo = buildNo
		saved.Channel = channel
		saved.Changelog = changelog
		saved.ForceUpdate = in.ForceUpdate
		saved.DownloadURL = dl
		switch {
		case in.Published != nil:
			saved.Published = *in.Published
		case create:
			// 新建默认不发布：先传包、核对无误再点发布更符合直觉
			saved.Published = false
		}
		// 上传过的包：把磁盘文件名/展示名/大小一起挂上
		if s := strings.TrimSpace(in.Stored); s != "" {
			if !h.validStoredName(s) {
				return apperr.New("安装包文件名无效")
			}
			saved.Stored = s
			saved.FileName = sanitizeAppFileName(in.FileName)
			saved.FileBytes = in.FileBytes
			// 有本地包时清掉外部直链，避免两个来源打架
			saved.DownloadURL = ""
		}
		if saved.Stored == "" && saved.DownloadURL == "" {
			return apperr.New("请上传安装包或填写下载地址")
		}
		if e := tx.Save(&saved).Error; e != nil {
			return e
		}
		return nil
	})
	if err != nil {
		return saved, create, err
	}
	return saved, create, nil
}

// validStoredName 校验落盘文件名：只允许本函数自己生成的「随机名.后缀」，
// 防止通过 stored 字段把下载接口变成任意文件读取。
func (h *AdminHandler) validStoredName(name string) bool {
	if name == "" || name != filepath.Base(name) {
		return false
	}
	if strings.Contains(name, "..") || strings.ContainsAny(name, `/\`) {
		return false
	}
	ext := strings.ToLower(filepath.Ext(name))
	_, ok := appPackageExt[ext]
	return ok
}

// sanitizeAppFileName 清洗展示用文件名：去掉路径分隔符与控制字符，长度截断。
func sanitizeAppFileName(name string) string {
	name = strings.TrimSpace(name)
	name = strings.NewReplacer("/", "_", `\`, "_", "\r", "", "\n", "", "\t", " ").Replace(name)
	name = strings.Map(func(r rune) rune {
		if r < 0x20 || r == 0x7f {
			return -1
		}
		return r
	}, name)
	if name == "" {
		return "app-package"
	}
	if r := []rune(name); len(r) > 120 {
		name = string(r[len(r)-120:])
	}
	return name
}

// AppVersionUpload POST /qianapi/admin/app-versions/upload（multipart，字段名 file）
//
// 走 multipart 而不是全局的 base64 JSON 上传接口：那个接口限 16 MB、只收
// image/video/audio，安装包必然超限。
func (h *AdminHandler) AppVersionUpload(c *gin.Context) {
	if h.requireAdmin(c) == nil {
		return
	}
	if h.dataDir == "" {
		apperr.Fail(c, apperr.WithStatus(500, "服务端未配置数据目录，无法保存安装包"))
		return
	}
	c.Request.Body = http.MaxBytesReader(c.Writer, c.Request.Body, appUploadLimit)
	file, err := c.FormFile("file")
	if err != nil {
		apperr.Fail(c, apperr.New("没有收到安装包文件（表单字段名应为 file）"))
		return
	}
	if file.Size <= 0 {
		apperr.Fail(c, apperr.New("安装包是空文件"))
		return
	}
	if file.Size > appUploadLimit {
		apperr.Fail(c, apperr.WithStatus(413, fmt.Sprintf("安装包不能超过 %d MB", appUploadLimit>>20)))
		return
	}
	ext := strings.ToLower(filepath.Ext(file.Filename))
	if _, ok := appPackageExt[ext]; !ok {
		apperr.Fail(c, apperr.New("只支持 apk/aab/ipa/exe/msi/dmg/pkg/zip 格式的安装包"))
		return
	}
	dir := filepath.Join(h.dataDir, "apps")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		apperr.Fail(c, err)
		return
	}
	stored := mediaUID() + ext
	dst := filepath.Join(dir, stored)
	if err := saveMultipart(file, dst); err != nil {
		apperr.Fail(c, err)
		return
	}
	c.JSON(http.StatusOK, map[string]any{
		"stored":    stored,
		"fileName":  sanitizeAppFileName(file.Filename),
		"fileBytes": file.Size,
	})
}

// saveMultipart 把上传的文件写到 dst（先落到 .part 再改名，避免半截文件被下载）。
func saveMultipart(file *multipart.FileHeader, dst string) error {
	src, err := file.Open()
	if err != nil {
		return err
	}
	defer src.Close()
	tmp := dst + ".part"
	out, err := os.Create(tmp)
	if err != nil {
		return err
	}
	if _, err := io.Copy(out, src); err != nil {
		out.Close()
		_ = os.Remove(tmp)
		return err
	}
	if err := out.Close(); err != nil {
		_ = os.Remove(tmp)
		return err
	}
	if err := os.Rename(tmp, dst); err != nil {
		_ = os.Remove(tmp)
		return err
	}
	return nil
}

// AppVersionAction POST /qianapi/admin/app-versions/action  {id, action}
//
// action：publish | unpublish | remove
func (h *AdminHandler) AppVersionAction(c *gin.Context) {
	actor := h.requireAdmin(c)
	if actor == nil {
		return
	}
	var in struct {
		ID     string `json:"id"`
		Action string `json:"action"`
	}
	if err := c.ShouldBindJSON(&in); err != nil {
		apperr.Fail(c, apperr.New("请求格式不正确"))
		return
	}
	action, err := apperr.Choice(in.Action, []string{"publish", "unpublish", "remove"}, "操作")
	if err != nil {
		apperr.Fail(c, err)
		return
	}
	var v model.AppVersion
	if err := h.db.Where("id = ?", in.ID).First(&v).Error; err != nil {
		apperr.Fail(c, apperr.WithStatus(404, "版本不存在"))
		return
	}
	switch action {
	case "publish", "unpublish":
		published := action == "publish"
		if err := h.db.Model(&model.AppVersion{}).Where("id = ?", v.ID).
			Update("published", published).Error; err != nil {
			apperr.Fail(c, err)
			return
		}
		h.auth.AdminAudit(actor.ID, map[bool]string{true: "publish-app-version", false: "unpublish-app-version"}[published], v.ID)
		c.JSON(http.StatusOK, map[string]any{"ok": true, "published": published})
	case "remove":
		if err := h.db.Where("id = ?", v.ID).Delete(&model.AppVersion{}).Error; err != nil {
			apperr.Fail(c, err)
			return
		}
		h.removeAppPackage(v.Stored)
		h.auth.AdminAudit(actor.ID, "remove-app-version", v.ID)
		c.JSON(http.StatusOK, map[string]any{"ok": true})
	}
}

// removeAppPackage 删掉这条版本对应的安装包文件。
// 只删 apps 目录下、且文件名通过白名单校验的文件；删不掉不影响记录删除。
func (h *AdminHandler) removeAppPackage(stored string) {
	if h.dataDir == "" || stored == "" || !h.validStoredName(stored) {
		return
	}
	p := filepath.Join(h.dataDir, "apps", stored)
	if err := os.Remove(p); err != nil && !errors.Is(err, os.ErrNotExist) {
		// 文件被占用/权限不足都只影响磁盘空间，不该让接口报错
		return
	}
}

// AppLatest GET /qianapi/app/latest?platform=android（匿名）
//
// 返回该平台最新的已发布版本 + 最近若干条已发布版本（前台下载页的更新记录）。
func (h *AdminHandler) AppLatest(c *gin.Context) {
	platform := strings.TrimSpace(c.Query("platform"))
	if platform == "" {
		platform = "android"
	}
	if _, err := apperr.Choice(platform, appPlatforms, "平台"); err != nil {
		apperr.Fail(c, err)
		return
	}
	rows := []model.AppVersion{}
	// 排序：先比构建号，再比创建时间。构建号才是「新旧」的可靠依据
	// （1.10.0 按字符串比会小于 1.9.0）。
	h.db.Where("platform = ? AND published = 1", platform).
		Order("build_no DESC, created_at DESC").Limit(20).Find(&rows)
	base := siteBase(c)
	list := make([]map[string]any, 0, len(rows))
	for _, v := range rows {
		list = append(list, appVersionView(v, base))
	}
	var latest map[string]any
	if len(list) > 0 {
		latest = list[0]
	}
	c.JSON(http.StatusOK, map[string]any{
		"platform":  platform,
		"latest":    latest,
		"versions":  list,
		"platforms": appPlatforms,
	})
}

// AppDownload GET /qianapi/app/download/:id（匿名）
//
// 本地有包就按附件流出（支持 Range，断点续传/下载器友好）；
// 只有外部直链就 302 过去；都没有 404。
func (h *AdminHandler) AppDownload(c *gin.Context) {
	var v model.AppVersion
	if err := h.db.Where("id = ?", c.Param("id")).First(&v).Error; err != nil {
		apperr.Fail(c, apperr.NotFound("安装包不存在"))
		return
	}
	if !v.Published {
		apperr.Fail(c, apperr.NotFound("该版本尚未发布"))
		return
	}
	if u := strings.TrimSpace(v.DownloadURL); strings.TrimSpace(v.Stored) == "" && u != "" {
		h.bumpDownloads(v.ID)
		c.Redirect(http.StatusFound, u)
		return
	}
	if h.dataDir == "" || !h.validStoredName(v.Stored) {
		apperr.Fail(c, apperr.NotFound("安装包不存在"))
		return
	}
	p := filepath.Join(h.dataDir, "apps", v.Stored)
	info, err := os.Stat(p)
	if err != nil || info.IsDir() {
		apperr.Fail(c, apperr.NotFound("安装包文件已丢失，请在后台重新上传"))
		return
	}
	name := v.FileName
	if name == "" {
		name = "app-" + v.Version + filepath.Ext(v.Stored)
	}
	c.Header("Content-Type", appPackageExt[strings.ToLower(filepath.Ext(v.Stored))])
	c.Header("Content-Disposition", contentDispositionNamed("attachment", name, "app-package"+filepath.Ext(v.Stored)))
	c.Header("Content-Length", fmt.Sprintf("%d", info.Size()))
	c.Header("Accept-Ranges", "bytes")
	c.Header("Cache-Control", "no-cache")
	h.bumpDownloads(v.ID)
	c.File(p)
}

// bumpDownloads 下载次数原子自增。失败不影响下载本身。
func (h *AdminHandler) bumpDownloads(id string) {
	h.db.Exec("UPDATE app_versions SET downloads = downloads + 1 WHERE id = ?", id)
}
