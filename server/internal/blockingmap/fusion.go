package blockingmap

import (
	"bytes"
	"context"
	"fmt"
	"image"
	"image/color"
	"image/draw"
	_ "image/jpeg"
	_ "image/png"
	"io"
	"math"
	"os"
	"os/exec"
	"slices"
	"sort"
	"strconv"

	xdraw "golang.org/x/image/draw"
	_ "golang.org/x/image/webp"
)

type Waypoint struct {
	Point
	Time float64
}

type FusionActor struct {
	Image       string
	Turnaround  bool
	Position    Point
	Path        []Waypoint
	Start       float64
	End         float64
	Color       color.RGBA
	HeightRatio float64
	Marker      bool
}

type sprite struct {
	FusionActor
	image *image.RGBA
}

// RenderFusion uses the same time and coordinates for every frame. In the
// overhead view, the bottom center of the character aligns with the drawn foot point.
func RenderFusion(ctx context.Context, ffmpeg, backgroundPath string, actors []FusionActor, duration float64, output string) error {
	background, err := readFusionImage(backgroundPath)
	if err != nil {
		return fmt.Errorf("读取场景俯视图: %w", err)
	}
	const longEdge = 960
	bgSize := background.Bounds().Size()
	scale := float64(longEdge) / float64(max(bgSize.X, bgSize.Y))
	size := image.Pt(max(2, int(math.Round(float64(bgSize.X)*scale/2))*2), max(2, int(math.Round(float64(bgSize.Y)*scale/2))*2))
	bounds := image.Rectangle{Max: size}
	base := image.NewRGBA(bounds)
	xdraw.CatmullRom.Scale(base, bounds, background, background.Bounds(), draw.Src, nil)

	sprites := make([]sprite, 0, len(actors))
	cache := make(map[string]*image.RGBA)
	animated := false
	for _, actor := range actors {
		ratio := actor.HeightRatio
		if ratio <= 0 {
			ratio = 0.16
		}
		height := max(24, int(float64(min(size.X, size.Y))*ratio))
		var item *image.RGBA
		if actor.Marker {
			item = markerSprite(height, actor.Color)
		} else {
			key := actor.Image + strconv.FormatBool(actor.Turnaround)
			item = cache[key]
			if item == nil {
				picture, err := readFusionImage(actor.Image)
				if err != nil {
					return fmt.Errorf("读取角色图: %w", err)
				}
				portion := characterSprite(picture, actor.Turnaround)
				width := max(8, height*portion.Bounds().Dx()/portion.Bounds().Dy())
				if width > height {
					height = max(8, height*height/width)
					width = max(24, int(float64(min(size.X, size.Y))*0.16))
				}
				item = image.NewRGBA(image.Rect(0, 0, width, height))
				xdraw.CatmullRom.Scale(item, item.Bounds(), portion, portion.Bounds(), draw.Src, nil)
				cache[key] = item
			}
		}
		sprites = append(sprites, sprite{actor, item})
		animated = animated || len(actor.Path) > 1
	}

	const fps = 12
	frames, codec := 1, "libwebp"
	if animated {
		frames = max(2, int(math.Ceil(duration*fps))+1)
		codec = "libwebp_anim"
	}
	if ffmpeg == "" {
		ffmpeg = "ffmpeg"
	}
	args := []string{"-hide_banner", "-loglevel", "error", "-y", "-f", "rawvideo", "-pixel_format", "rgba",
		"-video_size", fmt.Sprintf("%dx%d", size.X, size.Y), "-framerate", strconv.Itoa(fps), "-i", "pipe:0",
		"-an", "-c:v", codec, "-quality", "82", "-threads", "1", "-loop", "0", output}
	cmd := exec.CommandContext(ctx, ffmpeg, args...)
	stdin, err := cmd.StdinPipe()
	if err != nil {
		return err
	}
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	if err := cmd.Start(); err != nil {
		return err
	}
	canvas := image.NewRGBA(bounds)
	// Keep the editor's path graphics out of the model inputs. The timed
	// positions below animate the walk without painting a line on the floor.
	type placement struct {
		image *image.RGBA
		at    image.Point
	}
	placements := make([]placement, 0, len(sprites))
	var writeErr error
	for frame := 0; frame < frames; frame++ {
		at := min(duration, float64(frame)/fps)
		copy(canvas.Pix, base.Pix)
		placements = placements[:0]
		for _, actor := range sprites {
			if animated && (at < actor.Start || at > actor.End) {
				continue
			}
			point := routePosition(actor.FusionActor, at)
			position := image.Pt(int(math.Round(point.X*float64(size.X-1)/100)), int(math.Round(point.Y*float64(size.Y-1)/100)))
			placements = append(placements, placement{actor.image, position})
		}
		sort.SliceStable(placements, func(i, j int) bool { return placements[i].at.Y < placements[j].at.Y })
		for _, actor := range placements {
			spriteSize := actor.image.Bounds().Size()
			origin := actor.at.Sub(image.Pt(spriteSize.X/2, spriteSize.Y-1))
			draw.Draw(canvas, actor.image.Bounds().Add(origin), actor.image, image.Point{}, draw.Over)
		}
		if _, writeErr = stdin.Write(canvas.Pix); writeErr != nil {
			break
		}
	}
	closeErr := stdin.Close()
	if err := cmd.Wait(); err != nil {
		return fmt.Errorf("FFmpeg WebP 编码失败: %w: %s", err, stderr.String())
	}
	if writeErr != nil {
		return writeErr
	}
	return closeErr
}

