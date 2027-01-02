// Package menubar renders the SwiftBar menu bar image: each tool's logo
// ringed by an iOS-app-download-style progress ring whose fill tracks the
// selected menubar.metric (5h headroom by default; the used share when
// limits.display is "used"). The ring is colored by usage (green/yellow/red),
// so the output is a full-color PNG. Because a colored image can't be tinted
// by the menu bar, the logo and track use a fixed ink that the caller picks:
// white by default (dark or wallpaper-tinted menu bars), near-black with
// TACHO_APPEARANCE=light.
package menubar

import (
	"bytes"
	"embed"
	"encoding/base64"
	"encoding/binary"
	"hash/crc32"
	"image"
	"image/color"
	"image/draw"
	"image/png"
	"math"
	"slices"
	"time"

	"github.com/kosako/tachograph/internal/render"
	"github.com/kosako/tachograph/internal/schema"
)

// Logo marks, rasterized from assets/logos/*.svg to monochrome PNGs (see
// assets/logos/README.md). Embedded so the runtime stays stdlib-only — no SVG
// rasterizer dependency.
//
//go:embed assets/claude.png assets/codex.png
var assetFS embed.FS

var (
	claudeLogo = mustLoadLogo("assets/claude.png")
	codexLogo  = mustLoadLogo("assets/codex.png")
)

func mustLoadLogo(name string) *image.NRGBA {
	f, err := assetFS.Open(name)
	if err != nil {
		panic(err)
	}
	defer f.Close()
	src, err := png.Decode(f)
	if err != nil {
		panic(err)
	}
	b := src.Bounds()
	out := image.NewNRGBA(image.Rect(0, 0, b.Dx(), b.Dy()))
	draw.Draw(out, out.Bounds(), src, b.Min, draw.Src)
	return out
}

// SwiftBar shows the image at the size it says it has. Sizes are in points,
// what the screen shows it at (menu-bar-icon sized), and a point is two pixels
// of the image, as it is on a Retina display; on others macOS scales it down
// (#627).
const (
	canvas = 22 // points per tool
	gap    = 2  // points between two
	scale  = 2  // pixels of the image per point
	ss     = 6  // supersampling factor for anti-aliasing, per pixel
	sub    = scale * ss
)

// Ring pressure colors (match the CLI / dropdown palette).
var (
	cGreen  = color.NRGBA{52, 199, 89, 255}
	cYellow = color.NRGBA{255, 204, 0, 255}
	cRed    = color.NRGBA{255, 59, 48, 255}
	cGray   = color.NRGBA{142, 142, 147, 255}
)

// palette holds the appearance-dependent inks for the logo and unfilled track.
type palette struct {
	logo  color.NRGBA
	track color.NRGBA
}

func paletteFor(dark bool) palette {
	// The track is kept very faint so a low-usage gauge reads as "white logo
	// + a little colored arc", not a dominant gray ring.
	if dark {
		return palette{logo: color.NRGBA{255, 255, 255, 255}, track: color.NRGBA{255, 255, 255, 32}}
	}
	return palette{logo: color.NRGBA{40, 40, 42, 255}, track: color.NRGBA{40, 40, 40, 38}}
}

const (
	aDimLogo        = 90  // logo alpha when the tool is unavailable
	aExhaustedTrack = 160 // track alpha when a limit has no visible headroom left
)

// PNGBase64 renders the gauges and returns a base64 PNG plus ok=false when
// there is nothing to draw. dark picks the logo/track ink: white when true,
// near-black when false (the caller passes false for TACHO_APPEARANCE=light);
// metric selects which value drives the ring as of now (see
// render.MenubarMetric) and d whether a limit ring fills with headroom or
// use.
func PNGBase64(s schema.Status, now time.Time, dark bool, metric string, d render.LimitDisplay) (string, bool) {
	if len(s.Tools) == 0 {
		return "", false
	}
	pal := paletteFor(dark)
	n := len(s.Tools)
	w := canvas*n + gap*(n-1)
	big := image.NewNRGBA(image.Rect(0, 0, w*sub, canvas*sub))
	for i, t := range s.Tools {
		drawGauge(big, (canvas+gap)*i*sub, t, now, pal, metric, d)
	}
	img := downsample(big, w*scale, canvas*scale)

	var buf bytes.Buffer
	if png.Encode(&buf, img) != nil {
		return "", false
	}
	return base64.StdEncoding.EncodeToString(withResolution(buf.Bytes())), true
}

