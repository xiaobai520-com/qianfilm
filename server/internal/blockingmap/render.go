// Package blockingmap renders the top-down staging diagram that is sent to the
// video model as a position reference. It deliberately contains no scene
// photograph: the diagram is only about where an actor starts, where the actor
// ends and which route is taken. Keeping the camera frame out of this image
// stops the model from switching to the overhead view.
package blockingmap

import (
	"bytes"
	_ "embed"
	"fmt"
	"image"
	"image/color"
	"image/jpeg"
	"math"
	"strings"
	"sync"

	"golang.org/x/image/font"
	"golang.org/x/image/font/opentype"
	"golang.org/x/image/math/fixed"
)

//go:embed fonts/qianfilm-sans.ttf
var fontBytes []byte

// Point is a percentage coordinate measured from the top-left of the camera
// frame. Y grows towards the camera (the bottom of the frame).
type Point struct {
	X float64
	Y float64
}

// Actor is one character drawn on the diagram. Path includes the start point;
// when it has at least two points the renderer draws the route and an arrow.
type Actor struct {
	Name  string
	Color color.RGBA
	Path  []Point
	Note  string
}

// Options controls the title and the actors of a diagram.
type Options struct {
	Title    string
	Subtitle string
	Actors   []Actor
}

const (
	width  = 1280
	height = 720
)

var (
	fontOnce sync.Once
	fontData *opentype.Font
	fontErr  error
)

func parsedFont() (*opentype.Font, error) {
	fontOnce.Do(func() {
		fontData, fontErr = opentype.Parse(fontBytes)
	})
	return fontData, fontErr
}

type renderer struct {
	img  *image.RGBA
	plot image.Rectangle
}

// Render returns a JPEG-encoded 16:9 blocking diagram.
func Render(options Options) ([]byte, error) {
	if _, err := parsedFont(); err != nil {
		return nil, fmt.Errorf("解析调度图字体失败: %w", err)
	}
	r := &renderer{img: image.NewRGBA(image.Rect(0, 0, width, height)), plot: image.Rect(86, 116, 1206, 590)}
	r.background()
	r.grid()
	r.header(options.Title, options.Subtitle)
	r.actors(options.Actors)
	r.legend(options.Actors)
	var out bytes.Buffer
	if err := jpeg.Encode(&out, r.img, &jpeg.Options{Quality: 92}); err != nil {
		return nil, err
	}
	return out.Bytes(), nil
}

func (r *renderer) background() {
	for y := 0; y < height; y++ {
		// A subtle vertical gradient keeps the diagram readable without adding
		// any photographic detail that the model could copy.
		t := float64(y) / float64(height-1)
		top := [3]float64{15, 20, 29}
		bottom := [3]float64{8, 11, 17}
		c := color.RGBA{
			R: uint8(top[0] + (bottom[0]-top[0])*t),
			G: uint8(top[1] + (bottom[1]-top[1])*t),
			B: uint8(top[2] + (bottom[2]-top[2])*t),
			A: 255,
		}
		for x := 0; x < width; x++ {
			r.img.SetRGBA(x, y, c)
		}
	}
}

