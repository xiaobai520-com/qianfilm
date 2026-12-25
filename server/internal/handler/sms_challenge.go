package handler

import (
	"bytes"
	"crypto/rand"
	"embed"
	"encoding/base64"
	"image"
	"image/color"
	stddraw "image/draw"
	"image/jpeg"
	"image/png"
	"math"
	"math/big"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"

	"github.com/gin-gonic/gin"
	"golang.org/x/image/webp"

	"qianfilm/internal/apipath"
	"qianfilm/internal/apperr"
	"qianfilm/internal/auth"
)

const (
	smsPuzzleWidth  = 320
	smsPuzzleHeight = 126
	smsPieceSize    = 44
	smsPuzzleTTL    = 2 * time.Minute
)

type smsChallengeAnswer struct {
	ID     string `json:"id"`
	Offset int    `json:"offset"`
}

type smsPuzzle struct {
	phone, flow, ip string
	offset          int
	top             int
	seed            int
	expires         time.Time
}

type smsChallenges struct {
	mu      sync.Mutex
	pending map[string]smsPuzzle
	issued  map[string][]time.Time
}

func (s *smsChallenges) issue(puzzle smsPuzzle) (string, error) {
	var token [24]byte
	if _, err := rand.Read(token[:]); err != nil {
		return "", err
	}
	id := base64.RawURLEncoding.EncodeToString(token[:])
	now := time.Now()
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.pending == nil {
		s.pending = make(map[string]smsPuzzle)
		s.issued = make(map[string][]time.Time)
	}
	for id, p := range s.pending {
		if !p.expires.After(now) {
			delete(s.pending, id)
		}
	}
	for ip, times := range s.issued {
		for len(times) > 0 && now.Sub(times[0]) >= time.Minute {
			times = times[1:]
		}
		if len(times) == 0 {
			delete(s.issued, ip)
		} else {
			s.issued[ip] = times
		}
	}
	if len(s.issued[puzzle.ip]) >= 12 || len(s.pending) >= 2048 || len(s.issued) >= 4096 {
		return "", apperr.WithStatus(http.StatusTooManyRequests, "验证请求过于频繁，请稍后再试")
	}
	s.issued[puzzle.ip] = append(s.issued[puzzle.ip], now)
	puzzle.expires = now.Add(smsPuzzleTTL)
	s.pending[id] = puzzle
	return id, nil
}