// withResolution adds to an encoded PNG the chunk (pHYs) that tells how large
// it is to be shown: scale pixels per point, of which there are 72 to the inch.
// image/png writes none, and without it a pixel is a point.
func withResolution(encoded []byte) []byte {
	const perMeter = scale*72*10000/254 + 1 // rounded up: 5670 for 144 dpi
	chunk := binary.BigEndian.AppendUint32(nil, 9)
	chunk = append(chunk, "pHYs"...)
	chunk = binary.BigEndian.AppendUint32(chunk, perMeter) // across
	chunk = binary.BigEndian.AppendUint32(chunk, perMeter) // down
	chunk = append(chunk, 1)                               // per meter
	chunk = binary.BigEndian.AppendUint32(chunk, crc32.ChecksumIEEE(chunk[4:]))
	const header = 8 + 25 // the signature and the first chunk (IHDR)
	return slices.Insert(encoded, header, chunk...)
}

// ringColor is the fill color of the ring arc: gray when stale, otherwise
// green/yellow/red by used pressure.
func ringColor(t schema.Tool, pressure render.PressureLevel) color.NRGBA {
	if t.Stale {
		return cGray
	}
	switch pressure {
	case render.PressureDanger:
		return cRed
	case render.PressureWarn:
		return cYellow
	default:
		return cGreen
	}
}

// drawGauge renders one tool into a canvas*sub square at horizontal offset ox
// (supersampled coordinates). metric selects which value fills the ring as
// of now and d whether a limit fills it with headroom or use.
func drawGauge(img *image.NRGBA, ox int, t schema.Tool, now time.Time, pal palette, metric string, d render.LimitDisplay) {
	c := float64(canvas * sub)
	cx := float64(ox) + c/2
	cy := c / 2

	// Gauge fills ~88% of the (already small) canvas, leaving a little
	// margin so it sits like a normal menu bar glyph.
	rOut := c * 0.44
	thick := c * 0.065
	rIn := rOut - thick
	rLogo := rIn - c*0.03

	frac, _, pressure := render.MenubarMetric(t, metric, d, now)
	var pct float64
	hasPct := frac != nil
	if hasPct {
		pct = *frac
	}
	fill := ringColor(t, pressure)
	track := pal.track
	// A window with (almost) nothing left draws no visible headroom arc: at
	// 100% used there is none, and just below it (99.9%) the arc spans a
	// fraction of a degree that never reaches a sample point. Either would
	// look exactly like a tool with no limit data, so once the headroom arc
	// is shorter than one point the track itself takes the pressure color,
	// dimmed, and the empty ring still reads as "red: used up". With the used
	// display an empty ring means nothing used, and an exhausted window
	// already draws a full pressure-colored arc.
	arc := pct * 2 * math.Pi * rOut / sub // arc length in points
	if hasPct && arc < 1 && d != render.LimitUsed {
		track = fill
		track.A = aExhaustedTrack
	}

	// Ring: full circle, starting at 12 o'clock, clockwise. A rate limit
	// fills it with its headroom, so the arc drains as the window is used up
	// (fuel-gauge reading, #223), or with its use so the arc grows (#228);
	// the color always tracks used pressure.
	for py := 0; py < canvas*sub; py++ {
		for px := ox; px < ox+canvas*sub; px++ {
			dx := float64(px) + 0.5 - cx
			dy := float64(py) + 0.5 - cy
			dist := math.Hypot(dx, dy)
			if dist < rIn || dist > rOut {
				continue
			}
			a := math.Atan2(dy, dx) * 180 / math.Pi // [-180,180], 0 = right
			if a < 0 {
				a += 360
			}
			frac := math.Mod(a-270+360, 360) / 360 // 0 at top, clockwise
			if hasPct && frac <= pct {
				setPix(img, px, py, fill)
			} else {
				setPix(img, px, py, track)
			}
		}
	}

	ink := pal.logo
	if !t.Available || t.Error != nil {
		ink.A = aDimLogo
	}
	logo := codexLogo
	if t.Tool == schema.ToolClaudeCode {
		logo = claudeLogo
	}
	drawLogo(img, cx, cy, rLogo*0.85, logo, ink) // a little inset from the ring
}

