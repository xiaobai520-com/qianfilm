// 内置字幕字体：把带中文字形的 TTF 编进二进制，烧字幕时永远不依赖运行环境装没装中文字体。
//
// 背景（2026-11-14）：成片字幕整片变成「▯▯▯」，引号却正常。ffmpeg 的 libass 日志是铁证：
//
//	fontselect: (Noto Sans CJK SC, 400, 0) -> ArialMT, 0, ArialMT
//	Glyph 0x6211 not found, selecting one more font for (Noto Sans CJK SC, 400, 0)
//	fontselect: (Noto Sans CJK SC, 400, 0) -> MicrosoftYaHeiUI, 1, MicrosoftYaHeiUI
//
// 请求的字体不存在 → 先落到只有拉丁字形的 Arial；汉字没字形 → libass 再要一个字体。
// Windows 上第二次回退刚好捞到微软雅黑，所以本机看着正常；极简 Linux 上捞不到，汉字全成豆腐块，
// 而引号、问号这些拉丁标点本来就属于 Arial，因此反而显示正常。
//
// 解决办法不是「让服务器装个中文字体」，而是把字体随二进制带走：go:embed 进包，
// 首次渲染时释放到临时目录，再把该目录作为 libass 的 fontsdir 传下去。
package render

import (
	_ "embed"
	"os"
	"path/filepath"
	"sync"
)

// subtitleFontName 内置字体在 TTF 里的族名（fontTools 读出来的 family name）。
const subtitleFontName = "SourceHanSansCN"

// subtitleFontFile 内置字体文件名（外部 fonts/ 目录里也认这个名字，方便替换）。
const subtitleFontFile = "qianfilm-sans.ttf"

//go:embed fonts/qianfilm-sans.ttf
var subtitleFontBytes []byte

var (
	releaseOnce sync.Once
	releaseDir  string
)

// bundledFontDir 把内置字体释放到临时目录并返回该目录；失败返回空串。
//
// 用临时目录而不是可执行文件同级目录：部署时可能没有写权限，
// 而 os.TempDir() 在正常系统上一定可写。文件大小一致就跳过重复写。
func bundledFontDir() string {
	releaseOnce.Do(func() {
		if len(subtitleFontBytes) == 0 {
			return
		}
		dir := filepath.Join(os.TempDir(), "qianfilm-subtitle-fonts")
		if err := os.MkdirAll(dir, 0o755); err != nil {
			return
		}
		dst := filepath.Join(dir, subtitleFontFile)
		if fi, err := os.Stat(dst); err == nil && fi.Size() == int64(len(subtitleFontBytes)) {
			releaseDir = dir
			return
		}
		if err := os.WriteFile(dst, subtitleFontBytes, 0o644); err != nil {
			return
		}
		releaseDir = dir
	})
	return releaseDir
}

// hasNamedFont 判断目录里有没有内置字体文件。
func hasNamedFont(dir string) bool {
	if dir == "" {
		return false
	}
	_, err := os.Stat(filepath.Join(dir, subtitleFontFile))
	return err == nil
}