func (r *renderer) grid() {
	// Minor grid every 10%, major grid every 25%.
	for i := 0; i <= 10; i++ {
		x := r.plot.Min.X + int(math.Round(float64(r.plot.Dx())*float64(i)/10))
		a := uint8(24)
		if i == 0 || i == 5 || i == 10 {
			a = 52
		}
		r.vline(x, r.plot.Min.Y, r.plot.Max.Y, color.RGBA{255, 255, 255, a})
	}
	for i := 0; i <= 10; i++ {
		y := r.plot.Min.Y + int(math.Round(float64(r.plot.Dy())*float64(i)/10))
		a := uint8(24)
		if i == 0 || i == 5 || i == 10 {
			a = 52
		}
		r.hline(r.plot.Min.X, r.plot.Max.X, y, color.RGBA{255, 255, 255, a})
	}
	r.rectOutline(r.plot, color.RGBA{255, 255, 255, 70})
	r.text(float64(r.plot.Min.X), float64(r.plot.Max.Y+22), 14, color.RGBA{177, 190, 207, 255}, 0, "0%")
	r.text(float64(r.plot.Max.X), float64(r.plot.Max.Y+22), 14, color.RGBA{177, 190, 207, 255}, 1, "100%")
	r.text(float64(r.plot.Min.X+r.plot.Dx()/2), float64(r.plot.Max.Y+22), 14, color.RGBA{177, 190, 207, 255}, 0.5, "画面横向")
	r.text(float64(r.plot.Min.X+r.plot.Dx()/2), float64(r.plot.Min.Y-10), 14, color.RGBA{177, 190, 207, 255}, 0.5, "后景")
	r.text(float64(r.plot.Min.X+r.plot.Dx()/2), float64(r.plot.Max.Y+42), 14, color.RGBA{177, 190, 207, 255}, 0.5, "前景 / 机位")
}

func (r *renderer) header(title, subtitle string) {
	if strings.TrimSpace(title) == "" {
		title = "俯视调度图"
	}
	if strings.TrimSpace(subtitle) == "" {
		subtitle = "圆点为起点 · 方块为终点 · 连线为人物行进路线（坐标按当前机位画面 0-100%）"
	}
	r.text(86, 43, 28, color.RGBA{244, 247, 252, 255}, 0, title)
	r.text(86, 76, 15, color.RGBA{166, 180, 199, 255}, 0, subtitle)
}

func (r *renderer) actors(actors []Actor) {
	// Draw the dark outline for every route first, then the colored route.
	// Overlapping routes then stay readable.
	for _, actor := range actors {
		points := actor.Path
		if len(points) < 2 {
			continue
		}
		for i := 1; i < len(points); i++ {
			x0, y0 := r.project(points[i-1])
			x1, y1 := r.project(points[i])
			r.thickLine(x0, y0, x1, y1, 9, color.RGBA{4, 7, 12, 220})
		}
	}
	for _, actor := range actors {
		points := actor.Path
		if len(points) < 2 {
			continue
		}
		for i := 1; i < len(points); i++ {
			x0, y0 := r.project(points[i-1])
			x1, y1 := r.project(points[i])
			r.thickLine(x0, y0, x1, y1, 4.5, actor.Color)
		}
		last := points[len(points)-1]
		prev := points[len(points)-2]
		fromX, fromY := r.project(prev)
		toX, toY := r.project(last)
		r.arrow(fromX, fromY, toX, toY, actor.Color)
		for i := 1; i < len(points)-1; i++ {
			x, y := r.project(points[i])
			r.circle(x, y, 4, color.RGBA{245, 248, 252, 230})
			r.circle(x, y, 2.2, actor.Color)
		}
	}
	for _, actor := range actors {
		points := actor.Path
		if len(points) == 0 {
			continue
		}
		start := points[0]
		end := points[len(points)-1]
		sx, sy := r.project(start)
		r.circle(sx, sy, 11, color.RGBA{245, 248, 252, 255})
		r.circle(sx, sy, 8, actor.Color)
		r.label(actor.Name+" 起点", sx+15, sy-8, actor.Color)
		if len(points) > 1 {
			ex, ey := r.project(end)
			r.diamond(ex, ey, 11, color.RGBA{245, 248, 252, 255})
			r.diamond(ex, ey, 8, actor.Color)
			r.label(actor.Name+" 终点", ex+15, ey+20, actor.Color)
		}
	}
}