// drawLogo composites the embedded logo (centered, fit to a 2r box) into the
// gauge, bilinearly sampling its alpha as coverage and painting it in ink.
func drawLogo(img *image.NRGBA, cx, cy, r float64, logo *image.NRGBA, ink color.NRGBA) {
	side := 2 * r
	x0 := cx - r
	y0 := cy - r
	sb := logo.Bounds()
	sw, sh := float64(sb.Dx()), float64(sb.Dy())
	n := int(math.Ceil(side))
	for dy := 0; dy <= n; dy++ {
		for dx := 0; dx <= n; dx++ {
			u := (float64(dx) + 0.5) / side * sw
			v := (float64(dy) + 0.5) / side * sh
			a := sampleAlpha(logo, u, v)
			if a == 0 {
				continue
			}
			cov := uint8(float64(a) * float64(ink.A) / 255)
			setPix(img, int(x0)+dx, int(y0)+dy, color.NRGBA{ink.R, ink.G, ink.B, cov})
		}
	}
}

// sampleAlpha bilinearly samples the alpha channel of src at (u,v) pixel
// coordinates, returning 0 outside bounds.
func sampleAlpha(src *image.NRGBA, u, v float64) uint8 {
	b := src.Bounds()
	x0 := int(math.Floor(u - 0.5))
	y0 := int(math.Floor(v - 0.5))
	fx := u - 0.5 - float64(x0)
	fy := v - 0.5 - float64(y0)
	at := func(x, y int) float64 {
		if x < 0 || y < 0 || x >= b.Dx() || y >= b.Dy() {
			return 0
		}
		return float64(src.Pix[src.PixOffset(b.Min.X+x, b.Min.Y+y)+3])
	}
	top := at(x0, y0)*(1-fx) + at(x0+1, y0)*fx
	bot := at(x0, y0+1)*(1-fx) + at(x0+1, y0+1)*fx
	return uint8(top*(1-fy) + bot*fy)
}

// setPix overwrites a supersampled pixel. Gauge materials (ring band vs logo
// region, fill vs track by angle) don't overlap, so plain assignment is fine;
// anti-aliasing comes from supersampling + downsample.
func setPix(img *image.NRGBA, x, y int, col color.NRGBA) {
	if !(image.Pt(x, y).In(img.Bounds())) {
		return
	}
	i := img.PixOffset(x, y)
	img.Pix[i] = col.R
	img.Pix[i+1] = col.G
	img.Pix[i+2] = col.B
	img.Pix[i+3] = col.A
}

// downsample box-averages the supersampled color buffer, premultiplying by
// alpha so edge pixels blend without dark fringes.
func downsample(big *image.NRGBA, w, h int) *image.NRGBA {
	out := image.NewNRGBA(image.Rect(0, 0, w, h))
	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			var r, g, b, a int
			for sy := 0; sy < ss; sy++ {
				for sx := 0; sx < ss; sx++ {
					i := big.PixOffset(x*ss+sx, y*ss+sy)
					A := int(big.Pix[i+3])
					r += int(big.Pix[i]) * A
					g += int(big.Pix[i+1]) * A
					b += int(big.Pix[i+2]) * A
					a += A
				}
			}
			o := out.PixOffset(x, y)
			if a > 0 {
				out.Pix[o] = uint8(r / a)
				out.Pix[o+1] = uint8(g / a)
				out.Pix[o+2] = uint8(b / a)
				out.Pix[o+3] = uint8(a / (ss * ss))
			}
		}
	}
	return out
}