// markerSprite is a simple person silhouette. It avoids a rectangular photo
// patch when a character image is a full turnaround sheet on a studio
// background; appearance comes from the separate character reference.
func markerSprite(height int, c color.RGBA) *image.RGBA {
	width := max(10, height*2/5)
	img := image.NewRGBA(image.Rect(0, 0, width, height))
	fill := func(x0, y0, x1, y1 int) {
		for y := max(0, y0); y < min(height, y1); y++ {
			for x := max(0, x0); x < min(width, x1); x++ {
				img.SetRGBA(x, y, c)
			}
		}
	}
	// head
	cx, cy := width/2, height/9
	r := max(3, height/10)
	for y := cy - r; y <= cy+r; y++ {
		for x := cx - r; x <= cx+r; x++ {
			dx, dy := x-cx, y-cy
			if dx*dx+dy*dy <= r*r {
				fill(x, y, x+1, y+1)
			}
		}
	}
	// torso and legs
	fill(width/5, height/4, width*4/5, height*3/5)
	fill(width/4, height*3/5, width*2/5, height)
	fill(width*3/5, height*3/5, width*3/4, height)
	// a white outline keeps the marker readable on dark and light scenes
	outline := image.NewRGBA(img.Bounds())
	for y := 1; y < height-1; y++ {
		for x := 1; x < width-1; x++ {
			if img.RGBAAt(x, y).A == 0 {
				continue
			}
			if img.RGBAAt(x-1, y).A == 0 || img.RGBAAt(x+1, y).A == 0 ||
				img.RGBAAt(x, y-1).A == 0 || img.RGBAAt(x, y+1).A == 0 {
				outline.SetRGBA(x, y, color.RGBA{250, 250, 252, 220})
			} else {
				outline.SetRGBA(x, y, c)
			}
		}
	}
	return outline
}

func routePosition(actor FusionActor, at float64) Point {
	path := actor.Path
	if len(path) == 0 {
		return actor.Position
	}
	next, _ := slices.BinarySearchFunc(path, at, func(point Waypoint, time float64) int {
		if point.Time < time {
			return -1
		}
		if point.Time > time {
			return 1
		}
		return 0
	})
	if next == 0 {
		return path[0].Point
	}
	if next == len(path) {
		return path[len(path)-1].Point
	}
	from, to := path[next-1], path[next]
	progress := (at - from.Time) / (to.Time - from.Time)
	return Point{X: from.X + (to.X-from.X)*progress, Y: from.Y + (to.Y-from.Y)*progress}
}

func readFusionImage(path string) (image.Image, error) {
	file, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer file.Close()
	cfg, _, err := image.DecodeConfig(file)
	if err != nil || cfg.Width < 1 || cfg.Height < 1 || cfg.Width > 6000 || cfg.Height > 6000 {
		return nil, fmt.Errorf("图片格式或尺寸无效")
	}
	if _, err := file.Seek(0, io.SeekStart); err != nil {
		return nil, err
	}
	img, _, err := image.Decode(file)
	return img, err
}

// Use the front full-body view of a character sheet. Remove a flat studio
// background only when its corner colors agree, preserving real image alpha.
func characterSprite(picture image.Image, turnaround bool) image.Image {
	part := picture.Bounds()
	if turnaround && part.Dx() >= part.Dy()*3/2 {
		part = image.Rect(part.Min.X+part.Dx()/4, part.Min.Y, part.Min.X+part.Dx()/2, part.Max.Y)
	}
	scale := min(1, 400/float64(max(part.Dx(), part.Dy())))
	bounds := image.Rect(0, 0, max(1, int(float64(part.Dx())*scale)), max(1, int(float64(part.Dy())*scale)))
	img := image.NewNRGBA(bounds)
	xdraw.CatmullRom.Scale(img, bounds, picture, part, draw.Src, nil)
	w, h := bounds.Dx(), bounds.Dy()
	background := img.NRGBAAt(0, 0)
	if background.A == 255 && similarBackground(background, img.NRGBAAt(w-1, 0)) &&
		similarBackground(background, img.NRGBAAt(0, h-1)) && similarBackground(background, img.NRGBAAt(w-1, h-1)) {
		clearStudioBackground(img, background)
	}
	var subject image.Rectangle
	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			if img.NRGBAAt(x, y).A > 16 {
				subject = subject.Union(image.Rect(x, y, x+1, y+1))
			}
		}
	}
	if subject.Empty() {
		return image.NewNRGBA(image.Rect(0, 0, 1, 1))
	}
	return img.SubImage(subject)
}

func similarBackground(a, b color.NRGBA) bool {
	dr, dg, db := int(a.R)-int(b.R), int(a.G)-int(b.G), int(a.B)-int(b.B)
	return b.A == 255 && dr*dr+dg*dg+db*db <= 38*38
}

func clearStudioBackground(img *image.NRGBA, background color.NRGBA) {
	w, h := img.Bounds().Dx(), img.Bounds().Dy()
	queue := make([]image.Point, 0, 2*(w+h))
	visit := func(x, y int) {
		if similarBackground(background, img.NRGBAAt(x, y)) {
			img.SetNRGBA(x, y, color.NRGBA{})
			queue = append(queue, image.Pt(x, y))
		}
	}
	for x := 0; x < w; x++ {
		visit(x, 0)
		visit(x, h-1)
	}
	for y := 0; y < h; y++ {
		visit(0, y)
		visit(w-1, y)
	}
	for i := 0; i < len(queue); i++ {
		p := queue[i]
		visit(p.X-1, p.Y)
		visit(p.X+1, p.Y)
		visit(p.X, p.Y-1)
		visit(p.X, p.Y+1)
	}
}