func (r *renderer) legend(actors []Actor) {
	if len(actors) == 0 {
		return
	}
	const columns = 2
	colWidth := 560
	rowHeight := 30
	baseY := 658
	for i, actor := range actors {
		column := i % columns
		row := i / columns
		x := 86 + column*colWidth
		y := baseY + row*rowHeight
		if y > height-20 {
			break
		}
		r.rect(image.Rect(x, y-13, x+14, y+1), actor.Color)
		points := actor.Path
		detail := ""
		if len(points) > 0 {
			start, end := points[0], points[len(points)-1]
			detail = fmt.Sprintf("  %.0f%%,%.0f%%", start.X, start.Y)
			if len(points) > 1 {
				detail += fmt.Sprintf(" 至 %.0f%%,%.0f%%", end.X, end.Y)
			}
		}
		r.text(float64(x+22), float64(y), 15, color.RGBA{222, 230, 240, 255}, 0, actor.Name+detail)
	}
}

func (r *renderer) project(point Point) (float64, float64) {
	x := float64(r.plot.Min.X) + float64(r.plot.Dx())*clamp(point.X, 0, 100)/100
	y := float64(r.plot.Min.Y) + float64(r.plot.Dy())*clamp(point.Y, 0, 100)/100
	return x, y
}

func (r *renderer) label(text string, x, y float64, c color.RGBA) {
	// Keep labels inside the image. The text is repeated in the prompt, so a
	// small clamp is preferable to dropping the label entirely.
	const size = 15
	w := r.measure(size, text)
	if x+w > width-14 {
		x = width - 14 - w
	}
	if x < 8 {
		x = 8
	}
	if y < 22 {
		y = 22
	}
	if y > height-14 {
		y = height - 14
	}
	r.textWithShadow(x, y, size, c, 0, text)
}

func (r *renderer) text(x, y, size float64, c color.RGBA, align float64, text string) {
	w := r.measure(size, text)
	x -= w * align
	r.textWithShadow(x, y, size, c, 0, text)
}

func (r *renderer) textWithShadow(x, y, size float64, c color.RGBA, align float64, text string) {
	if align != 0 {
		x -= r.measure(size, text) * align
	}
	r.drawText(x+1, y+1, size, color.RGBA{0, 0, 0, 190}, text)
	r.drawText(x, y, size, c, text)
}

func (r *renderer) drawText(x, y, size float64, c color.RGBA, text string) {
	parsed, err := parsedFont()
	if err != nil || parsed == nil {
		return
	}
	face, err := opentype.NewFace(parsed, &opentype.FaceOptions{Size: size, DPI: 72, Hinting: font.HintingFull})
	if err != nil {
		return
	}
	defer face.Close()
	d := font.Drawer{Dst: r.img, Src: image.NewUniform(c), Face: face, Dot: fixed.P(int(math.Round(x)), int(math.Round(y)))}
	d.DrawString(text)
}

func (r *renderer) measure(size float64, text string) float64 {
	parsed, err := parsedFont()
	if err != nil || parsed == nil {
		return 0
	}
	face, err := opentype.NewFace(parsed, &opentype.FaceOptions{Size: size, DPI: 72, Hinting: font.HintingFull})
	if err != nil {
		return 0
	}
	defer face.Close()
	return float64(font.MeasureString(face, text)) / 64
}

func (r *renderer) thickLine(x0, y0, x1, y1, thickness float64, c color.RGBA) {
	length := math.Hypot(x1-x0, y1-y0)
	steps := int(math.Ceil(length))
	if steps < 1 {
		steps = 1
	}
	for i := 0; i <= steps; i++ {
		t := float64(i) / float64(steps)
		r.circle(x0+(x1-x0)*t, y0+(y1-y0)*t, thickness/2, c)
	}
}

func (r *renderer) arrow(fromX, fromY, toX, toY float64, c color.RGBA) {
	angle := math.Atan2(toY-fromY, toX-fromX)
	const size = 15.0
	tipX, tipY := toX, toY
	leftX := tipX - size*math.Cos(angle-0.48)
	leftY := tipY - size*math.Sin(angle-0.48)
	rightX := tipX - size*math.Cos(angle+0.48)
	rightY := tipY - size*math.Sin(angle+0.48)
	r.triangle(tipX, tipY, leftX, leftY, rightX, rightY, c)
}