func (s *smsChallenges) verify(answer *smsChallengeAnswer, phone, flow, ip string) bool {
	if answer == nil || len(answer.ID) != 32 {
		return false
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	puzzle, ok := s.pending[answer.ID]
	if !ok || puzzle.phone != phone || puzzle.flow != flow || puzzle.ip != ip {
		return false
	}
	delete(s.pending, answer.ID)
	return puzzle.expires.After(time.Now()) && answer.Offset >= puzzle.offset-4 && answer.Offset <= puzzle.offset+4
}

func (s *smsChallenges) image(id, kind string) ([]byte, bool) {
	s.mu.Lock()
	puzzle, ok := s.pending[id]
	s.mu.Unlock()
	if !ok || !puzzle.expires.After(time.Now()) {
		return nil, false
	}
	background, piece := smsPuzzlePNGs(puzzle.offset, puzzle.top, puzzle.seed)
	switch kind {
	case "background":
		return background, true
	case "piece":
		return piece, true
	default:
		return nil, false
	}
}

// SMSChallengeImage serves the generated puzzle without embedding a large
// data URL in the JSON response. App image loaders handle short HTTPS URLs
// more reliably than base64 data URLs.
func (h *AuthHandler) SMSChallengeImage(c *gin.Context) {
	// URL 带 .png 后缀：App 原生图片加载器对无扩展名地址不稳定，
	// 这里只把后缀当展示用的提示，取图仍按 kind 处理。
	kind := strings.TrimSuffix(c.Param("kind"), ".png")
	data, ok := h.smsChallenges.image(c.Param("id"), kind)
	if !ok {
		apperr.Fail(c, apperr.NotFound("验证图片已过期，请换一张"))
		return
	}
	c.Header("Cache-Control", "no-store")
	c.Data(http.StatusOK, "image/png", data)
}

func smsChallengeImageURL(c *gin.Context, id, kind string) string {
	host := strings.TrimSpace(c.GetHeader("X-Forwarded-Host"))
	if host == "" {
		host = c.Request.Host
	}
	if host == "" {
		return ""
	}
	scheme := "https"
	if proto := strings.TrimSpace(strings.Split(c.GetHeader("X-Forwarded-Proto"), ",")[0]); proto == "http" || proto == "https" {
		scheme = proto
	} else if c.Request.TLS == nil && (strings.HasPrefix(host, "127.0.0.1") || strings.HasPrefix(host, "localhost") || strings.HasPrefix(host, "[::1]")) {
		scheme = "http"
	}
	return scheme + "://" + host + apipath.Join("/auth/sms-challenge/"+id+"/"+kind+".png")
}

// 微信手机版、PC 版和开发者工具的 page-frame 路径并不完全一致：
// 有的没有 appID 段，有的不是 /page-frame.html。这里只校验 Origin/Referer
// 确实是 servicewechat.com，不再强绑 appID 和具体页面路径。
func weChatMiniProgramRequest(c *gin.Context) bool {
	const weChatOrigin = "https://servicewechat.com"
	if origin := c.GetHeader("Origin"); origin != "" && origin != weChatOrigin {
		return false
	}
	ref, err := url.Parse(c.Request.Referer())
	if err != nil || ref.Scheme != "https" || ref.Host != "servicewechat.com" || ref.User != nil {
		return false
	}
	return true
}

// Keep the older native SMS request shape. The frame referrer is not an attestation.
func legacyWeChatSMS(c *gin.Context) bool {
	return c.GetHeader("Sec-Fetch-Site") == "" && c.GetHeader("Origin") == "" && weChatMiniProgramRequest(c)
}

func (h *AuthHandler) validateSMSChallenge(c *gin.Context, answer *smsChallengeAnswer, phone, flow string) bool {
	if (answer == nil && legacyWeChatSMS(c)) || h.smsChallenges.verify(answer, phone, flow, c.ClientIP()) {
		return true
	}
	apperr.Fail(c, apperr.WithCode(http.StatusForbidden, "SMS_CHALLENGE_REQUIRED", "请完成滑块验证，验证错误或过期后请重试"))
	return false
}

func (h *AuthHandler) SMSChallenge(c *gin.Context) {
	c.Header("Cache-Control", "no-store")
	c.Request.Body = http.MaxBytesReader(c.Writer, c.Request.Body, 4096)
	var body struct {
		Phone string `json:"phone"`
		Flow  string `json:"flow"`
	}
	if c.ShouldBindJSON(&body) != nil || (body.Flow != "bonnie" && body.Flow != "phone") {
		apperr.Fail(c, apperr.New("验证请求无效"))
		return
	}
	phone, err := auth.NormalizePhone(body.Phone)
	if err != nil {
		apperr.Fail(c, err)
		return
	}
	seed, err := rand.Int(rand.Reader, big.NewInt(1<<30))
	if err != nil {
		apperr.Fail(c, err)
		return
	}
	n := int(seed.Int64())
	x := 60 + n%(smsPuzzleWidth-smsPieceSize-72)
	y := 12 + (n/211)%(smsPuzzleHeight-smsPieceSize-24)
	id, err := h.smsChallenges.issue(smsPuzzle{
		phone: phone, flow: body.Flow, ip: c.ClientIP(),
		offset: x, top: y, seed: n,
	})
	if err != nil {
		apperr.Fail(c, err)
		return
	}
	background, piece := smsPuzzleImages(x, y, n)
	c.JSON(http.StatusOK, gin.H{
		"id": id, "image": background, "piece": piece, "top": y,
		"imageUrl": smsChallengeImageURL(c, id, "background"),
		"pieceUrl": smsChallengeImageURL(c, id, "piece"),
		"width":    smsPuzzleWidth, "height": smsPuzzleHeight,
		"pieceSize": smsPieceSize, "maxOffset": smsPuzzleWidth - smsPieceSize,
	})
}

// Real photographic backgrounds are embedded so the puzzle looks like a normal
// image verification challenge, not a generated gradient. The files are 640px
// WebP crops selected from the built-in style references.
//
//go:embed smsassets/*.webp
var smsBackgroundFS embed.FS

var smsBackgroundCache struct {
	once   sync.Once
	images []image.Image
}

func smsBackgrounds() []image.Image {
	smsBackgroundCache.once.Do(func() {
		entries, err := smsBackgroundFS.ReadDir("smsassets")
		if err != nil {
			return
		}
		for _, entry := range entries {
			if entry.IsDir() {
				continue
			}
			f, err := smsBackgroundFS.Open("smsassets/" + entry.Name())
			if err != nil {
				continue
			}
			img, err := webp.Decode(f)
			_ = f.Close()
			if err == nil && img != nil {
				smsBackgroundCache.images = append(smsBackgroundCache.images, img)
			}
		}
	})
	return smsBackgroundCache.images
}

// smsPuzzlePNGs uses a real photo crop when available and falls back to the
// old generated background only if the embedded set cannot be decoded.
func smsPuzzlePNGs(left, top, seed int) ([]byte, []byte) {
	background := image.NewNRGBA(image.Rect(0, 0, smsPuzzleWidth, smsPuzzleHeight))
	piece := image.NewNRGBA(image.Rect(0, 0, smsPieceSize, smsPieceSize))

	if images := smsBackgrounds(); len(images) > 0 {
		src := images[seed%len(images)]
		b := src.Bounds()
		if b.Dx() >= smsPuzzleWidth && b.Dy() >= smsPuzzleHeight {
			maxX := b.Dx() - smsPuzzleWidth
			maxY := b.Dy() - smsPuzzleHeight
			sx := maxX / 5
			if span := maxX * 3 / 5; span > 0 {
				sx += (seed / 7) % (span + 1)
			}
			sy := maxY / 5
			if span := maxY * 3 / 5; span > 0 {
				sy += (seed / 13) % (span + 1)
			}
			stddraw.Draw(background, background.Bounds(), src,
				image.Pt(b.Min.X+sx, b.Min.Y+sy), stddraw.Src)
		} else {
			paintSMSFallback(background, seed)
		}
	} else {
		paintSMSFallback(background, seed)
	}

	for y := 0; y < smsPuzzleHeight; y++ {
		for x := 0; x < smsPuzzleWidth; x++ {
			base := background.NRGBAAt(x, y)
			px, py := x-left, y-top
			inside := px >= 0 && px < smsPieceSize && py >= 0 && py < smsPieceSize && smsPieceMask(px, py)
			if inside {
				if smsPieceBoundary(px, py) {
					piece.SetNRGBA(px, py, color.NRGBA{255, 236, 210, 255})
				} else {
					piece.SetNRGBA(px, py, color.NRGBA{
						uint8(clampPuzzle(float64(base.R)*1.04 + 4)),
						uint8(clampPuzzle(float64(base.G)*1.04 + 4)),
						uint8(clampPuzzle(float64(base.B)*1.04 + 5)),
						255,
					})
				}
				if smsPieceBoundary(px, py) {
					base = color.NRGBA{255, 220, 178, 255}
				} else {
					base = color.NRGBA{
						uint8(float64(base.R) * 0.24),
						uint8(float64(base.G) * 0.26),
						uint8(float64(base.B) * 0.32),
						255,
					}
				}
			} else if nearPuzzleMask(px, py, 2) {
				// Soft shadow around the gap gives the cutout depth.
				base = color.NRGBA{
					uint8(float64(base.R) * 0.76),
					uint8(float64(base.G) * 0.76),
					uint8(float64(base.B) * 0.80),
					255,
				}
			}
			background.SetNRGBA(x, y, base)
		}
	}
	return smsPuzzlePNGBytes(background), smsPuzzlePNGBytes(piece)
}

func smsPuzzleImages(left, top, seed int) (string, string) {
	background, piece := smsPuzzlePNGs(left, top, seed)
	// 背景是照片，不需要透明：JPEG 的 base64 只有 PNG 的五分之一左右，
	// 已安装的旧 App 对超长 data URL 不稳定，用小图能直接显示。
	return smsPuzzleJPEGDataURL(background), smsPuzzleDataURL(piece)
}

// paintSMSFallback is only used if the embedded photo set cannot be decoded.
func paintSMSFallback(background *image.NRGBA, seed int) {
	phase := float64(seed%1000) / 47
	orangeX := 0.18 + float64(seed%23)/100
	orangeY := 0.18 + float64((seed/23)%21)/100
	blueX := 0.72 + float64((seed/41)%17)/100
	blueY := 0.24 + float64((seed/53)%19)/100
	magentaX := 0.52 + float64((seed/67)%21)/100
	magentaY := 0.72 + float64((seed/71)%17)/100

	for y := 0; y < smsPuzzleHeight; y++ {
		for x := 0; x < smsPuzzleWidth; x++ {
			t := float64(x) / smsPuzzleWidth
			u := float64(y) / smsPuzzleHeight
			r := 18 + 24*t + 11*math.Sin(u*3.1+phase)
			g := 27 + 16*u + 9*math.Sin(t*4.3-phase)
			b := 48 + 26*(1-t) + 13*math.Cos((t+u)*3.7+phase)
			r, g, b = addPuzzleGlow(r, g, b, t, u, orangeX, orangeY, 0.20, 0.46, 255, 161, 92)
			r, g, b = addPuzzleGlow(r, g, b, t, u, blueX, blueY, 0.24, 0.38, 72, 146, 255)
			r, g, b = addPuzzleGlow(r, g, b, t, u, magentaX, magentaY, 0.22, 0.26, 214, 92, 168)
			band := math.Exp(-math.Pow((u-(0.18+0.56*t))/0.055, 2))
			r += 20 * band
			g += 15 * band
			b += 8 * band
			vignette := 1 - 0.34*((t-0.5)*(t-0.5)+(u-0.5)*(u-0.5))
			r *= vignette
			g *= vignette
			b *= vignette
			n := (x*73856093 ^ y*19349663 ^ seed*83492791) & 255
			grain := (float64(n) - 128) * 0.035
			r += grain
			g += grain
			b += grain
			background.SetNRGBA(x, y, color.NRGBA{
				uint8(clampPuzzle(r)), uint8(clampPuzzle(g)), uint8(clampPuzzle(b)), 255,
			})
		}
	}
}

func addPuzzleGlow(r, g, b, t, u, cx, cy, radius, strength, gr, gg, gb float64) (float64, float64, float64) {
	dx, dy := t-cx, u-cy
	d := (dx*dx + dy*dy) / (radius * radius)
	if d > 4 {
		return r, g, b
	}
	w := math.Exp(-d*1.8) * strength
	return r + gr*w, g + gg*w, b + gb*w
}

func clampPuzzle(v float64) float64 {
	if v < 0 {
		return 0
	}
	if v > 255 {
		return 255
	}
	return v
}

func nearPuzzleMask(x, y, radius int) bool {
	for dy := -radius; dy <= radius; dy++ {
		for dx := -radius; dx <= radius; dx++ {
			if smsPieceMask(x+dx, y+dy) {
				return true
			}
		}
	}
	return false
}

func smsPieceBoundary(x, y int) bool {
	if !smsPieceMask(x, y) {
		return false
	}
	for dy := -1; dy <= 1; dy++ {
		for dx := -1; dx <= 1; dx++ {
			if !smsPieceMask(x+dx, y+dy) {
				return true
			}
		}
	}
	return false
}

func smsPieceMask(x, y int) bool {
	if x >= 3 && x < 37 && y >= 9 && y < 43 {
		return (x-3)*(x-3)+(y-27)*(y-27) > 36
	}
	return (x-21)*(x-21)+(y-9)*(y-9) <= 49 || (x-36)*(x-36)+(y-27)*(y-27) <= 49
}

func smsPuzzlePNGBytes(img image.Image) []byte {
	var buf bytes.Buffer
	_ = png.Encode(&buf, img)
	return buf.Bytes()
}

func smsPuzzleDataURL(data []byte) string {
	return "data:image/png;base64," + base64.StdEncoding.EncodeToString(data)
}

// smsPuzzleJPEGDataURL 把背景 PNG 转成 JPEG data URL。
// 拼图块仍保留 PNG（需要透明），背景不需要 alpha。
func smsPuzzleJPEGDataURL(data []byte) string {
	img, err := png.Decode(bytes.NewReader(data))
	if err != nil {
		return smsPuzzleDataURL(data)
	}
	var buf bytes.Buffer
	if err := jpeg.Encode(&buf, img, &jpeg.Options{Quality: 82}); err != nil {
		return smsPuzzleDataURL(data)
	}
	return "data:image/jpeg;base64," + base64.StdEncoding.EncodeToString(buf.Bytes())
}