func (r *renderer) triangle(x0, y0, x1, y1, x2, y2 float64, c color.RGBA) {
	minX := int(math.Floor(math.Min(x0, math.Min(x1, x2)))) - 1
	maxX := int(math.Ceil(math.Max(x0, math.Max(x1, x2)))) + 1
	minY := int(math.Floor(math.Min(y0, math.Min(y1, y2)))) - 1
	maxY := int(math.Ceil(math.Max(y0, math.Max(y1, y2)))) + 1
	area := (y1-y2)*(x0-x2) + (x2-x1)*(y0-y2)
	if math.Abs(area) < 0.0001 {
		return
	}
	for y := minY; y <= maxY; y++ {
		for x := minX; x <= maxX; x++ {
			px, py := float64(x)+0.5, float64(y)+0.5
			a := ((y1-y2)*(px-x2) + (x2-x1)*(py-y2)) / area
			b := ((y2-y0)*(px-x2) + (x0-x2)*(py-y2)) / area
			cc := 1 - a - b
			if a >= 0 && b >= 0 && cc >= 0 {
				r.img.SetRGBA(x, y, c)
			}
		}
	}
}

func (r *renderer) circle(cx, cy, radius float64, c color.RGBA) {
	minX := int(math.Floor(cx - radius - 1))
	maxX := int(math.Ceil(cx + radius + 1))
	minY := int(math.Floor(cy - radius - 1))
	maxY := int(math.Ceil(cy + radius + 1))
	r2 := radius * radius
	for y := minY; y <= maxY; y++ {
		for x := minX; x <= maxX; x++ {
			dx, dy := float64(x)+0.5-cx, float64(y)+0.5-cy
			if dx*dx+dy*dy <= r2 {
				r.blend(x, y, c)
			}
		}
	}
}

func (r *renderer) diamond(cx, cy, radius float64, c color.RGBA) {
	minX := int(math.Floor(cx - radius - 1))
	maxX := int(math.Ceil(cx + radius + 1))
	minY := int(math.Floor(cy - radius - 1))
	maxY := int(math.Ceil(cy + radius + 1))
	for y := minY; y <= maxY; y++ {
		for x := minX; x <= maxX; x++ {
			if math.Abs(float64(x)+0.5-cx)+math.Abs(float64(y)+0.5-cy) <= radius {
				r.blend(x, y, c)
			}
		}
	}
}

func (r *renderer) vline(x, y0, y1 int, c color.RGBA) {
	for y := y0; y <= y1; y++ {
		r.blend(x, y, c)
	}
}

func (r *renderer) hline(x0, x1, y int, c color.RGBA) {
	for x := x0; x <= x1; x++ {
		r.blend(x, y, c)
	}
}

func (r *renderer) rect(rect image.Rectangle, c color.RGBA) {
	for y := rect.Min.Y; y < rect.Max.Y; y++ {
		for x := rect.Min.X; x < rect.Max.X; x++ {
			r.blend(x, y, c)
		}
	}
}

func (r *renderer) rectOutline(rect image.Rectangle, c color.RGBA) {
	for x := rect.Min.X; x <= rect.Max.X; x++ {
		r.blend(x, rect.Min.Y, c)
		r.blend(x, rect.Max.Y, c)
	}
	for y := rect.Min.Y; y <= rect.Max.Y; y++ {
		r.blend(rect.Min.X, y, c)
		r.blend(rect.Max.X, y, c)
	}
}

func (r *renderer) blend(x, y int, c color.RGBA) {
	if !image.Pt(x, y).In(r.img.Bounds()) {
		return
	}
	dst := r.img.RGBAAt(x, y)
	a := float64(c.A) / 255
	r.img.SetRGBA(x, y, color.RGBA{
		R: uint8(float64(c.R)*a + float64(dst.R)*(1-a)),
		G: uint8(float64(c.G)*a + float64(dst.G)*(1-a)),
		B: uint8(float64(c.B)*a + float64(dst.B)*(1-a)),
		A: 255,
	})
}

func clamp(value, min, max float64) float64 {
	if value < min {
		return min
	}
	if value > max {
		return max
	}
	return value
}
